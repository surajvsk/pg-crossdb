package executor

import (
	"context"

	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
)

// HashJoinOperator performs an in-memory equi-join (INNER JOIN or LEFT JOIN)
// by building a hash table on the right input and streaming the left input.
type HashJoinOperator struct {
	joinType parser.JoinType
	left     Operator
	right    Operator
	leftKey  parser.ColumnRef
	rightKey parser.ColumnRef
	residual parser.Expr
	mem      *MemoryTracker

	schema        []planner.ColumnSchema
	leftKeyIdx    int
	rightKeyIdx   int
	rightWidth    int
	hashTable     map[string][]Row
	shortCircuit  bool
	curLeftRow    Row
	curMatches    []Row
	curMatchIdx   int
	curMatchedAny bool
}

func NewHashJoinOperator(
	joinType parser.JoinType,
	left, right Operator,
	leftKey, rightKey parser.ColumnRef,
	residual parser.Expr,
	mem *MemoryTracker,
) *HashJoinOperator {
	ls := left.Schema()
	rs := right.Schema()
	schema := make([]planner.ColumnSchema, 0, len(ls)+len(rs))
	schema = append(schema, ls...)
	schema = append(schema, rs...)

	return &HashJoinOperator{
		joinType:   joinType,
		left:       left,
		right:      right,
		leftKey:    leftKey,
		rightKey:   rightKey,
		residual:   residual,
		mem:        mem,
		schema:     schema,
		rightWidth: len(rs),
	}
}

func (h *HashJoinOperator) Open(ctx context.Context) error {
	var err error
	h.leftKeyIdx, err = FindColumnIndex(h.leftKey, h.left.Schema())
	if err != nil {
		return err
	}
	h.rightKeyIdx, err = FindColumnIndex(h.rightKey, h.right.Schema())
	if err != nil {
		return err
	}

	leftRemote, isLeftRemote := h.left.(*RemoteScanOperator)
	canSemiJoin := h.joinType == parser.JoinInner && isLeftRemote

	// If semi-join pushdown is not applicable (e.g. LEFT JOIN or non-remote probe),
	// open the probe side concurrently while building the hash table so both DBs execute in parallel.
	var leftOpenErrCh chan error
	if !canSemiJoin && h.joinType != parser.JoinInner {
		leftOpenErrCh = make(chan error, 1)
		go func() {
			leftOpenErrCh <- h.left.Open(ctx)
		}()
	}

	// Build phase: materialize right input into hash table.
	if err := h.right.Open(ctx); err != nil {
		if leftOpenErrCh != nil {
			<-leftOpenErrCh
		}
		return err
	}
	defer h.right.Close()

	h.hashTable = make(map[string][]Row)
	h.shortCircuit = false
	var distinctBuildKeys []any

	for {
		row, ok, err := h.right.Next(ctx)
		if err != nil {
			if leftOpenErrCh != nil {
				<-leftOpenErrCh
			}
			return err
		}
		if !ok {
			break
		}
		if h.rightKeyIdx < len(row) {
			rawVal := row[h.rightKeyIdx]
			if key, valid := NormalizeJoinKey(rawVal); valid {
				if err := h.mem.Add(estimateRowBytes(row)); err != nil {
					if leftOpenErrCh != nil {
						<-leftOpenErrCh
					}
					return err
				}
				if _, seen := h.hashTable[key]; !seen && canSemiJoin && len(distinctBuildKeys) <= MaxSemiJoinKeys {
					distinctBuildKeys = append(distinctBuildKeys, rawVal)
				}
				h.hashTable[key] = append(h.hashTable[key], row)
			}
		}
	}

	// Zero-match short-circuit for INNER JOIN: if build side is empty, skip scanning probe side entirely.
	if h.joinType == parser.JoinInner && len(h.hashTable) == 0 {
		h.shortCircuit = true
		return nil
	}

	// Dynamic Semi-Join Pushdown: push build-side keys as `IN ($1, $2, ...)` into the probe RemoteScan.
	if canSemiJoin && len(distinctBuildKeys) > 0 && len(distinctBuildKeys) <= MaxSemiJoinKeys {
		leftRemote.SetSemiJoinFilter(h.leftKey.Column, distinctBuildKeys)
	}

	if leftOpenErrCh != nil {
		return <-leftOpenErrCh
	}
	return h.left.Open(ctx)
}

func (h *HashJoinOperator) Next(ctx context.Context) (Row, bool, error) {
	if h.shortCircuit {
		return nil, false, nil
	}
	for {
		// Emit pending matches for the current left row
		for h.curMatchIdx < len(h.curMatches) {
			rightRow := h.curMatches[h.curMatchIdx]
			h.curMatchIdx++

			combined := concatRows(h.curLeftRow, rightRow)
			if h.residual != nil {
				ok, err := EvalPredicate(h.residual, combined, h.schema)
				if err != nil {
					return nil, false, err
				}
				if !ok {
					continue
				}
			}
			h.curMatchedAny = true
			return combined, true, nil
		}

		// If LEFT JOIN and current left row had no emitted matches, emit with right NULLs
		if h.curLeftRow != nil && h.joinType == parser.JoinLeft && !h.curMatchedAny {
			out := concatRows(h.curLeftRow, make(Row, h.rightWidth))
			h.curLeftRow = nil
			return out, true, nil
		}

		// Fetch next left row
		leftRow, ok, err := h.left.Next(ctx)
		if err != nil || !ok {
			h.curLeftRow = nil
			return nil, ok, err
		}

		h.curLeftRow = leftRow
		h.curMatchedAny = false
		h.curMatchIdx = 0
		h.curMatches = nil

		if h.leftKeyIdx < len(leftRow) {
			if key, valid := NormalizeJoinKey(leftRow[h.leftKeyIdx]); valid {
				h.curMatches = h.hashTable[key]
			}
		}
	}
}

func (h *HashJoinOperator) Schema() []planner.ColumnSchema { return h.schema }

func (h *HashJoinOperator) Close() error {
	h.hashTable = nil
	errL := h.left.Close()
	errR := h.right.Close()
	if errL != nil {
		return errL
	}
	return errR
}

func concatRows(left, right Row) Row {
	out := make(Row, len(left)+len(right))
	copy(out, left)
	copy(out[len(left):], right)
	return out
}

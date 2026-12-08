package optimizer

import (
	"fmt"
	"math"

	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

const (
	defaultTableRows  = 1000.0
	networkByteWeight = 0.01 // network transfer dominates over local CPU
	remoteScanWeight  = 0.10
	localCPUWeight    = 0.005
	hashBuildWeight   = 0.02
	memoryByteWeight  = 0.002
)

// CostEstimate breaks down the estimated execution cost of a LogicalPlan.
type CostEstimate struct {
	EstimatedRows     float64
	TransferBytes     float64
	RemoteScanCost    float64
	NetworkCost       float64
	LocalCPUCost      float64
	JoinCost          float64
	MemoryCost        float64
	TotalCost         float64
}

func (c CostEstimate) Summary() string {
	return fmt.Sprintf("est_rows=%.0f est_transfer=%.0fB total_cost=%.2f (scan=%.2f net=%.2f cpu=%.2f join=%.2f mem=%.2f)",
		c.EstimatedRows, c.TransferBytes, c.TotalCost,
		c.RemoteScanCost, c.NetworkCost, c.LocalCPUCost, c.JoinCost, c.MemoryCost)
}

// EstimateCost computes row, transfer, and total cost estimates for lp.
func EstimateCost(lp planner.LogicalPlan) CostEstimate {
	switch n := lp.(type) {
	case *planner.LogicalScan:
		baseRows := float64(n.Table.Meta.EstimatedRows)
		if baseRows <= 0 {
			baseRows = defaultTableRows
		}
		sel := estimateSelectivity(n.RemoteFilter)
		rows := math.Max(1, baseRows*sel)
		if n.RemoteLimit != nil && float64(*n.RemoteLimit) < rows {
			rows = float64(*n.RemoteLimit)
		}

		rowWidth := estimateRowWidth(n.Schema())
		transferBytes := rows * rowWidth
		scanCost := baseRows * remoteScanWeight
		netCost := transferBytes * networkByteWeight

		return CostEstimate{
			EstimatedRows:  rows,
			TransferBytes:  transferBytes,
			RemoteScanCost: scanCost,
			NetworkCost:    netCost,
			TotalCost:      scanCost + netCost,
		}

	case *planner.LogicalFilter:
		in := EstimateCost(n.Input)
		sel := estimateSelectivity(n.Predicate)
		rows := math.Max(1, in.EstimatedRows*sel)
		cpu := in.EstimatedRows * localCPUWeight
		return CostEstimate{
			EstimatedRows:  rows,
			TransferBytes:  in.TransferBytes,
			RemoteScanCost: in.RemoteScanCost,
			NetworkCost:    in.NetworkCost,
			LocalCPUCost:   in.LocalCPUCost + cpu,
			JoinCost:       in.JoinCost,
			MemoryCost:     in.MemoryCost,
			TotalCost:      in.TotalCost + cpu,
		}

	case *planner.LogicalJoin:
		left := EstimateCost(n.Left)
		right := EstimateCost(n.Right)

		var outRows float64
		if n.JoinType == parser.JoinLeft {
			outRows = math.Max(left.EstimatedRows, left.EstimatedRows*right.EstimatedRows*0.05)
		} else {
			outRows = math.Max(1, math.Min(left.EstimatedRows, right.EstimatedRows)*1.2)
		}

		// HashJoin builds on right side and probes with left side.
		rightMemBytes := right.EstimatedRows * estimateRowWidth(n.Right.Schema())
		joinCost := (right.EstimatedRows * hashBuildWeight) + (left.EstimatedRows * localCPUWeight)
		memCost := rightMemBytes * memoryByteWeight

		return CostEstimate{
			EstimatedRows:  outRows,
			TransferBytes:  left.TransferBytes + right.TransferBytes,
			RemoteScanCost: left.RemoteScanCost + right.RemoteScanCost,
			NetworkCost:    left.NetworkCost + right.NetworkCost,
			LocalCPUCost:   left.LocalCPUCost + right.LocalCPUCost,
			JoinCost:       left.JoinCost + right.JoinCost + joinCost,
			MemoryCost:     left.MemoryCost + right.MemoryCost + memCost,
			TotalCost:      left.TotalCost + right.TotalCost + joinCost + memCost,
		}

	case *planner.LogicalSort:
		in := EstimateCost(n.Input)
		rows := math.Max(1, in.EstimatedRows)
		cpu := rows * math.Log2(math.Max(2, rows)) * localCPUWeight
		mem := rows * estimateRowWidth(n.Schema()) * memoryByteWeight
		return CostEstimate{
			EstimatedRows:  in.EstimatedRows,
			TransferBytes:  in.TransferBytes,
			RemoteScanCost: in.RemoteScanCost,
			NetworkCost:    in.NetworkCost,
			LocalCPUCost:   in.LocalCPUCost + cpu,
			JoinCost:       in.JoinCost,
			MemoryCost:     in.MemoryCost + mem,
			TotalCost:      in.TotalCost + cpu + mem,
		}

	case *planner.LogicalProject:
		in := EstimateCost(n.Input)
		cpu := in.EstimatedRows * (localCPUWeight * 0.5)
		return CostEstimate{
			EstimatedRows:  in.EstimatedRows,
			TransferBytes:  in.TransferBytes,
			RemoteScanCost: in.RemoteScanCost,
			NetworkCost:    in.NetworkCost,
			LocalCPUCost:   in.LocalCPUCost + cpu,
			JoinCost:       in.JoinCost,
			MemoryCost:     in.MemoryCost,
			TotalCost:      in.TotalCost + cpu,
		}

	case *planner.LogicalLimit:
		in := EstimateCost(n.Input)
		rows := in.EstimatedRows
		if n.Limit != nil && float64(*n.Limit) < rows {
			rows = float64(*n.Limit)
		}
		in.EstimatedRows = rows
		return in

	case *planner.LogicalAggregate:
		in := EstimateCost(n.Input)
		outRows := 1.0
		if len(n.GroupBy) > 0 {
			outRows = math.Max(1, in.EstimatedRows*0.25)
		}
		cpu := in.EstimatedRows * localCPUWeight * 2
		mem := outRows * estimateRowWidth(n.Schema()) * memoryByteWeight
		return CostEstimate{
			EstimatedRows:  outRows,
			TransferBytes:  in.TransferBytes,
			RemoteScanCost: in.RemoteScanCost,
			NetworkCost:    in.NetworkCost,
			LocalCPUCost:   in.LocalCPUCost + cpu,
			JoinCost:       in.JoinCost,
			MemoryCost:     in.MemoryCost + mem,
			TotalCost:      in.TotalCost + cpu + mem,
		}

	case *planner.LogicalDistinct:
		in := EstimateCost(n.Input)
		outRows := math.Max(1, in.EstimatedRows*0.5)
		cpu := in.EstimatedRows * localCPUWeight
		mem := outRows * estimateRowWidth(n.Schema()) * memoryByteWeight
		in.EstimatedRows = outRows
		in.LocalCPUCost += cpu
		in.MemoryCost += mem
		in.TotalCost += cpu + mem
		return in

	default:
		return CostEstimate{EstimatedRows: defaultTableRows}
	}
}

func estimateSelectivity(expr parser.Expr) float64 {
	if expr == nil {
		return 1.0
	}
	switch e := expr.(type) {
	case parser.BinaryExpr:
		switch e.Op {
		case "AND":
			return estimateSelectivity(e.Left) * estimateSelectivity(e.Right)
		case "OR":
			s := estimateSelectivity(e.Left) + estimateSelectivity(e.Right)
			if s > 0.9 {
				return 0.9
			}
			return s
		case "=":
			return 0.20
		case "!=":
			return 0.80
		case "<", "<=", ">", ">=", "LIKE", "ILIKE":
			return 0.35
		default:
			return 0.50
		}
	case parser.UnaryExpr:
		switch e.Op {
		case "IS NULL":
			return 0.10
		case "IS NOT NULL":
			return 0.90
		case "NOT":
			return math.Max(0.05, 1.0-estimateSelectivity(e.Expr))
		default:
			return 0.50
		}
	case parser.InExpr:
		if e.Not {
			return 0.75
		}
		return 0.25
	default:
		return 0.50
	}
}

func estimateRowWidth(schema []planner.ColumnSchema) float64 {
	if len(schema) == 0 {
		return 32
	}
	var width float64
	for _, c := range schema {
		switch c.TypeOID {
		case result.OIDBool:
			width += 1
		case result.OIDInt2:
			width += 2
		case result.OIDInt4, result.OIDFloat4, result.OIDDate:
			width += 4
		case result.OIDInt8, result.OIDFloat8, result.OIDTimestamp, result.OIDTimestamptz:
			width += 8
		case result.OIDNumeric, result.OIDUUID:
			width += 16
		default:
			width += 32 // average text/varchar estimate
		}
	}
	return width
}

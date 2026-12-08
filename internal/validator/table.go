package validator

import (
	"context"
	"fmt"
	"strings"

	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/result"
)

// BoundTable links a FROM/JOIN table reference to its resolved catalog metadata.
type BoundTable struct {
	Alias string
	Ref   parser.TableRef
	Meta  *catalog.TableMeta
}

type tableScope struct {
	byAlias map[string]*BoundTable
	order   []*BoundTable
}

func newTableScope() *tableScope {
	return &tableScope{
		byAlias: make(map[string]*BoundTable),
	}
}

func (s *tableScope) add(bt *BoundTable) error {
	key := strings.ToLower(bt.Alias)
	if _, exists := s.byAlias[key]; exists {
		return result.NewError("42712", fmt.Sprintf("table name or alias %q specified more than once", bt.Alias))
	}
	s.byAlias[key] = bt
	s.order = append(s.order, bt)
	return nil
}

func (s *tableScope) get(alias string) (*BoundTable, bool) {
	bt, ok := s.byAlias[strings.ToLower(alias)]
	return bt, ok
}

func (v *Validator) resolveTables(ctx context.Context, stmt *parser.SelectStatement) (*tableScope, error) {
	scope := newTableScope()

	baseMeta, err := v.catalog.ResolveTable(ctx, stmt.From)
	if err != nil {
		return nil, err
	}
	if err := scope.add(&BoundTable{
		Alias: stmt.From.EffectiveName(),
		Ref:   stmt.From,
		Meta:  baseMeta,
	}); err != nil {
		return nil, err
	}

	for _, j := range stmt.Joins {
		meta, err := v.catalog.ResolveTable(ctx, j.Table)
		if err != nil {
			return nil, err
		}
		if err := scope.add(&BoundTable{
			Alias: j.Table.EffectiveName(),
			Ref:   j.Table,
			Meta:  meta,
		}); err != nil {
			return nil, err
		}
	}

	return scope, nil
}

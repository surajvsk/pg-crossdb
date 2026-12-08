package executor

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/surajvsk/pg-crossdb/internal/catalog"
	"github.com/surajvsk/pg-crossdb/internal/connector"
	"github.com/surajvsk/pg-crossdb/internal/gateway"
	"github.com/surajvsk/pg-crossdb/internal/parser"
	"github.com/surajvsk/pg-crossdb/internal/planner"
	"github.com/surajvsk/pg-crossdb/internal/result"
	"github.com/surajvsk/pg-crossdb/internal/validator"
)

// OptimizeFunc transforms a LogicalPlan before physical planning (wired in Phase 5).
type OptimizeFunc func(lp planner.LogicalPlan) planner.LogicalPlan

// CostSummaryFunc optionally produces a cost summary line for EXPLAIN output.
type CostSummaryFunc func(lp planner.LogicalPlan) string

// Engine connects the gateway to the full SQL parse -> validate -> plan -> execute pipeline.
type Engine struct {
	catalog     *catalog.Catalog
	validator   *validator.Validator
	executor    *Executor
	optimize    OptimizeFunc
	costSummary CostSummaryFunc
	builtins    *gateway.DefaultHandler
	logger      *slog.Logger
}

// NewEngine constructs a ready-to-use query Engine implementing gateway.QueryHandler.
func NewEngine(connMgr *connector.Manager, cat *catalog.Catalog, logger *slog.Logger) *Engine {
	if logger == nil {
		logger = slog.Default()
	}
	var aliasesFn func() []string
	if connMgr != nil {
		aliasesFn = connMgr.Aliases
	}
	return &Engine{
		catalog:   cat,
		validator: validator.NewValidator(cat),
		executor:  NewExecutor(connMgr, DefaultMemoryLimitBytes),
		builtins:  &gateway.DefaultHandler{AliasesProvider: aliasesFn},
		logger:    logger,
	}
}

// SetOptimizer registers a logical-plan optimization pass and optional EXPLAIN cost summary.
func (e *Engine) SetOptimizer(fn OptimizeFunc, costFn CostSummaryFunc) {
	e.optimize = fn
	e.costSummary = costFn
}

// SetMemoryLimit sets the per-query memory ceiling in bytes.
func (e *Engine) SetMemoryLimit(limitBytes int64) {
	if limitBytes > 0 {
		e.executor.memoryLimit = limitBytes
	}
}

// HandleQuery implements gateway.QueryHandler.
func (e *Engine) HandleQuery(ctx context.Context, session *gateway.Session, rawSQL string) (*result.ResultSet, error) {
	trimmed := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(rawSQL), ";"))
	if trimmed == "" {
		return nil, nil
	}

	if isBuiltinCommand(trimmed) {
		return e.builtins.HandleQuery(ctx, session, trimmed)
	}

	start := time.Now()

	stmt, err := parser.Parse(trimmed)
	if err != nil {
		return nil, err
	}

	vq, err := e.validator.Validate(ctx, stmt)
	if err != nil {
		return nil, err
	}

	lp, err := planner.BuildLogicalPlan(vq)
	if err != nil {
		return nil, err
	}

	if e.optimize != nil {
		lp = e.optimize(lp)
	}

	pp, err := planner.BuildPhysicalPlan(lp)
	if err != nil {
		return nil, err
	}

	if stmt.Explain {
		rs := planner.FormatExplain(pp)
		if e.costSummary != nil {
			rs.Rows = append(rs.Rows, []any{"Cost Estimate: " + e.costSummary(lp)})
		}
		return rs, nil
	}

	rs, err := e.executor.Execute(ctx, pp)
	if err != nil {
		return nil, err
	}

	e.logger.Debug("query executed",
		"duration_ms", time.Since(start).Milliseconds(),
		"rows", len(rs.Rows),
	)
	return rs, nil
}

func isBuiltinCommand(trimmed string) bool {
	upper := strings.ToUpper(trimmed)
	switch {
	case upper == "SELECT 1",
		upper == "SELECT VERSION()",
		upper == "SELECT CURRENT_DATABASE()",
		upper == "SELECT CURRENT_USER",
		upper == "SHOW DATABASES",
		strings.HasPrefix(upper, "SET "),
		strings.HasPrefix(upper, "SHOW "):
		return true
	default:
		return false
	}
}

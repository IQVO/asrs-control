package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// tracerName is the instrumentation scope of the tool spans ("mcp.tool <name>").
const tracerName = "github.com/IQVO/asrs-control/internal/adapters/inbound/mcp"

// traceToolCalls opens one span per tools/call, calls the SDK refuses included (ADR 0009). The
// client-chosen tool name is bounded to the registered ones and no error text is recorded: a tool
// error can quote the arguments.
func traceToolCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok || call.Params == nil {
			return next(ctx, method, req)
		}
		name := spanTool(call.Params.Name)
		ctx, span := otel.Tracer(tracerName).Start(ctx, "mcp.tool "+name,
			trace.WithAttributes(attribute.String("mcp.tool.name", name)))
		defer span.End()
		res, err := next(ctx, method, req)
		if r, isTool := res.(*mcp.CallToolResult); err != nil || (isTool && r != nil && r.IsError) {
			span.SetStatus(codes.Error, "tool call failed")
		}
		return res, err
	}
}

// spanTool returns name when it is a registered tool, else "unknown".
func spanTool(name string) string {
	switch name {
	case "list_asrs", "get_asrs_state", "get_asrs_capacity", "get_storage_job", "list_storage_jobs", "list_position_blocks":
		return name
	}
	return "unknown"
}

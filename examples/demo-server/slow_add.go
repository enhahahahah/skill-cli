package main

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type slowAddArgs struct {
	A       float64 `json:"a"`
	B       float64 `json:"b"`
	Seconds int     `json:"seconds"`
}

func registerSlowAdd(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "slow_add", Description: "Wait 1-60 seconds, then add two numbers. Read-only demo; cooperates with cancellation.",
		InputSchema: map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []string{"a", "b", "seconds"},
			"properties": map[string]any{
				"a": map[string]any{"type": "number"}, "b": map[string]any{"type": "number"},
				"seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 60},
			},
		},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in slowAddArgs) (*mcp.CallToolResult, any, error) {
		result, err := slowAdd(ctx, in)
		return nil, result, err
	})
}

func slowAdd(ctx context.Context, in slowAddArgs) (map[string]any, error) {
	if in.Seconds < 1 || in.Seconds > 60 {
		return nil, fmt.Errorf("seconds must be an integer between 1 and 60")
	}
	timer := time.NewTimer(time.Duration(in.Seconds) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return map[string]any{"sum": in.A + in.B, "waited_seconds": in.Seconds}, nil
	}
}

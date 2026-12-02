package main

import (
	"context"
	"errors"
	"testing"
)

func TestSlowAddCompletionAndValidation(t *testing.T) {
	result, err := slowAdd(context.Background(), slowAddArgs{A: 2, B: 3, Seconds: 1})
	if err != nil || result["sum"] != float64(5) || result["waited_seconds"] != 1 {
		t.Fatal(result, err)
	}
	for _, seconds := range []int{-1, 0, 61} {
		if _, err := slowAdd(context.Background(), slowAddArgs{Seconds: seconds}); err == nil {
			t.Fatal("invalid duration accepted", seconds)
		}
	}
}

func TestSlowAddCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := slowAdd(ctx, slowAddArgs{A: 2, B: 3, Seconds: 60})
	if result != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(result, err)
	}
}

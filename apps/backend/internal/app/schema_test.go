package app_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/app"
)

func TestSchemaReady(t *testing.T) {
	tests := []struct {
		have, want int
		ok         bool
	}{
		{have: 1, want: 1, ok: true},
		{have: 2, want: 1, ok: true}, // D-44 expand/contract: a newer schema serves older code
		{have: 0, want: 1, ok: false},
		{have: 3, want: 4, ok: false},
	}
	for _, tt := range tests {
		if err := app.SchemaReady(tt.have, tt.want); (err == nil) != tt.ok {
			t.Errorf("SchemaReady(%d, %d) = %v, want ok=%v", tt.have, tt.want, err, tt.ok)
		}
	}
}

func TestSchemaCheck(t *testing.T) {
	ctx := context.Background()
	at := func(v int, err error) func(context.Context) (int, error) {
		return func(context.Context) (int, error) { return v, err }
	}
	if err := app.SchemaCheck(at(1, nil), 1)(ctx); err != nil {
		t.Fatalf("current schema: %v", err)
	}
	if err := app.SchemaCheck(at(0, nil), 1)(ctx); err == nil {
		t.Fatal("schema behind: want error")
	}
	boom := errors.New("db down")
	if err := app.SchemaCheck(at(0, boom), 1)(ctx); !errors.Is(err, boom) {
		t.Fatalf("db error: got %v, want wrapped boom", err)
	}
}

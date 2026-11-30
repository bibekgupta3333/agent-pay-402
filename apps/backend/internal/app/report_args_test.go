package app_test

import (
	"errors"
	"testing"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/app"
)

func TestReportArgs(t *testing.T) {
	for _, tc := range []struct {
		args []string
		day  time.Time
		bad  bool
	}{
		{args: []string{"report"}},
		{args: []string{"report", "2026-11-28"}, day: time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)},
		{args: []string{"report", "2026-02-30"}, bad: true},
		{args: []string{"report", "0000-01-01"}, bad: true},
		{args: []string{"report", "2026-11-28", "extra"}, bad: true},
		{args: []string{"audit", "2026-11-28"}, bad: true},
	} {
		cmd, err := app.ParseArgs(tc.args)
		if tc.bad {
			if !errors.Is(err, app.ErrUsage) {
				t.Fatalf("ParseArgs(%v) = %v, want usage error", tc.args, err)
			}
		} else if err != nil || cmd.Mode != app.ModeReport || !cmd.ReportDay.Equal(tc.day) {
			t.Fatalf("ParseArgs(%v) = %+v, %v", tc.args, cmd, err)
		}
	}
}

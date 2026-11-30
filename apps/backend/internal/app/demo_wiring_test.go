package app

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/config"
)

func TestDemoRoutesAbsentWithoutDemoMode(t *testing.T) {
	for _, tc := range []struct {
		name        string
		enabled     bool
		facilitator config.Facilitator
		want        int
	}{
		{"disabled", false, config.FacilitatorMock, http.StatusNotFound},
		{"public", true, config.FacilitatorPublic, http.StatusNotFound},
		{"mock demo", true, config.FacilitatorMock, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, err := New(Deps{
				Config: config.Config{
					DemoMode: tc.enabled, Facilitator: tc.facilitator, AdminToken: config.NewSecret([]byte("test-demo-admin")),
				},
				Log: slog.New(slog.DiscardHandler), Clock: clock.System{},
				NewTicker: func(time.Duration) Ticker { return nil }, After: time.After,
				DemoRoutes: func(admin *gin.RouterGroup) {
					admin.POST("/demo/reset", func(c *gin.Context) { c.Status(http.StatusOK) })
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			unauthenticated := http.StatusNotFound
			if tc.want == http.StatusOK {
				unauthenticated = http.StatusUnauthorized
			}
			server := app.apiServer()
			for _, request := range []struct {
				token string
				want  int
			}{
				{"Bearer test-demo-admin", tc.want},
				{"", unauthenticated},
			} {
				req := httptest.NewRequest(http.MethodPost, "/v1/admin/demo/reset", nil)
				req.Header.Set("Authorization", request.token)
				rec := httptest.NewRecorder()
				server.handler.ServeHTTP(rec, req)
				if rec.Code != request.want {
					t.Fatalf("demo reset = %d, want %d", rec.Code, request.want)
				}
			}
		})
	}
}

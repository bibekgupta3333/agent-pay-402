package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/gin-gonic/gin"
)

// RequestIDHeader carries the request ID in both directions.
const RequestIDHeader = "X-Request-ID"

// requestIDKey is the gin.Context key holding the request ID.
const requestIDKey = "request_id"

// maxRequestIDLen bounds a caller-supplied ID so it cannot bloat every log line.
const maxRequestIDLen = 128

// RequestID reuses a valid incoming X-Request-ID or generates one, stores it on the
// context and echoes it on the response (D-34: every log line carries request_id).
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(RequestIDHeader)
		if !ValidRequestID(id) {
			id = newRequestID()
		}
		c.Set(requestIDKey, id)
		c.Header(RequestIDHeader, id)
		c.Next()
	}
}

// RequestIDFrom returns the request ID set by the RequestID middleware, or "".
func RequestIDFrom(c *gin.Context) string { return c.GetString(requestIDKey) }

// ValidRequestID accepts 1..128 printable ASCII characters without spaces, so a
// caller cannot inject control characters or huge values into our logs.
func ValidRequestID(id string) bool {
	if id == "" || len(id) > maxRequestIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] <= ' ' || id[i] > '~' {
			return false
		}
	}
	return true
}

func newRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never returns an error.
	return hex.EncodeToString(b[:])
}

// RequestLogger replaces Gin's default logger with one slog line per request (D-29, D-34).
// It sits outside Recovery, so a recovered panic is logged here with status 500.
func RequestLogger(log *slog.Logger, clk Clock) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := clk.Now()
		c.Next()
		// Only these fields are logged: never headers (Authorization carries keys) or the query.
		attrs := []slog.Attr{
			slog.String("method", c.Request.Method),
			slog.String("path", c.Request.URL.Path),
			slog.Int("status", c.Writer.Status()),
			slog.Float64("latency_ms", float64(clk.Now().Sub(start).Microseconds())/1000),
			slog.String("request_id", RequestIDFrom(c)),
		}
		if p, ok := PrincipalFrom(c); ok {
			attrs = append(attrs, slog.String("agent_id", p.AgentID)) // D-34
		}
		log.LogAttrs(c.Request.Context(), slog.LevelInfo, "http request", attrs...)
	}
}

// Recovery replaces gin.Recovery: it logs the panic and stack with request_id through
// slog and answers with a problem+json 500 (D-33). http.ErrAbortHandler is re-panicked
// so net/http aborts the response as intended.
func Recovery(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(rec)
			}
			log.LogAttrs(c.Request.Context(), slog.LevelError, "http panic",
				slog.Any("panic", rec),
				slog.String("method", c.Request.Method),
				slog.String("path", c.Request.URL.Path),
				slog.String("request_id", RequestIDFrom(c)),
				slog.String("stack", string(debug.Stack())),
			)
			if c.Writer.Written() {
				c.Abort()
				return
			}
			WriteProblem(c, Internal(fmt.Errorf("panic: %v", rec)))
		}()
		c.Next()
	}
}

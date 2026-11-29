package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

// ProblemContentType is the RFC 9457 media type for error bodies (D-33).
const ProblemContentType = "application/problem+json"

// ProblemTypeBase prefixes every problem `type` URI: the URI is this base plus the code
// (api-design.md §1.7). Clients switch on `code`; `type` is the RFC 9457 identifier.
const ProblemTypeBase = "https://agentpay.dev/problems/"

// Code is a stable, machine-readable error code (D-33). Clients switch on it, never on
// title or detail, so a code's spelling and HTTP status never change once shipped.
type Code string

// The error-code catalogue, exactly as api-design.md §1.7 lists it.
const (
	CodeInvalidRequest         Code = "invalid_request"
	CodeIdempotencyKeyRequired Code = "idempotency_key_required"
	CodeUnauthenticated        Code = "unauthenticated"
	CodeForbidden              Code = "forbidden"
	CodeNotFound               Code = "not_found"
	CodeMethodNotAllowed       Code = "method_not_allowed"
	CodeIdempotencyConflict    Code = "idempotency_conflict"
	CodeRequestInProgress      Code = "request_in_progress"
	CodeInvalidState           Code = "invalid_state"
	CodeVersionConflict        Code = "version_conflict"
	CodeDemoInProgress         Code = "demo_in_progress"
	CodePayloadTooLarge        Code = "payload_too_large"
	CodeRateLimited            Code = "rate_limited"
	CodeInsufficientBudget     Code = "insufficient_budget"
	CodePolicyDenied           Code = "policy_denied"
	CodePriceExceedsMax        Code = "price_exceeds_max"
	CodeInternal               Code = "internal"
	CodeUpstreamFailed         Code = "upstream_failed"
	CodePaymentFailed          Code = "payment_failed"
	CodeNotReady               Code = "not_ready"
)

// Codes lists the whole catalogue in api-design.md order. Pure; returns a fresh slice.
func Codes() []Code {
	return []Code{
		CodeInvalidRequest, CodeIdempotencyKeyRequired, CodeUnauthenticated, CodeForbidden,
		CodeNotFound, CodeMethodNotAllowed, CodeIdempotencyConflict, CodeRequestInProgress,
		CodeInvalidState, CodeVersionConflict, CodeDemoInProgress, CodePayloadTooLarge,
		CodeRateLimited, CodeInsufficientBudget, CodePolicyDenied, CodePriceExceedsMax,
		CodeInternal, CodeUpstreamFailed, CodePaymentFailed, CodeNotReady,
	}
}

// Spec returns the HTTP status and title of a code; ok is false for a code outside the
// catalogue. Status 402 never appears: it is reserved for x402 (api-design.md §1.7). Pure.
func (c Code) Spec() (status int, title string, ok bool) {
	switch c {
	case CodeInvalidRequest:
		return http.StatusBadRequest, "Invalid request", true
	case CodeIdempotencyKeyRequired:
		return http.StatusBadRequest, "Idempotency key required", true
	case CodeUnauthenticated:
		return http.StatusUnauthorized, "Unauthenticated", true
	case CodeForbidden:
		return http.StatusForbidden, "Forbidden", true
	case CodeNotFound:
		return http.StatusNotFound, "Not found", true
	case CodeMethodNotAllowed:
		return http.StatusMethodNotAllowed, "Method not allowed", true
	case CodeIdempotencyConflict:
		return http.StatusConflict, "Idempotency conflict", true
	case CodeRequestInProgress:
		return http.StatusConflict, "Request in progress", true
	case CodeInvalidState:
		return http.StatusConflict, "Invalid state", true
	case CodeVersionConflict:
		return http.StatusConflict, "Version conflict", true
	case CodeDemoInProgress:
		return http.StatusConflict, "Demo in progress", true
	case CodePayloadTooLarge:
		return http.StatusRequestEntityTooLarge, "Payload too large", true
	case CodeRateLimited:
		return http.StatusTooManyRequests, "Rate limited", true
	case CodeInsufficientBudget:
		return http.StatusUnprocessableEntity, "Insufficient budget", true
	case CodePolicyDenied:
		return http.StatusUnprocessableEntity, "Policy denied", true
	case CodePriceExceedsMax:
		return http.StatusUnprocessableEntity, "Price exceeds maximum", true
	case CodeInternal:
		return http.StatusInternalServerError, "Internal error", true
	case CodeUpstreamFailed:
		return http.StatusBadGateway, "Upstream failed", true
	case CodePaymentFailed:
		return http.StatusBadGateway, "Payment failed", true
	case CodeNotReady:
		return http.StatusServiceUnavailable, "Not ready", true
	default:
		return 0, "", false
	}
}

// FieldError is one entry of the `errors` extension on invalid_request.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Error is what handlers and middleware return for any non-2xx outcome. Handlers call
// Abort(c, err) and return; the Problems middleware turns it into problem+json, so
// handlers never build response bodies for errors (D-33).
type Error struct {
	Code   Code
	Detail string // shown to the client; never set it from an internal error's text
	// Err is the internal cause. It is logged, never sent to the client.
	Err error

	// Extension members (api-design.md §1.7); zero values are omitted.
	PaymentID string
	Reason    string
	Errors    []FieldError
}

// NewError returns an *Error for code with a client-facing detail.
func NewError(code Code, detail string) *Error { return &Error{Code: code, Detail: detail} }

// Internal wraps an unexpected error as a 500. The cause is logged; the client only sees
// a generic detail.
func Internal(err error) *Error { return &Error{Code: CodeInternal, Err: err} }

func (e *Error) Error() string {
	msg := string(e.Code)
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

// Problem is an RFC 9457 error body with our stable machine-readable code (D-33).
type Problem struct {
	Type      string       `json:"type"`
	Title     string       `json:"title"`
	Status    int          `json:"status"`
	Code      Code         `json:"code"`
	Detail    string       `json:"detail,omitempty"`
	Instance  string       `json:"instance,omitempty"`
	RequestID string       `json:"request_id,omitempty"`
	PaymentID string       `json:"payment_id,omitempty"`
	Reason    string       `json:"reason,omitempty"`
	Errors    []FieldError `json:"errors,omitempty"`
}

// internalDetail is the only detail a 500 ever carries: internal error text stays in logs.
const internalDetail = "internal server error"

// NewProblem maps e to its wire body for the request path instance. A code outside the
// catalogue is a bug and becomes a generic 500, as does CodeInternal: its detail is fixed
// so internal error text never leaks. Pure.
func NewProblem(e *Error, instance, requestID string) Problem {
	code, detail := e.Code, e.Detail
	status, title, ok := code.Spec()
	if !ok || code == CodeInternal {
		code, detail = CodeInternal, internalDetail
		status, title, _ = CodeInternal.Spec()
	}
	p := Problem{
		Type:      ProblemTypeBase + string(code),
		Title:     title,
		Status:    status,
		Code:      code,
		Detail:    detail,
		Instance:  instance,
		RequestID: requestID,
	}
	if code != CodeInternal {
		p.PaymentID, p.Reason, p.Errors = e.PaymentID, e.Reason, e.Errors
	}
	return p
}

// Abort records err on the request and stops the handler chain; the Problems middleware
// writes the response. Any error that is not an *Error becomes a 500.
func Abort(c *gin.Context, err error) {
	if err == nil {
		err = errors.New("httpapi.Abort called with a nil error")
	}
	_ = c.Error(err) // returns the wrapped *gin.Error; nothing to check
	c.Abort()
}

// Problems is the one place errors become responses (D-33). After the chain runs, if a
// handler or middleware called Abort and nothing has been written, it writes the last
// error as problem+json. Internal errors are logged with request_id; their text is not sent.
func Problems(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		if len(c.Errors) == 0 || c.Writer.Written() {
			return
		}
		err := c.Errors.Last().Err
		var e *Error
		if !errors.As(err, &e) {
			e = Internal(err)
		}
		if status, _, ok := e.Code.Spec(); !ok || status >= http.StatusInternalServerError {
			log.LogAttrs(c.Request.Context(), slog.LevelError, "request failed",
				slog.String("code", string(e.Code)),
				slog.String("err", e.Error()),
				slog.String("method", c.Request.Method),
				slog.String("path", c.Request.URL.Path),
				slog.String("request_id", RequestIDFrom(c)),
			)
		}
		WriteProblem(c, e)
	}
}

// WriteProblem writes e as problem+json with instance = request path and the request ID,
// and aborts the chain. Most code calls Abort instead; Recovery and NoRoute use this.
func WriteProblem(c *gin.Context, e *Error) {
	p := NewProblem(e, c.Request.URL.Path, RequestIDFrom(c))
	body, err := json.Marshal(p)
	if err != nil { // Problem holds only strings and ints; this cannot happen.
		body = fmt.Appendf(nil, `{"type":%q,"status":500,"code":"internal"}`, ProblemTypeBase+"internal")
		p.Status = http.StatusInternalServerError
	}
	if p.Code == CodeUnauthenticated {
		c.Header("WWW-Authenticate", "Bearer") // RFC 9110 §11.6.1: a 401 names the scheme
	}
	c.Data(p.Status, ProblemContentType, body)
	c.Abort()
}

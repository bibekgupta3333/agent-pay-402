package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
)

// ProblemContentType is the RFC 9457 media type for error bodies (D-33).
const ProblemContentType = "application/problem+json"

// Problem is an RFC 9457 error body with our stable machine-readable code (D-33).
type Problem struct {
	Type      string `json:"type"`
	Title     string `json:"title"`
	Status    int    `json:"status"`
	Code      string `json:"code"`
	Detail    string `json:"detail,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// NewProblem builds a Problem for status with a stable code. Pure.
func NewProblem(status int, code, detail string) Problem {
	return Problem{
		Type:   "about:blank",
		Title:  http.StatusText(status),
		Status: status,
		Code:   code,
		Detail: detail,
	}
}

// WriteProblem aborts the request with a problem+json body carrying the request ID.
func WriteProblem(c *gin.Context, status int, code, detail string) {
	p := NewProblem(status, code, detail)
	p.RequestID = RequestIDFrom(c)
	body, _ := json.Marshal(p) // Problem has only strings and ints; Marshal cannot fail.
	c.Data(status, ProblemContentType, body)
	c.Abort()
}

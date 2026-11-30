package httpapi

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// LocalAdminCORS allows the local dashboard to call the bearer-authenticated admin API.
func LocalAdminCORS() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		if path != "/v1/admin" && !strings.HasPrefix(path, "/v1/admin/") {
			return
		}
		c.Writer.Header().Add("Vary", "Origin")
		origin := c.GetHeader("Origin")
		if origin != "http://localhost:3000" && origin != "http://127.0.0.1:3000" {
			return
		}
		c.Header("Access-Control-Allow-Origin", origin)
		c.Header("Access-Control-Expose-Headers", "ETag, X-Request-ID, Idempotency-Replayed")
		if c.Request.Method == http.MethodOptions && c.GetHeader("Access-Control-Request-Method") != "" {
			c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, If-Match")
			c.AbortWithStatus(http.StatusNoContent)
		}
	}
}

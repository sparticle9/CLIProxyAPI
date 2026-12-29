package api

import (
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

const gatewayCallerHeader = "X-Ghai-Caller"

// gatewayCallerScope accepts an opaque downstream identity only from a
// dedicated, authenticated gateway key. The key must not be used by clients.
func gatewayCallerScope(trustedKey string) gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header.Values(gatewayCallerHeader)
		c.Request.Header.Del(gatewayCallerHeader)
		principal := c.GetString("userApiKey")
		trusted := trustedKey != "" && principal != "" && subtle.ConstantTimeCompare([]byte(principal), []byte(trustedKey)) == 1
		if !trusted {
			if len(values) != 0 {
				closeUnconsumedRequestOnAbort(c)
				c.AbortWithStatus(http.StatusUnauthorized)
				return
			}
			c.Next()
			return
		}
		authorization := c.Request.Header.Values("Authorization")
		if c.GetString("accessProvider") != sdkaccess.DefaultAccessProviderName || len(authorization) != 1 ||
			!strings.HasPrefix(authorization[0], "Bearer ") ||
			subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(authorization[0], "Bearer ")), []byte(trustedKey)) != 1 {
			closeUnconsumedRequestOnAbort(c)
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if len(values) != 1 || len(values[0]) != 64 || strings.ToLower(values[0]) != values[0] {
			closeUnconsumedRequestOnAbort(c)
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if _, errDecode := hex.DecodeString(values[0]); errDecode != nil {
			closeUnconsumedRequestOnAbort(c)
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		identity := "ghai-v1:" + values[0]
		c.Set("userApiKey", identity)
		ctx := handlers.WithGatewayCaller(c.Request.Context(), principal, c.GetString("accessProvider"), identity)
		c.Request = c.Request.WithContext(coreusage.WithAPIKey(ctx, identity))
		c.Next()
	}
}

// The tunnel manages key-based realms itself and cannot represent delegated
// callers. Never admit the shared gateway credential on this route.
func rejectGatewayTunnelKey(trustedKey string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if trustedKey != "" {
			auth := strings.TrimSpace(c.GetHeader("Authorization"))
			parts := strings.SplitN(auth, " ", 2)
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
				auth = strings.TrimSpace(parts[1])
			}
			candidates := []string{auth, strings.TrimSpace(c.GetHeader("X-Goog-Api-Key")), strings.TrimSpace(c.GetHeader("X-Api-Key")), strings.TrimSpace(c.Query("key")), strings.TrimSpace(c.Query("auth_token"))}
			for _, candidate := range candidates {
				if candidate != "" && subtle.ConstantTimeCompare([]byte(candidate), []byte(trustedKey)) == 1 {
					c.AbortWithStatus(http.StatusUnauthorized)
					return
				}
			}
		}
		c.Next()
	}
}

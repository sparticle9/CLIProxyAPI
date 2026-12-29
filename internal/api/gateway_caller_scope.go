package api

import (
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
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
		c.Request = c.Request.WithContext(coreusage.WithAPIKey(c.Request.Context(), identity))
		c.Next()
	}
}

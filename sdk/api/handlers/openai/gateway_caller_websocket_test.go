package openai

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/session"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

func TestGatewayWebsocketTurnPreservesCallerAndReauthenticates(t *testing.T) {
	provider := &revocableWebsocketAccessProvider{}
	access := sdkaccess.NewManager()
	access.SetProviders([]sdkaccess.Provider{provider})
	h := NewOpenAIResponsesAPIHandler(handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, nil))
	h.AccessManager = access
	for _, caller := range []string{"caller-a", "caller-b"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
		req.Header.Set("Authorization", "Bearer key-1")
		req = req.WithContext(handlers.WithGatewayCaller(req.Context(), "key-1", provider.Identifier(), caller))
		c.Request = req
		for _, update := range []bool{true, false} {
			principal, errAuth := h.authenticateResponsesWebsocketTurn(c, req, []byte(`{"type":"response.create"}`), "gpt-5.5", update)
			if errAuth != nil || principal != caller {
				t.Fatalf("caller %s update=%t: principal=%q err=%v", caller, update, principal, errAuth)
			}
			if update && (c.GetString("userApiKey") != caller || c.GetString(handlers.WebsocketCallerScopeKey) != session.CallerScope(caller) || usage.APIKeyFromContext(c.Request.Context()) != caller) {
				t.Fatal("scoped request identity not retained")
			}
		}
	}
	provider.rotated.Store(true)
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	req.Header.Set("Authorization", "Bearer key-1")
	req = req.WithContext(handlers.WithGatewayCaller(req.Context(), "key-1", provider.Identifier(), "caller-a"))
	if _, errAuth := h.authenticateResponsesWebsocketTurn(nil, req, []byte(`{}`), "", false); errAuth == nil || errAuth.StatusCode != http.StatusUnauthorized {
		t.Fatal("changed principal was not rejected")
	}
	access.SetProviders(nil)
	if _, errAuth := h.authenticateResponsesWebsocketTurn(nil, req, []byte(`{}`), "", false); errAuth == nil || errAuth.StatusCode != http.StatusUnauthorized {
		t.Fatal("missing credential provider was not rejected")
	}
}

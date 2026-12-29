package api

import (
	"bytes"
	"encoding/binary"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	configaccess "github.com/router-for-me/CLIProxyAPI/v8/internal/access/config_access"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/codexvideo"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

func TestGatewayCallerScopeWithAccessAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	configaccess.Register(&sdkconfig.SDKConfig{APIKeys: []string{"trusted-gateway", "ordinary-client"}})
	t.Cleanup(func() { configaccess.Register(nil) })
	manager := sdkaccess.NewManager()
	manager.SetProviders(sdkaccess.RegisteredProviders())
	r := gin.New()
	r.Use(AuthMiddleware(manager), gatewayCallerScope("trusted-gateway"))
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, handlers.RequestCallerScope(c)) })
	request := func(key, identity string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Authorization", "Bearer "+key)
		if identity != "" {
			req.Header.Set(gatewayCallerHeader, identity)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	first := request("trusted-gateway", strings.Repeat("a", 64))
	second := request("trusted-gateway", strings.Repeat("b", 64))
	if first.Code != 200 || second.Code != 200 || first.Body.String() == second.Body.String() {
		t.Fatal("authenticated callers were not isolated")
	}
	if got := request("ordinary-client", strings.Repeat("a", 64)); got.Code != 401 {
		t.Fatalf("impersonation status = %d", got.Code)
	}
	if got := request("trusted-gateway", ""); got.Code != 401 {
		t.Fatalf("missing scope status = %d", got.Code)
	}
	if got := request("invalid", strings.Repeat("a", 64)); got.Code != 401 {
		t.Fatalf("invalid credential status = %d", got.Code)
	}
}

func TestGatewayScopeCoversRealtimeRoutesAndClientSecrets(t *testing.T) {
	t.Setenv("CPA_GATEWAY_TRUSTED_KEY", "test-key")
	server := newTestServer(t)
	caller := strings.Repeat("a", 64)
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/v1/realtime"}, {http.MethodPost, "/v1/realtime"},
		{http.MethodPost, "/v1/realtime/calls"}, {http.MethodGet, "/v1/realtime/calls/id"},
		{http.MethodPost, "/v1/realtime/client_secrets"}, {http.MethodPost, "/v1/realtime/sessions"},
		{http.MethodPost, "/v1/realtime/transcription_sessions"}, {http.MethodGet, "/v1/realtime/translations"},
		{http.MethodPost, "/v1/realtime/translations"}, {http.MethodPost, "/v1/realtime/translations/client_secrets"},
		{http.MethodPost, "/v1/realtime/calls/id/hangup"}, {http.MethodPost, "/v1/realtime/calls/id/accept"},
		{http.MethodPost, "/v1/realtime/calls/id/reject"}, {http.MethodPost, "/v1/realtime/calls/id/refer"},
		{http.MethodPost, "/backend-api/codex/responses"}, {http.MethodGet, "/backend-api/codex/responses"},
		{http.MethodPost, "/openai/v1/videos"}, {http.MethodGet, "/muse-code/models"}, {http.MethodGet, "/v1beta/models"},
	} {
		req := httptest.NewRequest(route.method, route.path, nil)
		req.Header.Set("Authorization", "Bearer test-key")
		w := httptest.NewRecorder()
		server.engine.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s missing scope = %d", route.method, route.path, w.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/realtime/client_secrets", strings.NewReader(`{"session":{"type":"realtime","model":"gpt-realtime"}}`))
	req.Header.Set("Authorization", "Bearer test-key")
	req.Header.Set(gatewayCallerHeader, caller)
	w := httptest.NewRecorder()
	server.engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("client secret creation = %d", w.Code)
	}
	secret := ojson.GetBytes(w.Body.Bytes(), "value").String()
	if secret == "" {
		t.Fatal("missing client secret")
	}
	call := httptest.NewRequest(http.MethodPost, "/v1/realtime/calls", strings.NewReader("v=0\r\n"))
	call.Header.Set("Authorization", "Bearer "+secret)
	call.Header.Set("Content-Type", "application/sdp")
	result := httptest.NewRecorder()
	server.engine.ServeHTTP(result, call)
	if result.Code == http.StatusUnauthorized {
		t.Fatal("valid ephemeral client secret was rejected")
	}
}

func TestGatewayKeyCannotEnterTunnelRealm(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/v1/tunnel", rejectGatewayTunnelKey("trusted-gateway"), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, tc := range []struct{ name, path, header, value string }{
		{"bearer", "/v1/tunnel", "Authorization", "Bearer trusted-gateway"},
		{"alternate", "/v1/tunnel", "X-Api-Key", "trusted-gateway"},
		{"google", "/v1/tunnel", "X-Goog-Api-Key", "trusted-gateway"},
		{"query", "/v1/tunnel?key=trusted-gateway", "", ""},
		{"query token", "/v1/tunnel?auth_token=trusted-gateway", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			if tc.header != "" {
				req.Header.Set(tc.header, tc.value)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d", w.Code)
			}
		})
	}
}

func TestGatewayScopeCoversTranscription(t *testing.T) {
	t.Setenv("CPA_GATEWAY_TRUSTED_KEY", "private-client-key")
	cfg := &config.Config{}
	cfg.Codex.AudioTranscriptionEnabled = true
	server := dictationServer(t, cfg)
	request := func(caller string) int {
		req := dictationRequest(t, []byte("not multipart"), "application/json")
		if caller != "" {
			req.Header.Set(gatewayCallerHeader, caller)
		}
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		return w.Code
	}
	if got := request(""); got != http.StatusUnauthorized {
		t.Fatalf("missing caller = %d", got)
	}
	if got := request(strings.Repeat("a", 64)); got != http.StatusBadRequest {
		t.Fatalf("valid caller did not reach parser = %d", got)
	}
}

func TestGatewayCallerScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	alice := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, key, trusted string
		values             []string
		status             int
		want               string
	}{
		{"ordinary caller", "normal", "gateway", nil, 200, "normal"},
		{"ordinary caller cannot impersonate", "normal", "gateway", []string{alice}, 401, ""},
		{"disabled cannot impersonate", "gateway", "", []string{alice}, 401, ""},
		{"gateway requires caller", "gateway", "gateway", nil, 401, ""},
		{"gateway rejects duplicate", "gateway", "gateway", []string{alice, alice}, 401, ""},
		{"gateway rejects malformed", "gateway", "gateway", []string{strings.Repeat("z", 64)}, 401, ""},
		{"gateway rejects uppercase", "gateway", "gateway", []string{strings.Repeat("A", 64)}, 401, ""},
		{"gateway identity", "gateway", "gateway", []string{alice}, 200, "ghai-v1:" + alice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.Use(func(c *gin.Context) { c.Set("userApiKey", tc.key); c.Set("accessProvider", "config-inline"); c.Next() })
			r.Use(gatewayCallerScope(tc.trusted))
			r.GET("/", func(c *gin.Context) {
				if got := c.GetString("userApiKey"); got != tc.want {
					t.Errorf("principal = %q, want %q", got, tc.want)
				}
				if tc.values != nil && c.GetHeader(gatewayCallerHeader) != "" {
					t.Error("identity header leaked")
				}
				if tc.want != "normal" && coreusage.APIKeyFromContext(c.Request.Context()) != tc.want {
					t.Error("context identity differs")
				}
				c.Status(200)
			})
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Authorization", "Bearer "+tc.key)
			for _, v := range tc.values {
				req.Header.Add(gatewayCallerHeader, v)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
		})
	}
}

func TestGatewayCallerScopeIsolatesVideoAndSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := codexvideo.NewStore()
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userApiKey", "gateway")
		c.Set("accessProvider", "config-inline")
		c.Next()
	})
	r.Use(gatewayCallerScope("gateway"))
	r.POST("/files", store.Upload)
	r.GET("/files/:id", func(c *gin.Context) {
		if _, ok := store.Lookup(c, c.Param("id")); !ok {
			c.Status(http.StatusNotFound)
			return
		}
		c.String(http.StatusOK, handlers.RequestCallerScope(c))
	})
	box := func(kind string, parts ...[]byte) []byte {
		data := append(make([]byte, 8), bytes.Join(parts, nil)...)
		binary.BigEndian.PutUint32(data, uint32(len(data)))
		copy(data[4:8], kind)
		return data
	}
	video := bytes.Join([][]byte{box("ftyp", []byte("isom\x00\x00\x02\x00isommp42")), box("moov", box("trak", box("mdia", box("hdlr", make([]byte, 8), []byte("vide"), make([]byte, 13))))), box("mdat", bytes.Repeat([]byte{0xa5}, 4096))}, nil)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("purpose", "user_data"); err != nil {
		t.Fatal(err)
	}
	f, err := mw.CreateFormFile("file", "test.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(video); err != nil {
		t.Fatal(err)
	}
	if err = mw.Close(); err != nil {
		t.Fatal(err)
	}
	alice, bob := strings.Repeat("a", 64), strings.Repeat("b", 64)
	req := httptest.NewRequest(http.MethodPost, "/files", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer gateway")
	req.Header.Set(gatewayCallerHeader, alice)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("upload = %d: %s", w.Code, w.Body.String())
	}
	id := ojson.GetBytes(w.Body.Bytes(), "id").String()
	if id == "" {
		t.Fatal("missing file id")
	}
	get := func(caller string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/files/"+id, nil)
		req.Header.Set("Authorization", "Bearer gateway")
		req.Header.Set(gatewayCallerHeader, caller)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if got := get(bob); got.Code != 404 {
		t.Fatalf("other caller access = %d", got.Code)
	}
	if got := get(alice); got.Code != 200 || got.Body.Len() == 0 {
		t.Fatalf("owner access = %d", got.Code)
	}
}

package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/proxyutil"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func (s *Server) registerTranscriptionRoutes(engine *gin.Engine, optionState *serverOptionConfig) {
	// Register the private chain before request/error loggers or extension middleware can wrap it.
	engine.Use(s.transcriptionAdmission(optionState.engineConfigurator != nil || len(optionState.extraMiddleware) != 0 || optionState.routerConfigurator != nil || normalizeInterceptorHost(optionState.pluginInterceptorHost) != nil))
	if optionState.engineConfigurator != nil {
		optionState.engineConfigurator(engine)
	}
	engine.POST(constant.TranscriptionPath, s.maxRequestBodyBytesMiddleware(), corsMiddleware(), s.exampleAPIKeySafeModeMiddleware(), s.transcriptionAuthMiddleware(), gatewayCallerScope(os.Getenv("CPA_GATEWAY_TRUSTED_KEY")), s.transcribe)

	// Avoid Gin's implicit 307 replay of a private POST from the trailing-slash spelling.
	engine.POST(constant.TranscriptionPath+"/", func(c *gin.Context) { c.AbortWithStatus(http.StatusNotFound) })
}

func (s *Server) transcriptionAuthMiddleware() gin.HandlerFunc {
	manager := s.accessManager
	return func(c *gin.Context) {
		if manager == nil {
			closeUnconsumedRequestOnAbort(c)
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		result, err := manager.AuthenticateWithoutBody(c.Request.Context(), c.Request)
		if err != nil || result == nil {
			status := http.StatusUnauthorized
			if err != nil {
				status = err.HTTPStatusCode()
				if status < 400 || status > 599 {
					status = http.StatusForbidden
				}
			}
			closeUnconsumedRequestOnAbort(c)
			c.AbortWithStatus(status)
			return
		}
		c.Set("userApiKey", result.Principal)
		c.Set("accessProvider", result.Provider)
		if len(result.Metadata) > 0 {
			c.Set("accessMetadata", result.Metadata)
		}
		reqCtx := coreusage.WithAPIKey(c.Request.Context(), result.Principal)
		reqCtx = coreusage.WithAccessProvider(reqCtx, result.Provider)
		reqCtx = coreusage.WithIsNativeKey(reqCtx, coreusage.IsNativeAccessProvider(result.Provider))
		c.Request = c.Request.WithContext(reqCtx)
		c.Next()
	}
}

const (
	transcriptionWireLimit   = 11 << 20
	transcriptionFileLimit   = 10 << 20
	transcriptionFieldLimit  = 64 << 10
	transcriptionResultLimit = 1 << 20
)

var transcriptionSlots = make(chan struct{}, 2)

func (s *Server) transcriptionAdmission(customMiddleware bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		if path.Clean(r.URL.Path) != constant.TranscriptionPath {
			c.Next()
			return
		}
		reject := func(status int) { closeUnconsumedRequestOnAbort(c); c.AbortWithStatus(status) }
		cfg := s.handlers.CurrentConfig()
		if r.URL.EscapedPath() != constant.TranscriptionPath ||
			customMiddleware || cfg == nil || !cfg.CodexAudioTranscriptionEnabled {
			reject(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodOptions {
			c.Next()
			return
		}
		if r.Method != http.MethodPost {
			reject(http.StatusNotFound)
			return
		}
		// Do not expose media to plugin hooks or bypass an installed request policy.
		if h := s.pluginHost; h != nil && (h.HasRequestInterceptors() || h.HasModelRouters() || h.HasExecutorCandidateProvider("codex") || h.HasAuthProvider("codex")) {
			reject(http.StatusServiceUnavailable)
			return
		}
		select {
		case transcriptionSlots <- struct{}{}:
			defer func() { <-transcriptionSlots }()
		default:
			c.Header("Retry-After", "1")
			reject(http.StatusTooManyRequests)
			return
		}
		// Unlike general Gin recovery, never dump a private request, headers or panic value.
		defer func() {
			if recover() != nil {
				reject(http.StatusInternalServerError)
			}
		}()
		if r.ContentLength > transcriptionWireLimit {
			reject(http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(c.Writer, r.Body, transcriptionWireLimit)
		// Cancellation must unblock a stalled upload; the handler still owns its slot until it exits.
		body := r.Body
		stop := context.AfterFunc(r.Context(), func() { _ = body.Close() })
		defer stop()
		c.Next()
	}
}

type transcriptionUpload struct {
	body                                    []byte
	contentType, model, publicModel, format string
}

// Compatibility names select the same Codex route; they never select another provider.
func transcriptionRoutingModel(model string) (string, bool) {
	switch model {
	case "whisper-1", "gpt-transcribe", "gpt-4o-transcribe", "gpt-4o-mini-transcribe":
		return constant.TranscriptionModel, true
	default:
		if strings.Contains(model, "(") || !constant.IsTranscriptionModel(model) {
			return "", false
		}
		// Preserve the credential namespace for auth selection only.
		return model, true
	}
}

// Reframe only the documented fields. Do not spool the audio or forward arbitrary part headers.
func parseTranscription(r *http.Request) (transcriptionUpload, int) {
	var u transcriptionUpload
	mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" || len(params["boundary"]) > 70 || (r.Header.Get("Content-Encoding") != "" && r.Header.Get("Content-Encoding") != "identity") {
		return u, 400
	}
	// Read through EOF, including an epilogue after the closing multipart boundary.
	wire, err := io.ReadAll(io.LimitReader(r.Body, transcriptionWireLimit+1))
	var tooLarge *http.MaxBytesError
	if len(wire) > transcriptionWireLimit || errors.As(err, &tooLarge) {
		return u, 413
	}
	if err != nil {
		return u, 400
	}
	reader := multipart.NewReader(bytes.NewReader(wire), params["boundary"])
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	seen := map[string]bool{}
	u.model = constant.TranscriptionModel
	u.publicModel = u.model
	u.format = "json"
	for {
		p, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return u, 400
		}
		name := p.FormName()
		if seen[name] || p.Header.Get("Content-Transfer-Encoding") != "" {
			return u, 400
		}
		seen[name] = true
		if name == "file" {
			fn := p.FileName()
			if fn == "" || strings.ContainsAny(fn, "\r\n") {
				return u, 400
			}
			h := textproto.MIMEHeader{}
			h.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": fn}))
			ct := p.Header.Get("Content-Type")
			if ct == "" {
				ct = "application/octet-stream"
			}
			if _, _, err := mime.ParseMediaType(ct); err != nil {
				return u, 400
			}
			h.Set("Content-Type", ct)
			part, err := w.CreatePart(h)
			if err != nil {
				return u, 400
			}
			n, err := io.Copy(part, io.LimitReader(p, transcriptionFileLimit+1))
			if n > transcriptionFileLimit {
				return u, 413
			}
			if err != nil || n == 0 {
				return u, 400
			}
			continue
		}
		if p.FileName() != "" {
			return u, 400
		}
		v, err := io.ReadAll(io.LimitReader(p, transcriptionFieldLimit+1))
		if len(v) > transcriptionFieldLimit {
			return u, 413
		}
		if err != nil || !utf8.Valid(v) {
			return u, 400
		}
		val := string(v)
		switch name {
		case "model":
			u.publicModel = val
			model, ok := transcriptionRoutingModel(val)
			if !ok {
				return u, 400
			}
			u.model = model
			val = constant.TranscriptionModel
		case "response_format":
			if val != "text" && val != "json" {
				return u, 400
			}
			u.format = val
		case "stream":
			if val != "false" {
				return u, 400
			}
			continue
		case "temperature":
			n, err := strconv.ParseFloat(val, 64)
			if err != nil || math.IsNaN(n) || n < 0 || n > 1 {
				return u, 400
			}
		case "language", "prompt":
		default:
			return u, 400
		}
		if w.WriteField(name, val) != nil {
			return u, 400
		}
	}
	if !seen["file"] || w.Close() != nil {
		return u, 400
	}
	u.body = buf.Bytes()
	u.contentType = w.FormDataContentType()
	return u, 0
}

type transcriptionUsageExecutor struct{}

func (transcriptionUsageExecutor) Identifier() string { return "codex" }

func (transcriptionUsageExecutor) UsageExecutorType() string { return "transcription" }

type transcriptionUsageError struct {
	status  int
	message string
}

func (e transcriptionUsageError) Error() string { return e.message }

func (e transcriptionUsageError) StatusCode() int { return e.status }

func newTranscriptionUsageError(status int, message string) error {
	if status <= 0 {
		status = http.StatusBadGateway
	}
	return transcriptionUsageError{status: status, message: message}
}

func transcriptionUsageContext(c *gin.Context, publicModel string) context.Context {
	ctx := c.Request.Context()
	if logging.GetRequestID(ctx) == "" {
		if requestID, err := logging.GenerateRequestID(); err == nil {
			logging.SetGinRequestID(c, requestID)
			ctx = logging.WithRequestID(ctx, requestID)
		}
	}
	ctx = logging.WithEndpoint(ctx, http.MethodPost+" "+constant.TranscriptionPath)
	clientIP := strings.TrimSpace(c.Request.RemoteAddr)
	if host, _, err := net.SplitHostPort(clientIP); err == nil {
		clientIP = strings.TrimSpace(host)
	}
	ctx = logging.WithClientRequestMetadata(ctx, logging.ClientRequestMetadata{
		ClientIP:         clientIP,
		ResolvedClientIP: strings.TrimSpace(c.ClientIP()),
		XForwardedFor:    strings.TrimSpace(strings.Join(c.Request.Header.Values("X-Forwarded-For"), ", ")),
		UserAgent:        strings.TrimSpace(c.Request.UserAgent()),
	})
	ctx = logging.WithResponseStatusHolder(ctx)
	ctx = coreusage.WithRequestedModelAlias(ctx, publicModel)
	ctx = coreusage.WithStream(ctx, false)
	return coreusage.CaptureIdentity(ctx)
}

func (s *Server) transcribe(c *gin.Context) {
	cfg := s.getConfig()
	m := s.handlers.AuthManager
	if cfg == nil || !cfg.Codex.AudioTranscriptionEnabled || cfg.Home.Enabled || m == nil || m.HomeEnabled() {
		c.Status(404)
		return
	}
	u, status := parseTranscription(c.Request)
	if status != 0 {
		c.Status(status)
		return
	}
	ctx := c.Request.Context()
	if ctx.Err() != nil {
		c.Status(http.StatusRequestTimeout)
		return
	}
	ctx = transcriptionUsageContext(c, u.publicModel)
	c.Request = c.Request.WithContext(ctx)
	// Reload can disable the operation while a client uploads.
	cfg = s.getConfig()
	if cfg == nil || !cfg.Codex.AudioTranscriptionEnabled || cfg.Home.Enabled {
		c.Status(404)
		return
	}
	a, err := m.SelectTranscriptionAuth(ctx, u.model)
	if err != nil || a.TranscriptionToken() == "" {
		c.Status(503)
		return
	}
	reporter := helps.NewExecutorUsageReporter(ctx, transcriptionUsageExecutor{}, constant.TranscriptionModel, a)
	req := coreexecutor.Request{Model: constant.TranscriptionModel, Payload: u.body}
	opts := coreexecutor.Options{
		Headers: c.Request.Header.Clone(), SourceFormat: translator.FromString(constant.TranscriptionProtocol),
		Metadata: map[string]any{coreexecutor.RequestPathMetadataKey: constant.TranscriptionPath, coreexecutor.RequestedModelMetadataKey: u.publicModel},
	}
	opts.Headers.Set("Content-Type", u.contentType)
	body, ct, err := helps.ApplyMediaPayloadConfigWithAuth(cfg, "codex", req.Model, "codex", u.body, u.contentType, req, opts, a)
	if err != nil {
		c.Status(400)
		return
	}
	proxy := a.ProxyURL
	if proxy == "" {
		proxy = cfg.ProxyURL
	}
	tr, _, err := proxyutil.BuildHTTPTransport(proxy)
	if err != nil {
		c.Status(503)
		return
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if tr != nil {
		client.Transport = tr
		defer tr.CloseIdleConnections()
	}
	client = reporter.TrackHTTPClient(client)
	upstream, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://chatgpt.com/backend-api/transcribe", bytes.NewReader(body))
	if err != nil {
		c.Status(502)
		return
	}
	// Disable net/http's implicit replay of this nonempty upload on transport errors.
	upstream.GetBody = nil
	upstream.Header.Set("Authorization", "Bearer "+a.TranscriptionToken())
	upstream.Header.Set("Content-Type", ct)
	upstream.Header.Set("Accept", "application/json")
	if account, _ := a.Metadata["account_id"].(string); account != "" {
		upstream.Header.Set("Chatgpt-Account-Id", account)
	}
	resp, err := client.Do(upstream)
	if err != nil {
		reporter.PublishFailure(ctx, newTranscriptionUsageError(http.StatusBadGateway, "transcription upstream transport failed"))
		c.Status(502)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, transcriptionResultLimit+1))
	reporter.MarkUpstreamComplete()
	if err != nil || len(data) > transcriptionResultLimit {
		reporter.PublishFailure(ctx, newTranscriptionUsageError(http.StatusBadGateway, "transcription upstream response unreadable"))
		c.Status(502)
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code := "upstream_error"
		if resp.StatusCode == 403 && (strings.EqualFold(resp.Header.Get("Cf-Mitigated"), "challenge") || bytes.Contains(bytes.ToLower(data), []byte("cf_chl"))) {
			code = "upstream_challenge"
		}
		status := resp.StatusCode
		if status < 400 || status > 599 {
			status = 502
		}
		reporter.PublishFailure(ctx, newTranscriptionUsageError(resp.StatusCode, "transcription upstream request failed"))
		c.JSON(status, gin.H{"error": gin.H{"code": code}})
		return
	}
	var result map[string]json.RawMessage
	var text *string
	if !utf8.Valid(data) || json.Unmarshal(data, &result) != nil || json.Unmarshal(result["text"], &text) != nil || text == nil {
		reporter.PublishFailure(ctx, newTranscriptionUsageError(http.StatusBadGateway, "transcription upstream response invalid"))
		c.Status(502)
		return
	}
	reporter.Publish(ctx, coreusage.Detail{})
	if u.format == "text" {
		c.Data(200, "text/plain; charset=utf-8", []byte(*text))
		return
	}
	c.JSON(200, gin.H{"text": *text})
}

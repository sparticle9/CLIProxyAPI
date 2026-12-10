package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
)

func dictationFixture(t *testing.T, data []byte, fields map[string]string) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	p, err := w.CreateFormFile("file", "private-filename.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.Write(data); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		if err = w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), w.FormDataContentType()
}

func dictationRequest(t *testing.T, b []byte, ct string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, constant.TranscriptionPath+"?opaque=private-query", bytes.NewReader(b))
	r.Header.Set("Content-Type", ct)
	r.Header.Set("Authorization", "Bearer private-client-key")
	return r
}

func dictationServer(t *testing.T, cfg *config.Config, opts ...ServerOption) *Server {
	t.Helper()
	cfg.APIKeys = []string{"private-client-key"}
	s := newTestServerWithConfig(t, cfg, opts...)
	s.handlers.AuthManager.RegisterExecutor(&codexSearchCaptureExecutor{})
	a := &auth.Auth{ID: "fixture-dictation", Provider: "codex", Status: auth.StatusActive, Metadata: map[string]any{"access_token": "private-oauth-token", "account_id": "fixture-account"}}
	if _, err := s.handlers.AuthManager.Register(auth.WithSkipPersist(t.Context()), a); err != nil {
		t.Fatal(err)
	}
	reg := registry.GetGlobalRegistry()
	reg.RegisterClient(a.ID, "codex", []*registry.ModelInfo{{ID: constant.TranscriptionModel, Type: constant.TranscriptionProtocol}})
	t.Cleanup(func() { reg.UnregisterClient(a.ID) })
	return s
}

// Rewrite only the pinned origin in this test transport; there is no configurable upstream in the handler.
func mockDictation(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	mock := httptest.NewServer(h)
	t.Cleanup(mock.Close)
	peer, _ := url.Parse(mock.URL)
	old := http.DefaultTransport
	transport := &http.Transport{}
	http.DefaultTransport = codexSearchSIWCTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://chatgpt.com/backend-api/transcribe" || r.Method != "POST" {
			t.Error("unexpected upstream destination")
			return nil, errors.New("unexpected upstream")
		}
		r = r.Clone(r.Context())
		r.URL.Host = peer.Host
		r.URL.Scheme = peer.Scheme
		return transport.RoundTrip(r)
	})
	t.Cleanup(func() { http.DefaultTransport = old; transport.CloseIdleConnections() })
}

func TestTranscriptionMockAndPrivacy(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{true: "full-log", false: "error-log"}[enabled], func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Codex.AudioTranscriptionEnabled = true
			cfg.RequestLog = enabled
			cfg.Payload.Replace = []config.PayloadReplaceRule{{Models: []config.PayloadModelRule{{Name: constant.TranscriptionModel}}, Target: config.PayloadReplaceTarget{Paths: []string{"prompt"}}, Replacements: []config.PayloadReplacement{{"private-prompt": "private-prompt-once"}}}}
			dir := t.TempDir()
			s := dictationServer(t, cfg, WithRequestLoggerFactory(func(*config.Config, string) logging.RequestLogger {
				return logging.NewFileRequestLogger(enabled, dir, "", 10)
			}))
			var captured bytes.Buffer
			old := log.StandardLogger().Out
			log.SetOutput(&captured)
			t.Cleanup(func() { log.SetOutput(old) })
			var calls atomic.Int32
			mockDictation(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer private-oauth-token" || r.Header.Get("Chatgpt-Account-Id") != "fixture-account" || r.Header.Get("Accept") != "application/json" || r.URL.RawQuery != "" {
					t.Error("bad upstream envelope")
				}
				if err := r.ParseMultipartForm(1 << 16); err != nil {
					t.Error("invalid upstream multipart")
					return
				}
				defer r.MultipartForm.RemoveAll()
				file, h, err := r.FormFile("file")
				if err != nil {
					t.Error("missing file")
					return
				}
				defer file.Close()
				data, _ := io.ReadAll(file)
				if h.Filename != "private-filename.wav" || string(data) != "private-audio" || r.FormValue("prompt") != "private-prompt-once" || r.FormValue("model") != constant.TranscriptionModel || r.FormValue("stream") != "" {
					t.Error("multipart field or payload.replace mismatch")
				}
				switch r.FormValue("language") {
				case "empty":
					io.WriteString(w, `{"text":""}`)
				case "malformed":
					io.WriteString(w, `{"text":`)
				case "wrong":
					io.WriteString(w, `{"text":42}`)
				case "oversize":
					io.WriteString(w, strings.Repeat("z", transcriptionResultLimit+1))
				case "challenge":
					w.Header().Set("Cf-Mitigated", "challenge")
					w.WriteHeader(403)
					io.WriteString(w, "private-vendor")
				case "deny":
					w.WriteHeader(403)
					io.WriteString(w, "private-vendor")
				case "redirect":
					w.Header().Set("Location", "https://invalid.invalid/private-vendor")
					w.WriteHeader(307)
				default:
					io.WriteString(w, `{"text":"private-transcript","opaque":"private-vendor"}`)
				}
			})
			for _, tc := range []struct {
				kind, format string
				status       int
				body         string
			}{{"normal", "json", 200, `{"text":"private-transcript"}`}, {"normal", "text", 200, "private-transcript"}, {"empty", "json", 200, `{"text":""}`}, {"empty", "text", 200, ""}, {"wrong", "text", 502, ""}, {"malformed", "json", 502, ""}, {"oversize", "json", 502, ""}, {"challenge", "json", 403, `{"error":{"code":"upstream_challenge"}}`}, {"deny", "json", 403, `{"error":{"code":"upstream_error"}}`}, {"redirect", "json", 502, `{"error":{"code":"upstream_error"}}`}} {
				b, ct := dictationFixture(t, []byte("private-audio"), map[string]string{"language": tc.kind, "model": "whisper-1", "response_format": tc.format, "prompt": "private-prompt", "stream": "false"})
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, dictationRequest(t, b, ct))
				if w.Code != tc.status || w.Body.String() != tc.body || w.Header().Get("Location") != "" {
					t.Errorf("%s/%s status=%d body match=%t", tc.kind, tc.format, w.Code, w.Body.String() == tc.body)
				}
			}
			if calls.Load() != 10 {
				t.Errorf("upstream calls=%d want 10", calls.Load())
			}
			for _, ct := range []string{"application/json", "text/event-stream"} {
				r := dictationRequest(t, []byte("private-audio"), ct)
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, r)
				if w.Code != 400 {
					t.Errorf("bad type status=%d", w.Code)
				}
				r = dictationRequest(t, []byte("private-audio"), ct)
				r.Header.Del("Authorization")
				w = httptest.NewRecorder()
				s.Handler().ServeHTTP(w, r)
				if w.Code != 401 {
					t.Errorf("no auth status=%d", w.Code)
				}
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 0 {
				t.Error("request/error logger captured private route")
			}
			for _, marker := range []string{"private-filename", "private-client-key", "private-oauth-token", "private-audio", "private-prompt", "private-transcript", "private-query", "private-vendor"} {
				if strings.Contains(captured.String(), marker) {
					t.Error("private marker in application log")
				}
			}
		})
	}
}

func TestTranscriptionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		file, field, wire, want int
	}{{"exact file", 10 << 20, 2, 0, 0}, {"over file", 10<<20 + 1, 2, 0, 413}, {"exact field", 1, 64 << 10, 0, 0}, {"over field", 1, 64<<10 + 1, 0, 413}, {"empty file", 0, 1, 0, 400}, {"exact wire", 1, 2, 11 << 20, 0}, {"over wire", 1, 2, 11<<20 + 1, 413}} {
		t.Run(tc.name, func(t *testing.T) {
			b, ct := dictationFixture(t, make([]byte, tc.file), map[string]string{"prompt": strings.Repeat("p", tc.field)})
			if tc.wire != 0 {
				b = append(b, make([]byte, tc.wire-len(b))...)
			}
			r := dictationRequest(t, b, ct)
			r.ContentLength = -1
			if _, got := parseTranscription(r); got != tc.want {
				t.Fatalf("status=%d want %d", got, tc.want)
			}
		})
	}
	for _, fields := range []map[string]string{{"stream": "true"}, {"model": "chat-model"}, {"timestamp_granularities[]": "word"}, {"response_format": "srt"}} {
		b, ct := dictationFixture(t, []byte("x"), fields)
		if _, got := parseTranscription(dictationRequest(t, b, ct)); got != 400 {
			t.Error("unsupported fields accepted")
		}
	}
}

type transcriptionReadCounter struct{ reads int }

func (r *transcriptionReadCounter) Read([]byte) (int, error) { r.reads++; return 0, io.EOF }
func (*transcriptionReadCounter) Close() error               { return nil }
func TestTranscriptionAdmissionCancellation(t *testing.T) {
	cfg := &config.Config{}
	cfg.Codex.AudioTranscriptionEnabled = true
	s := dictationServer(t, cfg)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	mockDictation(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		io.WriteString(w, `{"text":"ok"}`)
	})
	defer close(release)
	b, ct := dictationFixture(t, []byte("synthetic"), nil)
	done := make(chan struct{}, 2)
	var cancels []context.CancelFunc
	for range 2 {
		ctx, cancel := context.WithCancel(t.Context())
		cancels = append(cancels, cancel)
		defer cancel()
		go func() {
			s.Handler().ServeHTTP(httptest.NewRecorder(), dictationRequest(t, b, ct).WithContext(ctx))
			done <- struct{}{}
		}()
	}
	for range 2 {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("two requests did not reach loopback")
		}
	}
	counter := &transcriptionReadCounter{}
	r := dictationRequest(t, []byte("x"), "text/event-stream")
	r.Body = counter
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" || counter.reads != 0 {
		t.Fatalf("capacity: %d reads=%d", w.Code, counter.reads)
	}
	cancels[0]()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not release slot")
	}
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, dictationRequest(t, []byte("x"), "application/json"))
	if w.Code != 400 {
		t.Fatalf("released slot status=%d", w.Code)
	}
	cancels[1]()
	<-done
}

func TestTranscriptionRouteAndRuntimeConfig(t *testing.T) {
	cfg, err := config.ParseConfigBytes([]byte("config-version: 8\noauth:\n  providers:\n    codex:\n      audio-transcription-enabled: true\n"))
	if err != nil || !cfg.Codex.AudioTranscriptionEnabled {
		t.Fatal("v8 config not effective")
	}
	cfg.Codex.AudioTranscriptionEnabled = false
	s := dictationServer(t, cfg)
	for _, tc := range []struct{ method, path string }{{"POST", constant.TranscriptionPath}, {"GET", constant.TranscriptionPath}, {"OPTIONS", constant.TranscriptionPath}, {"POST", "/openai/v1/audio/transcriptions"}, {"POST", "/backend-api/transcribe"}} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != 404 {
			t.Errorf("%s %s: got %d", tc.method, tc.path, w.Code)
		}
	}
	updated := cfg.CloneForRuntime()
	updated.Codex.AudioTranscriptionEnabled = true
	s.UpdateClients(updated)
	preflight := httptest.NewRequest(http.MethodOptions, constant.TranscriptionPath, nil)
	preflight.Header.Set("Origin", "https://client.example")
	preflight.Header.Set("Access-Control-Request-Headers", "authorization,content-type")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, preflight)
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") == "" || !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight status=%d origin=%q headers=%q", w.Code, w.Header().Get("Access-Control-Allow-Origin"), w.Header().Get("Access-Control-Allow-Headers"))
	}
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, dictationRequest(t, []byte("not multipart"), "application/json"))
	if w.Code != 400 {
		t.Fatalf("reload did not enable route: %d", w.Code)
	}
	updated = updated.CloneForRuntime()
	updated.Home.Enabled = true
	s.handlers.UpdateClients(effectiveSDKConfig(updated))
	r := dictationRequest(t, []byte("private"), "application/json")
	counter := &transcriptionReadCounter{}
	r.Body = counter
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 404 || counter.reads != 0 {
		t.Fatal("Home route not blocked before read")
	}
}

func TestTranscriptionUploadCancellationAndFrontendAuth(t *testing.T) {
	cfg := &config.Config{}
	cfg.Codex.AudioTranscriptionEnabled = true
	s := dictationServer(t, cfg)
	started := make(chan struct{})
	reader, writer := io.Pipe()
	defer writer.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b, ct := dictationFixture(t, []byte("private"), nil)
	r := dictationRequest(t, b, ct).WithContext(ctx)
	r.Body = reader
	r.ContentLength = -1
	go func() { _, _ = writer.Write([]byte("--")); close(started) }()
	done := make(chan struct{})
	go func() { s.Handler().ServeHTTP(httptest.NewRecorder(), r); close(done) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled upload retained slot")
	}
	for _, mode := range []string{"bad-key", "no-provider", "over-limit"} {
		r := dictationRequest(t, b, ct)
		counter := &transcriptionReadCounter{}
		r.Body = counter
		want := 401
		switch mode {
		case "bad-key":
			r.Header.Set("Authorization", "Bearer bad-key")
		case "no-provider":
			s.accessManager.SetProviders(nil)
		case "over-limit":
			r.ContentLength = transcriptionWireLimit + 1
			want = 413
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want || counter.reads != 0 {
			t.Fatalf("%s status=%d reads=%d", mode, w.Code, counter.reads)
		}
	}
}

type bodyDependentFixture struct{ sdkaccess.Provider }

func TestTranscriptionAuthCannotSkipBodyPolicy(t *testing.T) {
	cfg := &config.Config{}
	cfg.Codex.AudioTranscriptionEnabled = true
	s := dictationServer(t, cfg)
	s.accessManager.SetProviders(append(s.accessManager.Providers(), bodyDependentFixture{}))
	r := dictationRequest(t, []byte("private"), "application/json")
	counter := &transcriptionReadCounter{}
	r.Body = counter
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 403 || counter.reads != 0 {
		t.Fatal("earlier valid client key bypassed body-dependent auth policy")
	}
}

type capturedTranscriptionUsage struct {
	record    coreusage.Record
	endpoint  string
	requestID string
	userAgent string
}

type transcriptionUsageCapture struct {
	records chan capturedTranscriptionUsage
}

func (p *transcriptionUsageCapture) HandleUsage(ctx context.Context, record coreusage.Record) {
	if record.Model != constant.TranscriptionModel {
		return
	}
	metadata := logging.GetClientRequestMetadata(ctx)
	select {
	case p.records <- capturedTranscriptionUsage{
		record:    record,
		endpoint:  logging.GetEndpoint(ctx),
		requestID: logging.GetRequestID(ctx),
		userAgent: metadata.UserAgent,
	}:
	default:
	}
}

type noopTranscriptionUsagePlugin struct{}

func (noopTranscriptionUsagePlugin) HandleUsage(context.Context, coreusage.Record) {}

func registerTranscriptionUsageCapture(t *testing.T) *transcriptionUsageCapture {
	t.Helper()
	capture := &transcriptionUsageCapture{records: make(chan capturedTranscriptionUsage, 4)}
	name := t.Name()
	coreusage.RegisterNamedPlugin(name, capture)
	t.Cleanup(func() { coreusage.RegisterNamedPlugin(name, noopTranscriptionUsagePlugin{}) })
	return capture
}

func waitTranscriptionUsage(t *testing.T, capture *transcriptionUsageCapture) capturedTranscriptionUsage {
	t.Helper()
	select {
	case record := <-capture.records:
		return record
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for transcription usage record")
	}
	return capturedTranscriptionUsage{}
}

func TestTranscriptionPublishesMetadataOnlyUsage(t *testing.T) {
	cfg := &config.Config{}
	cfg.Codex.AudioTranscriptionEnabled = true
	s := dictationServer(t, cfg)
	capture := registerTranscriptionUsageCapture(t)
	mockDictation(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 16); err != nil {
			t.Error(err)
			return
		}
		defer r.MultipartForm.RemoveAll()
		if r.FormValue("language") == "deny" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "private-vendor-error-body")
			return
		}
		_, _ = io.WriteString(w, `{"text":"ok"}`)
	})

	b, ct := dictationFixture(t, []byte("synthetic"), map[string]string{"model": "whisper-1"})
	req := dictationRequest(t, b, ct)
	req.Header.Set("User-Agent", "transcription-test/1.0")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("success status=%d body=%s", w.Code, w.Body.String())
	}
	success := waitTranscriptionUsage(t, capture)
	if success.endpoint != "POST "+constant.TranscriptionPath || success.requestID == "" || success.userAgent != "transcription-test/1.0" {
		t.Fatalf("usage metadata endpoint=%q request=%q agent=%q", success.endpoint, success.requestID, success.userAgent)
	}
	if success.record.Provider != "codex" || success.record.ExecutorType != "transcription" || success.record.Model != constant.TranscriptionModel || success.record.Alias != "whisper-1" {
		t.Fatalf("usage identity provider=%q executor=%q model=%q alias=%q", success.record.Provider, success.record.ExecutorType, success.record.Model, success.record.Alias)
	}
	if success.record.APIKey != "private-client-key" || success.record.AccessProvider == "" || !success.record.IsNativeKey || success.record.AuthID != "fixture-dictation" {
		t.Fatalf("usage attribution key=%q provider=%q native=%v auth=%q", success.record.APIKey, success.record.AccessProvider, success.record.IsNativeKey, success.record.AuthID)
	}
	if success.record.Failed || success.record.Detail.InputTokens != 0 || success.record.Detail.OutputTokens != 0 || success.record.Detail.TotalTokens != 0 {
		t.Fatalf("success usage failed=%v detail=%+v", success.record.Failed, success.record.Detail)
	}

	b, ct = dictationFixture(t, []byte("synthetic"), map[string]string{"model": "gpt-transcribe", "language": "deny"})
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, dictationRequest(t, b, ct))
	if w.Code != http.StatusForbidden {
		t.Fatalf("failure status=%d body=%s", w.Code, w.Body.String())
	}
	failure := waitTranscriptionUsage(t, capture)
	if !failure.record.Failed || failure.record.Fail.StatusCode != http.StatusForbidden || failure.record.Alias != "gpt-transcribe" {
		t.Fatalf("failure usage failed=%v status=%d alias=%q", failure.record.Failed, failure.record.Fail.StatusCode, failure.record.Alias)
	}
	if strings.Contains(failure.record.Fail.Body, "private-vendor-error-body") {
		t.Fatalf("usage failure body leaked upstream body: %q", failure.record.Fail.Body)
	}
}

func TestTranscriptionModelAliases(t *testing.T) {
	cases := []struct {
		model string
		want  string
		ok    bool
	}{
		{model: "gpt-transcribe", want: constant.TranscriptionModel, ok: true},
		{model: "whisper-1", want: constant.TranscriptionModel, ok: true},
		{model: "gpt-4o-transcribe", want: constant.TranscriptionModel, ok: true},
		{model: "gpt-4o-mini-transcribe", want: constant.TranscriptionModel, ok: true},
		{model: constant.TranscriptionModel, want: constant.TranscriptionModel, ok: true},
		{model: "personal/" + constant.TranscriptionModel, want: "personal/" + constant.TranscriptionModel, ok: true},
		{model: "openai/gpt-transcribe"},
		{model: "gpt-transcribe(high)"},
		{model: constant.TranscriptionModel + "(high)"},
		{model: "chat-model"},
		{model: ""},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			b, ct := dictationFixture(t, []byte("synthetic"), map[string]string{"model": tc.model})
			u, status := parseTranscription(dictationRequest(t, b, ct))
			if !tc.ok {
				if status != 400 {
					t.Fatalf("unsupported selector status=%d", status)
				}
				return
			}
			if status != 0 || u.model != tc.want || u.publicModel != tc.model {
				t.Fatalf("selector status=%d route=%q requested=%q", status, u.model, u.publicModel)
			}
			r := httptest.NewRequest(http.MethodPost, constant.TranscriptionPath, bytes.NewReader(u.body))
			r.Header.Set("Content-Type", u.contentType)
			if err := r.ParseMultipartForm(1 << 16); err != nil {
				t.Fatal(err)
			}
			defer r.MultipartForm.RemoveAll()
			if got := r.FormValue("model"); got != constant.TranscriptionModel {
				t.Fatalf("wire model=%q", got)
			}
		})
	}
}

func TestTranscriptionAliasesUseCodexRoute(t *testing.T) {
	cfg := &config.Config{}
	cfg.Codex.AudioTranscriptionEnabled = true
	s := dictationServer(t, cfg)
	var calls atomic.Int32
	mockDictation(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if err := r.ParseMultipartForm(1 << 16); err != nil {
			t.Error(err)
			return
		}
		defer r.MultipartForm.RemoveAll()
		if r.FormValue("model") != constant.TranscriptionModel || r.Header.Get("Authorization") != "Bearer private-oauth-token" {
			t.Error("alias did not use the canonical Codex request")
		}
		_, _ = io.WriteString(w, `{"text":"ok"}`)
	})
	for _, model := range []string{"gpt-transcribe", "whisper-1", "gpt-4o-transcribe", "gpt-4o-mini-transcribe", constant.TranscriptionModel} {
		t.Run(model, func(t *testing.T) {
			before := calls.Load()
			b, ct := dictationFixture(t, []byte("synthetic"), map[string]string{"model": model})
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, dictationRequest(t, b, ct))
			if w.Code != 200 || w.Body.String() != `{"text":"ok"}` || calls.Load() != before+1 {
				t.Fatalf("status=%d upstream attempts=%d", w.Code, calls.Load()-before)
			}
		})
	}
}

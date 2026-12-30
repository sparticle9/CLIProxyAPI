package executor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/watcher/synthesizer"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestCodexCompactViaResponsesCredential(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		want       bool
	}{
		{"absent", `{"type":"codex","access_token":"test","http_to_websockets":true}`, false},
		{"enabled", `{"type":"codex","access_token":"test","compact_via_responses":true}`, true},
		{"disabled", `{"type":"codex","access_token":"test","compact_via_responses":false}`, false},
		{"siwc", `{"type":"codex","access_token":"test","use_siwc":true,"siwc":{"access_token":"test"},"compact_via_responses":true}`, false},
		{"api key", `{"type":"codex","api_key":"test","compact_via_responses":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := synthesizer.SynthesizeAuthFile(&synthesizer.SynthesisContext{Config: &config.Config{}}, "test.json", []byte(tc.file))
			if err != nil || len(rows) != 1 {
				t.Fatalf("load credential: %d, %v", len(rows), err)
			}
			if got := rows[0].CodexCompactViaResponses(); got != tc.want {
				t.Fatalf("enabled=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestCodexCompactViaResponsesTransport(t *testing.T) {
	const window = `[{"type":"message","role":"user","content":"retained"},{"type":"compaction","id":"cmp_1","encrypted_content":"opaque"}]`
	const frame = `{"type":"response.completed","response":{"id":"resp_1","object":"response","status":"completed","model":"gpt-6.3-astra","created_at":123,"instructions":"private","output":` + window + `,"usage":{"input_tokens":123,"output_tokens":10,"total_tokens":133}}}`
	for _, tc := range []struct {
		name             string
		ws, persistent   bool
		dial             int
		wantWS, wantHTTP int32
	}{
		{"http", false, false, 0, 0, 1},
		{"websocket", true, false, 0, 1, 0},
		{"handshake fallback", true, false, 426, 1, 1},
		{"persistent http", false, true, 0, 0, 1},
		{"persistent websocket", true, true, 0, 1, 0},
		{"persistent handshake fallback", true, true, 426, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(payload []byte) {
				t.Helper()
				d := ojson.NewDoc(payload)
				items := d.Get("input").Array()
				if tc.persistent {
					if len(items) != 5 || !strings.HasPrefix(items[0].Get("content.0.text").String(), "<persistent_mode>") ||
						!strings.Contains(items[1].Get("content.0.text").String(), "The task deadline is ") ||
						items[2].Get("content.0.text").String() != "keep this" ||
						!strings.HasPrefix(items[3].Get("content.0.text").String(), "<current_time_reminder>") {
						t.Error("expected persistent mode, budget, user, reminder, then trigger")
					}
				} else if len(items) != 2 || items[0].Get("content.0.text").String() != "keep this" {
					t.Error("unexpected compaction history")
				}
				if len(items) == 0 || items[len(items)-1].Get("type").String() != "compaction_trigger" {
					t.Error("compaction trigger must be the final input item")
				}
				if d.Get("instructions").String() != "override" || d.Get("store").Bool() {
					t.Error("payload rules or store setting lost")
				}
			}
			srv, ws, httpHits := newMockCodexHTTPToWSServer(t, func(payload []byte, _ http.Header) []string {
				check(payload)
				return []string{frame}
			}, tc.dial, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/responses" {
					t.Errorf("unexpected path %q", r.URL.Path)
				}
				b, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read: %v", err)
				}
				check(b)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "event: response.completed\ndata: "+frame+"\n\n")
			})
			settings, triggerPath := "", "input.1.type"
			if tc.persistent {
				settings, triggerPath = persistentSDKSettings+",", "input.4.type"
			}
			// The override must see the trigger in its final position after injection.
			cfg := &config.Config{Payload: config.PayloadConfig{Override: []config.PayloadRule{{
				Models: []config.PayloadModelRule{{
					Name: "gpt-6.3-astra", Protocol: "codex",
					Match: []map[string]any{{triggerPath: "compaction_trigger"}},
				}},
				Params: map[string]any{"instructions": "override"},
			}}}}
			a := &cliproxyauth.Auth{
				ID: "test", Provider: "codex", Attributes: map[string]string{"base_url": srv.URL},
				Metadata: map[string]any{"access_token": "test", "compact_via_responses": true, "http_to_websockets": tc.ws},
			}
			body := `{` + settings + `"model":"gpt-6.3-astra","instructions":"original","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"keep this"}]}]}`
			req := cliproxyexecutor.Request{Model: "gpt-6.3-astra", Payload: []byte(body)}
			opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, OriginalRequest: req.Payload, Alt: "responses/compact"}
			resp, err := NewCodexAutoExecutor(cfg).Execute(context.Background(), a, req, opts)
			if err != nil {
				t.Fatal(err)
			}
			if ws.Load() != tc.wantWS || httpHits.Load() != tc.wantHTTP {
				t.Fatalf("hits: ws=%d http=%d", ws.Load(), httpHits.Load())
			}
			if string(req.Payload) != body {
				t.Fatal("input mutated")
			}
			d := ojson.NewDoc(resp.Payload)
			if d.Get("object").String() != "response.compaction" || d.Get("id").String() != "resp_1" ||
				d.Get("output").Raw != window || d.Get("created_at").Int() != 123 ||
				d.Get("usage.input_tokens").Int() != 123 || d.Get("instructions").Exists() {
				t.Fatalf("bad compact result: %s", resp.Payload)
			}
		})
	}
}

func TestCodexCompactViaResponsesValidation(t *testing.T) {
	for _, body := range []string{`{"input":"hello"}`, `{"input":[{"role":"user","content":"hello"},{"type":"compaction_trigger"}]}`} {
		p, err := helps.CodexCompactRequest([]byte(body))
		if err != nil || ojson.GetBytesNoCopy(p, "input.#").Int() != 2 || ojson.GetBytesNoCopy(p, "input.1.type").String() != "compaction_trigger" {
			t.Fatalf("trigger: %s %v", p, err)
		}
	}
	srv, ws, httpHits := newMockCodexHTTPToWSServer(t, nil, 400, nil)
	a := &cliproxyauth.Auth{
		Provider: "codex", Attributes: map[string]string{"base_url": srv.URL},
		Metadata: map[string]any{"access_token": "test", "compact_via_responses": true},
	}
	exec := NewCodexAutoExecutor(&config.Config{})
	for _, body := range []string{
		`{}`, `{"input":[]}`, `{"input":"hi","stream":true}`, `{"input":"hi","previous_response_id":"resp_1"}`,
		`{"input":[{"type":"compaction_trigger"},{"role":"user","content":"history"}]}`,
		`{"input":[{"role":"user","content":"history"},{"type":"configuration_update"}]}`,
	} {
		_, err := exec.Execute(context.Background(), a, cliproxyexecutor.Request{Model: "gpt-6.3-astra", Payload: []byte(body)}, cliproxyexecutor.Options{Alt: "responses/compact", SourceFormat: sdktranslator.FormatOpenAIResponse})
		var status statusErr
		if !errors.As(err, &status) || status.StatusCode() != 400 || !status.IsRequestScoped() {
			t.Fatalf("bad input %s: %v", body, err)
		}
	}
	if ws.Load()+httpHits.Load() != 0 {
		t.Fatal("invalid input reached upstream")
	}
	for _, body := range []string{
		`{"id":"r","status":"completed","output":[{"type":"message","content":"answer"}]}`,
		`{"id":"r","status":"incomplete","output":[{"type":"compaction","encrypted_content":"opaque"}]}`,
		`{"id":"r","status":"completed","output":[{"type":"compaction","encrypted_content":""}]}`,
	} {
		if _, err := helps.CodexCompactResponse([]byte(body)); err == nil {
			t.Fatal("invalid window accepted")
		}
	}
}

func TestCodexCompactViaResponsesRejectsOrdinaryTurnWithoutReplay(t *testing.T) {
	srv, ws, httpHits := newMockCodexHTTPToWSServer(t, func(_ []byte, _ http.Header) []string {
		return standardCodexWSFrames("ordinary answer")
	}, 0, nil)
	a := &cliproxyauth.Auth{
		ID: "test", Provider: "codex", Attributes: map[string]string{"base_url": srv.URL},
		Metadata: map[string]any{"access_token": "test", "compact_via_responses": true, "http_to_websockets": true},
	}
	req := cliproxyexecutor.Request{Model: "gpt-6.3-astra", Payload: []byte(`{"model":"gpt-6.3-astra","input":"remember this"}`)}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Alt: "responses/compact"}
	resp, err := NewCodexAutoExecutor(&config.Config{}).Execute(context.Background(), a, req, opts)
	var status statusErr
	if !errors.As(err, &status) || status.StatusCode() != 502 || !status.IsRequestScoped() || len(resp.Payload) != 0 {
		t.Fatalf("unexpected compaction outcome: %v", err)
	}
	if ws.Load() != 1 || httpHits.Load() != 0 {
		t.Fatalf("unexpected replay: ws=%d http=%d", ws.Load(), httpHits.Load())
	}
}

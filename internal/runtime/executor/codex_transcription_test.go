package executor

import (
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"testing"
)

func TestTranscriptionRejectsGenericExecutors(t *testing.T) {
	for _, e := range []auth.ProviderExecutor{NewCodexExecutor(&config.Config{}), NewCodexWebsocketsExecutor(&config.Config{})} {
		for _, opts := range []executor.Options{{Alt: "audio/transcriptions"}, {Metadata: map[string]any{executor.RequestPathMetadataKey: "/v1/audio/transcriptions"}}, {SourceFormat: "openai-transcription"}, {}} {
			req := executor.Request{Model: "other"}
			if opts.Alt == "" && opts.Metadata == nil && opts.SourceFormat == "" {
				req.Model = "ns/codex-audio-transcription(high)"
			}
			if _, err := e.Execute(t.Context(), nil, req, opts); err == nil || err.Error() != "dictation requires POST /v1/audio/transcriptions" {
				t.Error("generic executor not refused")
			}
			if _, err := e.ExecuteStream(t.Context(), nil, req, opts); err == nil || err.Error() != "dictation requires POST /v1/audio/transcriptions" {
				t.Error("stream executor not refused")
			}
			if _, err := e.CountTokens(t.Context(), nil, req, opts); err == nil || err.Error() != "dictation requires POST /v1/audio/transcriptions" {
				t.Error("count executor not refused")
			}
		}
	}
}

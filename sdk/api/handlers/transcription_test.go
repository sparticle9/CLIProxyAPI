package handlers

import (
	"github.com/router-for-me/CLIProxyAPI/v8/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"testing"
)

func TestTranscriptionGenericDispatchDenied(t *testing.T) {
	h := NewBaseAPIHandlers(&config.SDKConfig{}, nil)
	host := &handlerModelRouterTestHost{hasRouters: true}
	h.SetPluginHost(host)
	for _, tc := range []struct{ model, protocol, alt string }{{constant.TranscriptionModel, "openai", ""}, {"namespace/CODEX-AUDIO-TRANSCRIPTION(high)", "openai", ""}, {"chat-model", constant.TranscriptionProtocol, ""}, {"chat-model", "openai", "audio/transcriptions"}} {
		body := []byte(`{"private":"fixture"}`)
		if _, _, err := h.ExecuteWithAuthManager(t.Context(), tc.protocol, tc.model, body, tc.alt); err == nil || err.StatusCode != 400 {
			t.Error("nonstream accepted")
		}
		if _, _, err := h.ExecuteCountWithAuthManager(t.Context(), tc.protocol, tc.model, body, tc.alt); err == nil || err.StatusCode != 400 {
			t.Error("count accepted")
		}
		_, _, errs := h.ExecuteStreamWithAuthManager(t.Context(), tc.protocol, tc.model, body, tc.alt)
		if err := <-errs; err == nil || err.StatusCode != 400 {
			t.Error("stream accepted")
		}
		if host.lastReq != nil {
			t.Error("rejected payload sent to plugin")
		}
	}
	for _, req := range []ModelExecutionRequest{{Model: "chat", Path: constant.TranscriptionPath}, {Model: "chat", ExitProtocol: constant.TranscriptionProtocol}} {
		if _, err := h.ExecuteModel(t.Context(), req); err == nil || err.StatusCode != 400 || host.lastReq != nil {
			t.Error("forged plugin callback reached routing")
		}
	}
	if _, over := h.PrepareStreamModelRoute(t.Context(), "openai-response", constant.TranscriptionModel, []byte("private")); over || host.lastReq != nil {
		t.Error("websocket preparation exposed request")
	}
}

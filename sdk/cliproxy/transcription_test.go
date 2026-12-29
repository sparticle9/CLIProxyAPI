package cliproxy

import (
	"github.com/router-for-me/CLIProxyAPI/v8/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"testing"
)

func TestTranscriptionRegistrationAndFences(t *testing.T) {
	a := &auth.Auth{ID: t.Name(), Provider: "codex", Status: auth.StatusActive, Attributes: map[string]string{"excluded_models": "other"}, Metadata: map[string]any{"access_token": "fixture-original"}}
	s := &Service{cfg: &config.Config{}, coreManager: auth.NewManager(nil, nil, nil)}
	ctx := auth.WithSkipPersist(t.Context())
	a, err := s.coreManager.Register(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	reg := GlobalModelRegistry()
	t.Cleanup(func() { reg.UnregisterClient(a.ID) })
	for _, enabled := range []bool{false, true, false, true} {
		cfg := &config.Config{}
		cfg.Codex.AudioTranscriptionEnabled = enabled
		old := newModelRegistrationFence(a, s.cfg)
		commit := s.commitConfigUpdate(cfg)
		if old.audio.enabled != enabled && old.withAuth(a).publishUnregister(s, a.ID) {
			t.Fatal("obsolete config passed fence")
		}
		if !s.applyConfigRuntime(ctx, commit, false) {
			t.Fatal("config runtime apply failed")
		}
		if reg.ClientSupportsModel(a.ID, constant.TranscriptionModel) != enabled {
			t.Fatalf("bad registration after enabled=%t", enabled)
		}
	}
	old := newModelRegistrationFence(a, s.cfg)
	a = a.Clone()
	a.Metadata["use_siwc"] = true
	a, err = s.coreManager.Update(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if old.publishModels(s, a.ID, "codex", []*ModelInfo{{ID: constant.TranscriptionModel}}) {
		t.Fatal("old credential eligibility passed fence")
	}
	if old.publishModelsWithCandidates(s, a.ID, "codex", []*ModelInfo{{ID: constant.TranscriptionModel}}, []*ModelInfo{{ID: constant.TranscriptionModel}}) {
		t.Fatal("old credential eligibility passed publishModelsWithCandidates fence")
	}
	s.completeModelRegistrationForAuth(ctx, a)
	if reg.ClientSupportsModel(a.ID, constant.TranscriptionModel) {
		t.Fatal("SIWC retained model")
	}

	// Verify stale config fence also blocks publishModelsWithCandidates.
	b := &auth.Auth{ID: t.Name() + "-candidates", Provider: "codex", Status: auth.StatusActive, Attributes: map[string]string{"excluded_models": "other"}, Metadata: map[string]any{"access_token": "fixture-original"}}
	b, err = s.coreManager.Register(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.UnregisterClient(b.ID) })
	staleCfgFence := newModelRegistrationFence(b, s.cfg)
	disabledCfg := &config.Config{}
	disabledCfg.Codex.AudioTranscriptionEnabled = false
	s.commitConfigUpdate(disabledCfg)
	if staleCfgFence.publishModelsWithCandidates(s, b.ID, "codex", []*ModelInfo{{ID: constant.TranscriptionModel}}, nil) {
		t.Fatal("stale config passed publishModelsWithCandidates fence")
	}
}
func TestTranscriptionCredentialEligibility(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*auth.Auth)
		want bool
	}{
		{"original", func(*auth.Auth) {}, true}, {"canonical base", func(a *auth.Auth) { a.Attributes["base_url"] = "https://chatgpt.com/backend-api/codex/" }, true}, {"siwc", func(a *auth.Auth) {
			a.Metadata["use_siwc"] = true
			a.Metadata["siwc"] = map[string]any{"access_token": "nested"}
		}, false}, {"siwc flag", func(a *auth.Auth) { a.Attributes["use_siwc"] = "1" }, false}, {"siwc only", func(a *auth.Auth) {
			delete(a.Metadata, "access_token")
			a.Metadata["siwc"] = map[string]any{"access_token": "nested"}
		}, false}, {"api key", func(a *auth.Auth) { a.Attributes[auth.AttributeAPIKey] = "fixture" }, false}, {"provider", func(a *auth.Auth) { a.Provider = "claude" }, false}, {"plugin virtual", func(a *auth.Auth) { auth.MarkPluginVirtualAuth(a, "fixture", 1) }, false}, {"disabled", func(a *auth.Auth) { a.Disabled = true }, false}, {"wrong origin", func(a *auth.Auth) { a.Attributes["base_url"] = "https://api.openai.com/v1" }, false}, {"metadata origin", func(a *auth.Auth) { a.Metadata["base_url"] = "https://example.invalid/" }, false}, {"userinfo", func(a *auth.Auth) { a.Attributes["base_url"] = "https://chatgpt.com@invalid.invalid/backend-api" }, false}, {"excluded", func(a *auth.Auth) { a.Attributes["excluded_models"] = constant.TranscriptionModel }, false}} {
		t.Run(tc.name, func(t *testing.T) {
			a := &auth.Auth{ID: t.Name(), Provider: "codex", Status: auth.StatusActive, Attributes: map[string]string{}, Metadata: map[string]any{"access_token": "original"}}
			tc.edit(a)
			cfg := &config.Config{}
			cfg.Codex.AudioTranscriptionEnabled = true
			s := &Service{cfg: cfg}
			reg := GlobalModelRegistry()
			t.Cleanup(func() { reg.UnregisterClient(a.ID) })
			s.registerModelsForAuth(t.Context(), a)
			if tc.name != "excluded" && (a.TranscriptionToken() == "original") != tc.want {
				t.Fatal("token eligibility mismatch")
			}
			if reg.ClientSupportsModel(a.ID, constant.TranscriptionModel) != tc.want {
				t.Fatal("registration eligibility mismatch")
			}
		})
	}
}

func TestTranscriptionModelExclusionPatterns(t *testing.T) {
	cfg := &config.Config{}
	cfg.Codex.AudioTranscriptionEnabled = true
	a := &auth.Auth{Provider: "codex", Metadata: map[string]any{"access_token": "fixture-original"}}
	for _, tc := range []struct {
		name     string
		excluded []string
		want     int
	}{
		{"allowed", []string{"other*"}, 1},
		{"exact", []string{constant.TranscriptionModel}, 0},
		{"normalized wildcard", []string{"  CODEX-AUDIO-*  "}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := len(appendCodexTranscriptionModel(cfg, "codex", a, nil, tc.excluded)); got != tc.want {
				t.Fatalf("registered %d transcription models, want %d", got, tc.want)
			}
		})
	}
}

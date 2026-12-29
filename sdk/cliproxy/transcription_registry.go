package cliproxy

import (
	"context"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/modelconfig"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type transcriptionFence struct {
	enabled  bool
	eligible bool
}

func newTranscriptionFence(a *coreauth.Auth, cfg *config.Config) transcriptionFence {
	return transcriptionFence{
		enabled:  cfg != nil && cfg.Codex.AudioTranscriptionEnabled && !cfg.Home.Enabled,
		eligible: a != nil && a.TranscriptionToken() != "",
	}
}

func (f modelRegistrationFence) isCodexOAuthForTranscription() bool {
	return f.exclusionProvider == "codex" && !f.disabled && f.authKind == coreauth.AuthKindOAuth
}

func (f modelRegistrationFence) transcriptionConfigCurrentLocked(s *Service) bool {
	if !f.isCodexOAuthForTranscription() {
		return true
	}
	return f.audio.enabled == (s.cfg != nil && s.cfg.Codex.AudioTranscriptionEnabled && !s.cfg.Home.Enabled)
}

func (f modelRegistrationFence) publishTranscriptionIfCurrent(s *Service, authID string, publishWithConfig func() bool) (bool, bool) {
	if !f.audio.enabled || f.exclusionProvider != "codex" {
		return false, false
	}
	ok := s.coreManager.PublishIfRegistrationCurrentContext(
		context.Background(),
		authID,
		f.registrationEpoch,
		f.prefix,
		f.provider,
		f.disabled,
		f.authKind,
		f.attributes,
		func(current *coreauth.Auth) bool {
			return (current.TranscriptionToken() != "") == f.audio.eligible && publishWithConfig()
		},
	)
	return true, ok
}

func (s *Service) syncTranscriptionModelRegistration(ctx, registrationCtx context.Context, cfg *config.Config, auths []*coreauth.Auth) {
	enabled := cfg.Codex.AudioTranscriptionEnabled && !cfg.Home.Enabled
	if s.pluginHost == nil && (enabled || s.transcriptionWasEnabled) {
		for _, a := range auths {
			if a != nil && a.Provider == "codex" {
				s.completeModelRegistrationForAuth(registrationCtx, a)
			}
		}
	}
	if ctx.Err() == nil {
		s.transcriptionWasEnabled = enabled
	}
}

func appendCodexTranscriptionModel(cfg *config.Config, provider string, a *coreauth.Auth, models []*ModelInfo, excluded []string) []*ModelInfo {
	if provider == "codex" && cfg != nil && cfg.Codex.AudioTranscriptionEnabled && !cfg.Home.Enabled && a.TranscriptionToken() != "" {
		for _, pattern := range config.NormalizeExcludedModels(excluded) {
			if modelconfig.MatchExcludedModelPattern(pattern, constant.TranscriptionModel) {
				return models
			}
		}
		models = append(models, &ModelInfo{
			ID:                        constant.TranscriptionModel,
			Object:                    "model",
			OwnedBy:                   "openai",
			Type:                      constant.TranscriptionProtocol,
			DisplayName:               "Codex OAuth Dictation",
			SupportedInputModalities:  []string{"audio"},
			SupportedOutputModalities: []string{"text"},
		})
	}
	return models
}

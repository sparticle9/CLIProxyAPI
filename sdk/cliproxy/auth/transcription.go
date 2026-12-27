package auth

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// TranscriptionToken accepts only original Codex OAuth credentials for the fixed ChatGPT origin.
func (a *Auth) TranscriptionToken() string {
	if a == nil || a.Disabled || a.Status == StatusDisabled || a.Provider != "codex" || a.AuthKind() != AuthKindOAuth || IsCodexUseSIWC(a) || IsPluginVirtualAuth(a) {
		return ""
	}
	if a.Attributes[AttributeAPIKey] != "" || authMetadataString(a, AttributeAPIKey) != "" ||
		a.Attributes["compat_name"] != "" || a.Attributes["provider_key"] != "" {
		return ""
	}
	for _, base := range []string{a.Attributes["base_url"], authMetadataString(a, "base_url")} {
		switch strings.TrimRight(strings.TrimSpace(base), "/") {
		case "", "https://chatgpt.com/backend-api", "https://chatgpt.com/backend-api/codex":
		default:
			return ""
		}
	}
	token, _ := a.Metadata["access_token"].(string)
	token = strings.TrimSpace(token)
	if token == a.RejectedAccessToken {
		return ""
	}
	return token
}

// SelectTranscriptionAuth selects a local Codex OAuth credential eligible for completed-file transcription.
// It never routes through Home or plugin schedulers, and no media or client credentials enter selection.
func (m *Manager) SelectTranscriptionAuth(ctx context.Context, model string) (*Auth, error) {
	if m == nil || m.HomeEnabled() {
		return nil, &Error{Code: "auth_unavailable", Message: "local Codex OAuth required"}
	}
	if m.hasPluginScheduler() {
		return nil, &Error{Code: "auth_unavailable", Message: "plugin scheduling unavailable for transcription"}
	}

	opts := cliproxyexecutor.Options{}
	opts.EnsureMetadata()
	opts.Metadata[cliproxyexecutor.SessionAffinityProviderMetadataKey] = "codex"

	registryRef := registry.GetGlobalRegistry()
	modelKey := strings.TrimSpace(model)
	if modelKey != "" {
		if parsed := thinking.ParseSuffix(modelKey); parsed.ModelName != "" {
			modelKey = strings.TrimSpace(parsed.ModelName)
		}
	}

	m.mu.RLock()
	selector := m.selector
	if selector == nil {
		m.mu.RUnlock()
		return nil, &Error{Code: "auth_not_found", Message: "no auth available"}
	}
	opts.Metadata[cliproxyexecutor.SessionAffinityModelMetadataKey] = selectionArgForSelector(selector, model)
	if _, okExecutor := m.executorLocked("codex"); !okExecutor {
		m.mu.RUnlock()
		return nil, &Error{Code: "executor_not_found", Message: "executor not registered"}
	}
	candidates := make([]*Auth, 0, len(m.auths))
	for _, candidate := range m.auths {
		if isAuthDisabled(candidate) || canonicalSchedulingProvider(executorKeyFromAuth(candidate)) != "codex" {
			continue
		}
		if candidate.TranscriptionToken() == "" || !registryRef.ClientHasModelType(candidate.ID, model, constant.TranscriptionProtocol) {
			continue
		}
		if modelKey != "" && !m.authSupportsRouteModel(registryRef, candidate, model) {
			continue
		}
		candidates = append(candidates, candidate)
	}
	if len(candidates) == 0 {
		m.mu.RUnlock()
		return nil, &Error{Code: "auth_not_found", Message: "no auth available"}
	}
	_, selectorAuths, errAvailable := m.availableAuthsForSelector(ctx, selector, candidates, "codex", model, time.Now(), false)
	m.mu.RUnlock()
	if errAvailable != nil {
		return nil, unwrapExecutionBoundaryError(errAvailable)
	}

	selectorCtx := selectorContextForAvailableAuths(ctx, selector, model)
	selected, errPick := selector.Pick(selectorCtx, "codex", selectionArgForSelector(selector, model), opts, selectorAuths)
	if errPick != nil {
		if isBuiltInSelector(selector) {
			errPick = restoreModelCooldownErrorModel(errPick, model)
		}
		return nil, unwrapExecutionBoundaryError(errPick)
	}
	if selected == nil {
		return nil, &Error{Code: "auth_not_found", Message: "selector returned no auth"}
	}
	authCopy := selected.Clone()
	if !selected.indexAssigned {
		m.mu.Lock()
		if current := m.auths[authCopy.ID]; current != nil && !current.indexAssigned {
			current.EnsureIndex()
			authCopy = current.Clone()
		}
		m.mu.Unlock()
	}
	if m.HomeEnabled() {
		return nil, &Error{Code: "home_unavailable", Message: "legacy auth selection is unavailable while Home is enabled", HTTPStatus: http.StatusServiceUnavailable}
	}
	if m.hasPluginScheduler() {
		return nil, &Error{Code: "auth_unavailable", Message: "plugin scheduling unavailable for transcription"}
	}
	if authCopy == nil || authCopy.TranscriptionToken() == "" || !registryRef.ClientHasModelType(authCopy.ID, model, constant.TranscriptionProtocol) {
		return nil, &Error{Code: "auth_unavailable", Message: "no eligible Codex credential"}
	}
	return authCopy, nil
}

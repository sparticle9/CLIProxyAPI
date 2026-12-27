package auth

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/constant"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type transcriptionNoopExecutor struct{}

func (transcriptionNoopExecutor) Identifier() string { return "codex" }
func (transcriptionNoopExecutor) Execute(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}
func (transcriptionNoopExecutor) ExecuteStream(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return nil, nil
}
func (transcriptionNoopExecutor) Refresh(context.Context, *Auth) (*Auth, error) { return nil, nil }
func (transcriptionNoopExecutor) CountTokens(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}
func (transcriptionNoopExecutor) HttpRequest(context.Context, *Auth, *http.Request) (*http.Response, error) {
	return nil, nil
}

type transcriptionSpyPluginScheduler struct {
	calls atomic.Int32
}

func (s *transcriptionSpyPluginScheduler) PickAuth(context.Context, pluginapi.SchedulerPickRequest) (pluginapi.SchedulerPickResponse, bool, error) {
	s.calls.Add(1)
	return pluginapi.SchedulerPickResponse{}, false, nil
}

type transcriptionHookSelector struct {
	base   Selector
	onPick func()
}

func (s *transcriptionHookSelector) Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	if s.onPick != nil {
		s.onPick()
	}
	return s.base.Pick(ctx, provider, model, opts, auths)
}

func registerTranscriptionTestAuth(t *testing.T, m *Manager, a *Auth, modelID, modelType string) *Auth {
	t.Helper()
	ctx := WithSkipPersist(t.Context())
	regAuth, err := m.Register(ctx, a)
	if err != nil {
		t.Fatalf("Register(%s): %v", a.ID, err)
	}
	if modelID != "" {
		reg := registry.GetGlobalRegistry()
		reg.RegisterClient(regAuth.ID, "codex", []*registry.ModelInfo{{
			ID:      modelID,
			Object:  "model",
			OwnedBy: "openai",
			Type:    modelType,
		}})
		t.Cleanup(func() { reg.UnregisterClient(regAuth.ID) })
	}
	return regAuth
}

func TestTranscriptionSelectionCooldownWeightedNamespaceAndRejectedToken(t *testing.T) {
	t.Run("cooldown_and_restore_error", func(t *testing.T) {
		m := NewManager(nil, &RoundRobinSelector{}, nil)
		m.RegisterExecutor(transcriptionNoopExecutor{})

		cooled := &Auth{
			ID:       t.Name() + "-cooled",
			Provider: "codex",
			Status:   StatusActive,
			Metadata: map[string]any{"access_token": "tok-cooled"},
			ModelStates: map[string]*ModelState{
				constant.TranscriptionModel: {
					Status:         StatusActive,
					Unavailable:    true,
					NextRetryAfter: time.Now().Add(time.Minute),
					Quota: QuotaState{
						Exceeded:      true,
						Reason:        "quota",
						NextRecoverAt: time.Now().Add(time.Minute),
					},
				},
			},
		}
		healthy := &Auth{
			ID:       t.Name() + "-healthy",
			Provider: "codex",
			Status:   StatusActive,
			Metadata: map[string]any{"access_token": "tok-healthy"},
		}
		registerTranscriptionTestAuth(t, m, cooled, constant.TranscriptionModel, constant.TranscriptionProtocol)
		registerTranscriptionTestAuth(t, m, healthy, constant.TranscriptionModel, constant.TranscriptionProtocol)

		picked, err := m.SelectTranscriptionAuth(t.Context(), constant.TranscriptionModel)
		if err != nil || picked == nil || picked.ID != healthy.ID {
			t.Fatalf("expected healthy credential %q, got %v (err=%v)", healthy.ID, picked, err)
		}

		// Cool down healthy as well -> expect restored model cooldown error.
		healthyClone := healthy.Clone()
		healthyClone.ModelStates = map[string]*ModelState{
			constant.TranscriptionModel: {
				Status:         StatusActive,
				Unavailable:    true,
				NextRetryAfter: time.Now().Add(time.Minute),
				Quota: QuotaState{
					Exceeded:      true,
					Reason:        "quota",
					NextRecoverAt: time.Now().Add(time.Minute),
				},
			},
		}
		if _, err := m.Update(WithSkipPersist(t.Context()), healthyClone); err != nil {
			t.Fatalf("Update(): %v", err)
		}
		if _, err := m.SelectTranscriptionAuth(t.Context(), constant.TranscriptionModel); err == nil {
			t.Fatal("expected cooldown error when all credentials are unavailable")
		} else {
			var cooldownErr *modelCooldownError
			if !errors.As(err, &cooldownErr) || cooldownErr.model != constant.TranscriptionModel {
				t.Fatalf("expected modelCooldownError for %q, got %T (%v)", constant.TranscriptionModel, err, err)
			}
		}
	})

	t.Run("weighted_and_ineligible_filtering", func(t *testing.T) {
		m := NewManager(nil, &WeightedRoundRobinSelector{}, nil)
		m.RegisterExecutor(transcriptionNoopExecutor{})

		a1 := &Auth{
			ID:         t.Name() + "-w3",
			Provider:   "codex",
			Status:     StatusActive,
			Attributes: map[string]string{"weight": "3"},
			Metadata:   map[string]any{"access_token": "tok-1"},
		}
		a2 := &Auth{
			ID:         t.Name() + "-w1",
			Provider:   "codex",
			Status:     StatusActive,
			Attributes: map[string]string{"weight": "1"},
			Metadata:   map[string]any{"access_token": "tok-2"},
		}
		rejected := &Auth{
			ID:                  t.Name() + "-rejected",
			Provider:            "codex",
			Status:              StatusActive,
			Metadata:            map[string]any{"access_token": "tok-revoked"},
			RejectedAccessToken: "tok-revoked",
		}
		wrongType := &Auth{
			ID:       t.Name() + "-wrong-type",
			Provider: "codex",
			Status:   StatusActive,
			Metadata: map[string]any{"access_token": "tok-wrong-type"},
		}
		registerTranscriptionTestAuth(t, m, a1, constant.TranscriptionModel, constant.TranscriptionProtocol)
		registerTranscriptionTestAuth(t, m, a2, constant.TranscriptionModel, constant.TranscriptionProtocol)
		registerTranscriptionTestAuth(t, m, rejected, constant.TranscriptionModel, constant.TranscriptionProtocol)
		registerTranscriptionTestAuth(t, m, wrongType, constant.TranscriptionModel, "openai")

		counts := map[string]int{}
		for range 8 {
			picked, err := m.SelectTranscriptionAuth(t.Context(), constant.TranscriptionModel)
			if err != nil {
				t.Fatalf("SelectTranscriptionAuth(): %v", err)
			}
			counts[picked.ID]++
		}
		if counts[rejected.ID] != 0 || counts[wrongType.ID] != 0 {
			t.Fatalf("ineligible credentials selected: %v", counts)
		}
		if counts[a1.ID] != 6 || counts[a2.ID] != 2 {
			t.Fatalf("expected 6:2 weighted split, got %v", counts)
		}
	})

	t.Run("namespaced_route", func(t *testing.T) {
		m := NewManager(nil, &RoundRobinSelector{}, nil)
		m.RegisterExecutor(transcriptionNoopExecutor{})

		nsModel := "personal/" + constant.TranscriptionModel
		nsAuth := &Auth{
			ID:       t.Name() + "-ns",
			Provider: "codex",
			Prefix:   "personal",
			Status:   StatusActive,
			Metadata: map[string]any{"access_token": "tok-ns"},
		}
		otherAuth := &Auth{
			ID:       t.Name() + "-other",
			Provider: "codex",
			Status:   StatusActive,
			Metadata: map[string]any{"access_token": "tok-other"},
		}
		registerTranscriptionTestAuth(t, m, nsAuth, nsModel, constant.TranscriptionProtocol)
		registerTranscriptionTestAuth(t, m, otherAuth, constant.TranscriptionModel, constant.TranscriptionProtocol)

		picked, err := m.SelectTranscriptionAuth(t.Context(), nsModel)
		if err != nil || picked == nil || picked.ID != nsAuth.ID {
			t.Fatalf("expected namespaced credential %q, got %v (err=%v)", nsAuth.ID, picked, err)
		}
	})
}

func TestTranscriptionSelectionHomeAndPluginSchedulerGuards(t *testing.T) {
	t.Run("plugin_scheduler_never_invoked", func(t *testing.T) {
		m := NewManager(nil, &RoundRobinSelector{}, nil)
		m.RegisterExecutor(transcriptionNoopExecutor{})
		spy := &transcriptionSpyPluginScheduler{}
		m.SetPluginScheduler(spy)
		a := &Auth{
			ID:       t.Name() + "-a",
			Provider: "codex",
			Status:   StatusActive,
			Metadata: map[string]any{"access_token": "tok-a"},
		}
		registerTranscriptionTestAuth(t, m, a, constant.TranscriptionModel, constant.TranscriptionProtocol)

		_, err := m.SelectTranscriptionAuth(t.Context(), constant.TranscriptionModel)
		if err == nil {
			t.Fatal("expected refusal when plugin scheduler is active")
		}
		if spy.calls.Load() != 0 {
			t.Fatalf("plugin scheduler invoked %d times, want 0", spy.calls.Load())
		}
	})

	t.Run("late_home_enablement_returns_503_home_unavailable", func(t *testing.T) {
		m := NewManager(nil, &RoundRobinSelector{}, nil)
		m.RegisterExecutor(transcriptionNoopExecutor{})
		m.SetSelector(&transcriptionHookSelector{
			base: &RoundRobinSelector{},
			onPick: func() {
				m.runtimeConfig.Store(&internalconfig.Config{Home: internalconfig.HomeConfig{Enabled: true}})
			},
		})
		a := &Auth{
			ID:       t.Name() + "-a",
			Provider: "codex",
			Status:   StatusActive,
			Metadata: map[string]any{"access_token": "tok-a"},
		}
		registerTranscriptionTestAuth(t, m, a, constant.TranscriptionModel, constant.TranscriptionProtocol)

		_, err := m.SelectTranscriptionAuth(t.Context(), constant.TranscriptionModel)
		var authErr *Error
		if !errors.As(err, &authErr) || authErr.Code != "home_unavailable" || authErr.StatusCode() != http.StatusServiceUnavailable {
			t.Fatalf("expected home_unavailable/503 on late Home enablement, got %v", err)
		}
	})

	t.Run("concurrent_home_and_plugin_toggles_race_safe", func(t *testing.T) {
		m := NewManager(nil, &RoundRobinSelector{}, nil)
		m.RegisterExecutor(transcriptionNoopExecutor{})
		spy := &transcriptionSpyPluginScheduler{}
		a := &Auth{
			ID:       t.Name() + "-a",
			Provider: "codex",
			Status:   StatusActive,
			Metadata: map[string]any{"access_token": "tok-a"},
		}
		registerTranscriptionTestAuth(t, m, a, constant.TranscriptionModel, constant.TranscriptionProtocol)

		var wg sync.WaitGroup
		stop := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
					m.runtimeConfig.Store(&internalconfig.Config{Home: internalconfig.HomeConfig{Enabled: i%2 == 0}})
					if i%3 == 0 {
						m.SetPluginScheduler(spy)
					} else {
						m.SetPluginScheduler(nil)
					}
				}
			}
		}()
		go func() {
			defer wg.Done()
			for range 200 {
				_, _ = m.SelectTranscriptionAuth(t.Context(), constant.TranscriptionModel)
			}
			close(stop)
		}()
		wg.Wait()
		if spy.calls.Load() != 0 {
			t.Fatalf("plugin scheduler invoked %d times during concurrent toggles, want 0", spy.calls.Load())
		}
	})
}

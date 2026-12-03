package access

import (
	"context"
	"net/http"
	"sync"
)

// Manager coordinates authentication providers.
type Manager struct {
	mu        sync.RWMutex
	providers []Provider
}

// NewManager constructs an empty manager.
func NewManager() *Manager {
	return &Manager{}
}

// SetProviders replaces the active provider list.
func (m *Manager) SetProviders(providers []Provider) {
	if m == nil {
		return
	}
	cloned := make([]Provider, len(providers))
	copy(cloned, providers)
	m.mu.Lock()
	m.providers = cloned
	m.mu.Unlock()
}

// Providers returns a snapshot of the active providers.
func (m *Manager) Providers() []Provider {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	snapshot := make([]Provider, len(m.providers))
	copy(snapshot, m.providers)
	return snapshot
}

// Authenticate evaluates providers until one succeeds.
func (m *Manager) Authenticate(ctx context.Context, r *http.Request) (*Result, *AuthError) {
	return authenticateProviders(ctx, r, m.Providers())
}

// AuthenticateWithoutBody requires the whole configured chain to explicitly support header/query-only
// auth. Validate and use the same snapshot so reload or an earlier success cannot skip a body policy.
func (m *Manager) AuthenticateWithoutBody(ctx context.Context, r *http.Request) (*Result, *AuthError) {
	providers := m.Providers()
	if len(providers) == 0 {
		return nil, NewNoCredentialsError()
	}
	for _, p := range providers {
		capable, ok := p.(interface{ SupportsBodylessAuthentication() bool })
		if !ok || !capable.SupportsBodylessAuthentication() {
			return nil, NewDeniedError("body-dependent authentication unavailable", http.StatusForbidden)
		}
	}
	req := r.Clone(ctx)
	req.Body = http.NoBody
	req.GetBody = nil
	req.Form = nil
	req.PostForm = nil
	req.MultipartForm = nil
	return authenticateProviders(ctx, req, providers)
}

func authenticateProviders(ctx context.Context, r *http.Request, providers []Provider) (*Result, *AuthError) {
	if len(providers) == 0 {
		return nil, nil
	}

	var (
		missing bool
		invalid bool
	)

	for _, provider := range providers {
		if provider == nil {
			continue
		}
		res, authErr := provider.Authenticate(ctx, r)
		if authErr == nil {
			return res, nil
		}
		if IsAuthErrorCode(authErr, AuthErrorCodeNotHandled) {
			continue
		}
		if IsAuthErrorCode(authErr, AuthErrorCodeNoCredentials) {
			missing = true
			continue
		}
		if IsAuthErrorCode(authErr, AuthErrorCodeInvalidCredential) {
			invalid = true
			continue
		}
		return nil, authErr
	}

	if invalid {
		return nil, NewInvalidCredentialError()
	}
	if missing {
		return nil, NewNoCredentialsError()
	}
	return nil, NewNoCredentialsError()
}

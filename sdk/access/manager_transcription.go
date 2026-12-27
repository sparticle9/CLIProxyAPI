package access

import (
	"context"
	"net/http"
)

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

	var (
		missing bool
		invalid bool
	)
	for _, provider := range providers {
		if provider == nil {
			continue
		}
		res, authErr := provider.Authenticate(ctx, req)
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

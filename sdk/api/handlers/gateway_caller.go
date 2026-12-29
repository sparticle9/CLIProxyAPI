package handlers

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
)

type gatewayCallerContextKey struct{}

type gatewayCallerIdentity struct {
	principal [sha256.Size]byte
	provider  string
	caller    string
}

// WithGatewayCaller binds a server-validated caller to the authenticated
// credential. The context marker cannot be supplied in a request header.
func WithGatewayCaller(ctx context.Context, principal, provider, caller string) context.Context {
	return context.WithValue(ctx, gatewayCallerContextKey{}, gatewayCallerIdentity{
		principal: sha256.Sum256([]byte(principal)), provider: provider, caller: caller,
	})
}

// GatewayCallerForAuthenticatedPrincipal preserves an established scope only
// when turn reauthentication still returns the same principal and provider.
func GatewayCallerForAuthenticatedPrincipal(ctx context.Context, principal, provider string) (string, bool, error) {
	value, ok := ctx.Value(gatewayCallerContextKey{}).(gatewayCallerIdentity)
	if !ok {
		return "", false, nil
	}
	hash := sha256.Sum256([]byte(principal))
	if subtle.ConstantTimeCompare(hash[:], value.principal[:]) != 1 || provider != value.provider || value.caller == "" {
		return "", true, errors.New("gateway credential changed during websocket session")
	}
	return value.caller, true, nil
}

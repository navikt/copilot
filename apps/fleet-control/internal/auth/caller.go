package auth

import "context"

// AppCaller returns the M2M caller name for azp, or "" for an unknown client.
func (a *Authz) AppCaller(azp string) string { return a.callers[azp] }

// CheckUser checks a person's OBO token from the primary admin client, as User does, on claims already introspected.
func (a *Authz) CheckUser(claims *TokenClaims, adminClientID string) (ident, email string, err error) {
	return a.checkUser(claims, adminClientID, false)
}

// WithCaller records an admitted M2M caller, so CallerFrom sees it as it would after Require.
func WithCaller(ctx context.Context, caller string) context.Context {
	return context.WithValue(ctx, callerKey{}, caller)
}

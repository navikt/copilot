package auth

import "context"

// AppCaller returns the M2M caller name for azp, or "" for an unknown client.
func (a *Authz) AppCaller(azp string) string { return a.callers[azp] }

// WithCaller records an admitted M2M caller, so CallerFrom sees it as it would after Require.
func WithCaller(ctx context.Context, caller string) context.Context {
	return context.WithValue(ctx, callerKey{}, caller)
}

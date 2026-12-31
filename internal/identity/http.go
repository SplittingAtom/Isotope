package identity

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
)

type principalKey struct{}

// From returns the caller of a request that Require let through.
func From(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// Require lets through only requests with a credential that is accepted, in the header
// "Authorization: Bearer" or "X-API-Key".
func (a *Authenticator) Require(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, err := a.Authenticate(r.Context(), credential(r))
		switch {
		case err == nil:
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal)))
		case errors.Is(err, ErrDenied):
			w.Header().Set("WWW-Authenticate", "Bearer")
			Refuse(w, http.StatusUnauthorized, "unauthenticated", ErrDenied)
		default:
			log.WarnContext(r.Context(), "a caller could not be checked", "error", err)
			w.Header().Set("Retry-After", "5")
			reason := ErrUnavailable
			if errors.Is(err, ErrTokensUnavailable) {
				reason = ErrTokensUnavailable
			}
			Refuse(w, http.StatusServiceUnavailable, "identity_unavailable", reason)
		}
	})
}

func credential(r *http.Request) string {
	if scheme, value, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
		return strings.TrimSpace(value)
	}
	return r.Header.Get("X-API-Key")
}

// Refuse writes a refusal in the shape of the API's errors.
func Refuse(w http.ResponseWriter, status int, code string, reason error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": reason.Error()}})
}

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
)

// Me is the caller.
type Me struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	Email         string       `json:"email"`
	Administrator bool         `json:"administrator" doc:"Whether this caller may do what is reserved to platform administrators."`
	ReadOnly      bool         `json:"readOnly" doc:"Whether this sign-in or token can only read."`
	Token         *TokenLimits `json:"token,omitempty" doc:"What the access token is limited to, when one was used."`
}

// TokenLimits narrow an access token.
type TokenLimits struct {
	Project  string `json:"project"`
	Database string `json:"database,omitempty" doc:"Left out, the token is for the whole project."`
	ReadOnly bool   `json:"readOnly,omitempty"`
}

// Token is an access token without its secret.
type Token struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Limits    TokenLimits `json:"limits"`
	CreatedAt time.Time   `json:"createdAt"`
	ExpiresAt time.Time   `json:"expiresAt"`
}

// IssuedToken is the only answer that has the secret of a token.
type IssuedToken struct {
	Token
	Secret string `json:"secret" doc:"The token itself. It is shown once and cannot be had again."`
}

// NewToken asks for one.
type NewToken struct {
	Name          string      `json:"name" minLength:"1" maxLength:"100" example:"coding agent"`
	Limits        TokenLimits `json:"limits"`
	ExpiresInDays int         `json:"expiresInDays" minimum:"1" maximum:"365"`
}

func tokenOf(t identity.Token) Token {
	return Token{ID: t.ID, Name: t.Name, Limits: TokenLimits{t.Limits.Project, t.Limits.Database, t.Limits.ReadOnly}, CreatedAt: t.CreatedAt.UTC(), ExpiresAt: t.ExpiresAt.UTC()}
}

func (s *server) people(api huma.API) {
	add(api, s, "people", "get-me", http.MethodGet, "/me", "Who you are and what you may do", http.StatusOK,
		func(ctx context.Context, _ *nothing) (*body[Me], error) {
			who := caller(ctx)
			me := Me{ID: who.Person.ID, Name: who.Person.Name, Email: who.Person.Email, Administrator: who.May(identity.Administer, identity.Target{}), ReadOnly: who.ReadOnly}
			if l := who.Limits; l != nil {
				me.ReadOnly = me.ReadOnly || l.ReadOnly
				me.Token = &TokenLimits{l.Project, l.Database, l.ReadOnly}
			}
			return &body[Me]{me}, nil
		})
	add(api, s, "people", "list-tokens", http.MethodGet, "/tokens", "Your access tokens", http.StatusOK,
		func(ctx context.Context, _ *nothing) (*body[list[Token]], error) {
			who, err := s.signedIn(ctx)
			if err != nil {
				return nil, err
			}
			tokens, err := s.Tokens.TokensOf(ctx, who.Person.ID)
			if err != nil {
				return nil, s.noTokens(err)
			}
			out := make([]Token, len(tokens))
			for i, t := range tokens {
				out[i] = tokenOf(t)
			}
			return listed(out), nil
		})
	add(api, s, "people", "create-token", http.MethodPost, "/tokens", "Create an access token that can do less than you", http.StatusCreated,
		func(ctx context.Context, in *struct{ Body NewToken }) (*body[IssuedToken], error) {
			who, err := s.signedIn(ctx)
			if err != nil {
				return nil, err
			}
			limits, target := in.Body.Limits, identity.Target{}
			note(ctx, func(e *history.Entry) {
				e.Project, e.Database, e.Target = limits.Project, limits.Database, in.Body.Name
				e.Detail = fmt.Sprintf("read-only: %t, for %d days", limits.ReadOnly, in.Body.ExpiresInDays)
			})
			if limits.Database != "" {
				if _, err := s.database(ctx, limits.Project, limits.Database, identity.View); err != nil {
					return nil, err
				}
			}
			p, err := s.in(ctx, limits.Project, identity.View, nil)
			if err != nil {
				return nil, err
			}
			target.Project, target.Groups, target.Database = p.Name, p.Spec.Groups, limits.Database
			if who.ReadOnly && !limits.ReadOnly {
				return nil, badField("limits.readOnly", "this sign-in is read-only, so it can create only read-only tokens")
			}
			secret, token, err := s.Authenticator.IssueToken(ctx, who, in.Body.Name, target, limits.ReadOnly, time.Duration(in.Body.ExpiresInDays)*24*time.Hour)
			if err != nil {
				return nil, s.noTokens(err)
			}
			return &body[IssuedToken]{IssuedToken{tokenOf(token), secret}}, nil
		})
	add(api, s, "people", "revoke-token", http.MethodDelete, "/tokens/{id}", "Revoke an access token, which ends it at once", http.StatusNoContent,
		func(ctx context.Context, in *struct {
			ID string `path:"id"`
		}) (*nothing, error) {
			who, err := s.signedIn(ctx)
			if err != nil {
				return nil, err
			}
			err = s.Tokens.RevokeToken(ctx, who.Person.ID, in.ID)
			if errors.Is(err, identity.ErrNoToken) {
				return nil, refuse(http.StatusNotFound, "you have no such access token")
			}
			if err != nil {
				return nil, s.noTokens(err)
			}
			return nil, nil
		})
}

// signedIn refuses an access token, which must not see or make others.
func (s *server) signedIn(ctx context.Context) (identity.Principal, error) {
	who := caller(ctx)
	if who.TokenID != "" {
		return who, refuse(http.StatusForbidden, "an access token cannot manage access tokens; sign in to do that")
	}
	return who, nil
}

func (s *server) noTokens(err error) error {
	s.log.Error("the access tokens cannot be reached", "error", err)
	return refuse(http.StatusServiceUnavailable, "%s", identity.ErrTokensUnavailable.Error())
}

// visible says whether the caller has any role in a project, for lists.
func visible(who identity.Principal, p *v1alpha1.Project) bool {
	if who.Limits != nil && who.Limits.Project != p.Name {
		return false
	}
	return who.Person.ID != "" && who.RoleIn(p.Spec.Groups) >= identity.RoleViewer
}

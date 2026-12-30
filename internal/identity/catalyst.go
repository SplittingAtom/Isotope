package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	catalystTimeout = 5 * time.Second
	// contractVersion is the version of Catalyst's introspection and directory contracts
	// this client knows. Any other is refused, as they ask.
	contractVersion = "1"
	maxAnswerBytes  = 1 << 20
	maxCredential   = 8 << 10
)

// CatalystConfig says where Catalyst is and who Isotope is to it.
type CatalystConfig struct {
	// URL of Catalyst's API.
	URL string
	// Resource is Isotope's own address as registered with Catalyst. A sign-in token is
	// accepted only when it was issued for it.
	Resource string
	// ConsoleClientID is the OAuth client the console signs people in with.
	ConsoleClientID string
	// DirectoryKey is the key of Isotope's service account, which may read the directory.
	DirectoryKey string
}

type catalyst struct {
	config CatalystConfig
	client *http.Client
}

// NewCatalyst returns the provider for a Catalyst.
func NewCatalyst(config CatalystConfig) (Provider, error) {
	for name, value := range map[string]string{"Catalyst address": config.URL, "Isotope address": config.Resource} {
		if parsed, err := url.Parse(value); err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return nil, fmt.Errorf("the %s must be a full address such as https://isotope.example.com", name)
		}
	}
	if config.ConsoleClientID == "" || config.DirectoryKey == "" {
		return nil, errors.New("the console's client id and the directory key are both needed")
	}
	config.URL = strings.TrimRight(config.URL, "/")
	return &catalyst{config: config, client: &http.Client{
		Timeout: catalystTimeout,
		// A credential must not follow a redirect to somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

type group struct {
	Name string `json:"name"`
}

func names(groups []group) []string {
	out := make([]string, len(groups))
	for i, g := range groups {
		out[i] = g.Name
	}
	return out
}

func (c *catalyst) Identify(ctx context.Context, credential string) (Identity, error) {
	if credential == "" || len(credential) > maxCredential {
		return Identity{}, ErrDenied
	}
	body, err := json.Marshal(map[string]string{"token": credential, "resource": c.config.Resource})
	if err != nil {
		return Identity{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.config.URL+"/auth/introspect", bytes.NewReader(body)) //nolint:gosec // The address is the administrator's setting, not the caller's.
	if err != nil {
		return Identity{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	var answer struct {
		Active        *bool   `json:"active"`
		Version       string  `json:"ver"`
		TokenType     string  `json:"token_type"`
		Subject       string  `json:"sub"`
		PrincipalType string  `json:"principal_type"`
		Email         string  `json:"email"`
		DisplayName   string  `json:"display_name"`
		Groups        []group `json:"groups"`
		Expires       int64   `json:"exp"`
		Audience      string  `json:"aud"`
		ClientID      string  `json:"client_id"`
		OAuthScope    string  `json:"oauth_scope"`
	}
	status, err := c.do(request, &answer)
	if err != nil {
		return Identity{}, err
	}
	if status != http.StatusOK || answer.Active == nil {
		return Identity{}, fmt.Errorf("%w (introspection answered %d)", ErrUnavailable, status)
	}
	if !*answer.Active {
		return Identity{}, ErrDenied
	}
	if answer.Version != contractVersion {
		return Identity{}, fmt.Errorf("%w (introspection speaks version %q, Isotope knows %s)", ErrUnavailable, answer.Version, contractVersion)
	}
	if answer.PrincipalType != "user" || answer.Subject == "" {
		return Identity{}, ErrDenied
	}
	identity := Identity{Person: Person{ID: answer.Subject, Email: answer.Email, Name: answer.DisplayName, Groups: names(answer.Groups)}}
	if answer.Expires > 0 {
		identity.ExpiresAt = time.Unix(answer.Expires, 0)
	}
	switch answer.TokenType {
	case "personal_key":
	case "mcp_oauth":
		if answer.Audience != c.config.Resource {
			return Identity{}, ErrDenied
		}
		// The console asks Catalyst only for reading, because that is about Catalyst's data.
		// From any other application it is what the person agreed the application may do.
		if answer.ClientID != c.config.ConsoleClientID {
			identity.Agent = answer.ClientID
		}
		identity.ReadOnly = answer.ClientID != c.config.ConsoleClientID &&
			!slices.Contains(strings.Fields(answer.OAuthScope), "write")
	default:
		// Catalyst's own session and internal tokens, and types added later.
		return Identity{}, ErrDenied
	}
	return identity, nil
}

func (c *catalyst) Lookup(ctx context.Context, id string) (Person, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.config.URL+"/auth/directory/people/"+url.PathEscape(id), nil) //nolint:gosec // The address is the administrator's setting, not the caller's.
	if err != nil {
		return Person{}, err
	}
	request.Header.Set("X-API-Key", c.config.DirectoryKey)
	var answer struct {
		Version string `json:"ver"`
		Person  *struct {
			ID          string  `json:"id"`
			DisplayName string  `json:"display_name"`
			Email       string  `json:"email"`
			Active      bool    `json:"active"`
			Groups      []group `json:"groups"`
		} `json:"person"`
	}
	status, err := c.do(request, &answer)
	switch {
	case err != nil && status != http.StatusNotFound:
		return Person{}, err
	case status == http.StatusNotFound:
		return Person{}, ErrDenied
	case status != http.StatusOK || answer.Person == nil || answer.Person.ID != id:
		return Person{}, fmt.Errorf("%w (the directory answered %d)", ErrUnavailable, status)
	case answer.Version != contractVersion:
		return Person{}, fmt.Errorf("%w (the directory speaks version %q, Isotope knows %s)", ErrUnavailable, answer.Version, contractVersion)
	case !answer.Person.Active:
		return Person{}, ErrDenied
	}
	p := answer.Person
	return Person{ID: p.ID, Email: p.Email, Name: p.DisplayName, Groups: names(p.Groups)}, nil
}

// do sends a request and reads its JSON. The error says nothing of what was sent.
func (c *catalyst) do(request *http.Request, answer any) (int, error) {
	request.Header.Set("Accept", "application/json")
	response, err := c.client.Do(request) //nolint:gosec // The address is the administrator's setting, not the caller's.
	if err != nil {
		return 0, fmt.Errorf("%w (%s: %w)", ErrUnavailable, request.URL.Path, errors.Unwrap(err))
	}
	defer func() { _ = response.Body.Close() }()
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswerBytes)).Decode(answer); err != nil {
		return response.StatusCode, fmt.Errorf("%w (%s answered %d without JSON)", ErrUnavailable, request.URL.Path, response.StatusCode)
	}
	return response.StatusCode, nil
}

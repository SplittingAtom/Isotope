package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// Check says what is wrong between Isotope and Catalyst, before an installation: whether it answers,
// speaks the versions of its contracts that Isotope knows, and lets Isotope's key read the directory.
func (c *Catalyst) Check(ctx context.Context) error {
	body, err := json.Marshal(map[string]string{"token": c.config.DirectoryKey})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.config.URL+"/auth/introspect", bytes.NewReader(body)) //nolint:gosec // The address is the administrator's setting, not the caller's.
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	var introspected struct {
		Active  *bool  `json:"active"`
		Version string `json:"ver"`
	}
	status, err := c.do(request, &introspected)
	switch {
	case err != nil:
		return err
	case status != http.StatusOK || introspected.Active == nil:
		return fmt.Errorf("%w (introspection answered %d)", ErrUnavailable, status)
	case !*introspected.Active:
		return errors.New("it does not accept the directory key; it needs the key of a service account that is active")
	case introspected.Version != contractVersion:
		return fmt.Errorf("its introspection contract is at version %.20s, and Isotope needs version %s", introspected.Version, contractVersion)
	}
	// Nobody has this id. Who may not read the directory is told so instead.
	request, err = http.NewRequestWithContext(ctx, http.MethodGet, c.config.URL+"/auth/directory/people/isotope-preflight", nil) //nolint:gosec // As above.
	if err != nil {
		return err
	}
	request.Header.Set("X-API-Key", c.config.DirectoryKey)
	var ignored any
	switch status, err := c.do(request, &ignored); {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return errors.New("the service account of the directory key may not read the directory")
	case status == http.StatusNotFound || status == http.StatusOK && err == nil:
		return nil
	case err != nil:
		return err
	default:
		return fmt.Errorf("%w (the directory answered %d)", ErrUnavailable, status)
	}
}

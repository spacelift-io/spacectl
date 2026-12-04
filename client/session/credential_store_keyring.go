package session

import (
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

const keyringService = "spacectl"

// osKeyring keeps secrets in the OS credential store: the macOS Keychain,
// Windows Credential Manager, or the Secret Service on Linux. The stored value
// is the raw secret with no wrapper, to stay under the platform size limits.
type osKeyring struct{}

func (osKeyring) get(id secretID) (string, error) {
	secret, err := keyring.Get(keyringService, id.String())
	if errors.Is(err, keyring.ErrNotFound) {
		return "", errSecretNotFound
	}
	if err != nil {
		return "", fmt.Errorf("OS keyring: %w", err)
	}
	return secret, nil
}

func (osKeyring) set(id secretID, secret string) error {
	err := keyring.Set(keyringService, id.String(), secret)
	if errors.Is(err, keyring.ErrSetDataTooBig) {
		return errSecretTooBig
	}
	if err != nil {
		return fmt.Errorf("OS keyring: %w", err)
	}
	return nil
}

func (osKeyring) remove(id secretID) error {
	err := keyring.Delete(keyringService, id.String())
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("OS keyring: %w", err)
	}
	return nil
}

func (osKeyring) describe(id secretID) string {
	return fmt.Sprintf("service %q, account %q", keyringService, id.String())
}

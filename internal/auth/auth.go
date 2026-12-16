// Package auth stores the eero user token in the macOS Keychain, service "eero-mcp".
// The token never goes to a file or a log.
package auth

import (
	"errors"

	"github.com/zalando/go-keyring"
)

const (
	Service = "eero-mcp"
	account = "user_token"
)

// ErrNoToken means nothing is saved; run `eero-mcp login`.
var ErrNoToken = errors.New("no saved token")

// Load returns the saved token, or ErrNoToken.
func Load() (string, error) {
	t, err := keyring.Get(Service, account)
	if errors.Is(err, keyring.ErrNotFound) || (err == nil && t == "") {
		return "", ErrNoToken
	}
	if err != nil {
		return "", errors.New("reading token from Keychain: " + err.Error())
	}
	return t, nil
}

// Save stores token, replacing any saved one.
func Save(token string) error {
	if token == "" {
		return errors.New("refusing to save an empty token")
	}
	if err := keyring.Set(Service, account, token); err != nil {
		return errors.New("saving token to Keychain: " + err.Error())
	}
	return nil
}

// Delete removes the saved token. Deleting when none is saved is not an error.
func Delete() error {
	err := keyring.Delete(Service, account)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return errors.New("deleting token from Keychain: " + err.Error())
	}
	return nil
}

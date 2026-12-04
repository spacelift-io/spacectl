package session

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// CredentialStore names where the secret part of a profile's credentials is
// kept. It is the value of --credential-store, SPACECTL_CREDENTIAL_STORE,
// "defaultCredentialStore" and a profile's "credential_store".
//
// It is never validated when config.json is decoded, so a file written by a
// newer spacectl that knows another store still loads. An unknown value is an
// error only where it is used.
type CredentialStore string

const (
	// CredentialStoreFile keeps the secret in config.json. It is the default,
	// and the empty value means the same.
	CredentialStoreFile CredentialStore = "file"

	// CredentialStoreKeyring keeps the secret in the OS credential store.
	CredentialStoreKeyring CredentialStore = "keyring"
)

// EnvSpacectlCredentialStore is the name of the environment variable that
// selects the credential store for `spacectl profile login`.
const EnvSpacectlCredentialStore = "SPACECTL_CREDENTIAL_STORE" // #nosec G101

// externalStores lists every store that keeps the secret outside config.json.
// The file store is not in it: its secret is a field of the profile.
//
// A factory receives the config directory because a store may keep its own
// files next to config.json.
var externalStores = map[CredentialStore]func(configDir string) secretStore{
	CredentialStoreKeyring: func(string) secretStore { return osKeyring{} },
}

// secretStore holds one secret per profile outside config.json.
type secretStore interface {
	// get returns errSecretNotFound when there is no secret for id.
	get(id secretID) (string, error)
	// set creates or overwrites the secret. It returns errSecretTooBig when
	// the store cannot hold a secret of this size.
	set(id secretID, secret string) error
	// remove deletes the secret. A missing secret is not an error.
	remove(id secretID) error
	// describe names the entry so that a person can find it by hand.
	describe(id secretID) string
}

var (
	errSecretNotFound = errors.New("no secret stored for this profile")
	errSecretTooBig   = errors.New("secret is too large for this credential store")
)

// secretID addresses one profile's secret in an external store.
type secretID struct {
	// Host is the host of the profile's endpoint, lower-cased, port included.
	Host string
	// Alias is the profile alias.
	Alias string
}

func (id secretID) String() string { return id.Host + "/" + id.Alias }

// CredentialStores returns the supported credential stores, file first.
func CredentialStores() []CredentialStore {
	stores := []CredentialStore{CredentialStoreFile}
	for store := range externalStores {
		stores = append(stores, store)
	}
	slices.Sort(stores[1:])
	return stores
}

func (c CredentialStore) isFile() bool { return c == "" || c == CredentialStoreFile }

// open returns the external store named c. Callers check isFile first.
func (c CredentialStore) open(configDir string) (secretStore, error) {
	factory, ok := externalStores[c]
	if !ok {
		names := make([]string, 0, len(externalStores)+1)
		for _, store := range CredentialStores() {
			names = append(names, string(store))
		}
		return nil, fmt.Errorf("unknown credential store %q (supported: %s)", string(c), strings.Join(names, ", "))
	}
	return factory(configDir), nil
}

func (c CredentialStore) validate() error {
	if c.isFile() {
		return nil
	}
	_, err := c.open("")
	return err
}

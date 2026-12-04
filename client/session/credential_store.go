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

var externalStores = map[CredentialStore]secretStore{
	CredentialStoreKeyring: osKeyring{},
}

type secretStore interface {
	get(id secretID) (string, error)
	set(id secretID, secret string) error
	remove(id secretID) error
	describe(id secretID) string
}

var (
	errSecretNotFound = errors.New("no secret stored for this profile")
	errSecretTooBig   = errors.New("secret is too large for this credential store")
)

type secretID struct {
	Host  string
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

func (c CredentialStore) open() (secretStore, error) {
	store, ok := externalStores[c]
	if !ok {
		names := make([]string, 0, len(externalStores)+1)
		for _, store := range CredentialStores() {
			names = append(names, string(store))
		}
		return nil, fmt.Errorf("unknown credential store %q (supported: %s)", string(c), strings.Join(names, ", "))
	}
	return store, nil
}

func (c CredentialStore) validate() error {
	if c.isFile() {
		return nil
	}
	_, err := c.open()
	return err
}

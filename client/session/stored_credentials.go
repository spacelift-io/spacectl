package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// CredentialsType represents the type of credentials being used.
type CredentialsType uint

const (
	// CredentialsTypeInvalid represents an invalid zero value for the
	// CredentialsType.
	CredentialsTypeInvalid CredentialsType = iota

	// CredentialsTypeAPIKey represents credentials stored as an API key
	// id-secret pair.
	CredentialsTypeAPIKey

	// CredentialsTypeGitHubToken represents credentials stored as a GitHub
	// access token.
	CredentialsTypeGitHubToken

	// CredentialsTypeAPIToken represents credentials stored as a JWT
	// access token.
	CredentialsTypeAPIToken
)

// EnvSpaceliftProxyAuthToken is the name of the environment variable that,
// when set, supplies the token sent in the Proxy-Authorization header. It
// takes precedence over any proxy_auth configuration in the profile.
const EnvSpaceliftProxyAuthToken = "SPACELIFT_PROXY_AUTH_TOKEN" // #nosec G101

// String returns the string representation of the type.
func (t CredentialsType) String() string {
	return [...]string{"Invalid", "API Key", "GitHub", "API Token"}[t]
}

// ProxyAuthConfig configures a Proxy-Authorization header to be injected on
// outgoing requests. This is useful when Spacelift sits behind a reverse proxy
// (such as GCP Identity-Aware Proxy or Azure AD Application Proxy) that
// requires its own authentication separate from Spacelift's bearer token.
//
// Sources are consulted in this order: the SPACELIFT_PROXY_AUTH_TOKEN
// environment variable, then TokenFile, then Command. The first one that is
// set wins.
type ProxyAuthConfig struct {
	// TokenFile is the path of a file whose contents (trimmed) are used as the
	// proxy auth token. The file is re-read when the proxy rejects the token,
	// so it can be refreshed by an external process.
	TokenFile string `json:"token_file,omitempty"`

	// Command is the command (program + args) to run to obtain a proxy auth
	// token. The token is read from stdout (trimmed). The program must be given
	// as an absolute path, and the configuration file that names it must not be
	// writable by other users.
	Command []string `json:"command,omitempty"`
}

// StoredCredentials is a filesystem representation of the credentials.
//
// In memory the secret may be set or empty. On disk it is present only for the
// file credential store: MarshalJSON drops it for every other store.
type StoredCredentials struct {
	Type        CredentialsType  `json:"type,omitempty"`
	Endpoint    string           `json:"endpoint,omitempty"`
	AccessToken string           `json:"access_token,omitempty"`
	KeyID       string           `json:"key_id,omitempty"`
	KeySecret   string           `json:"key_secret,omitempty"`
	ProxyAuth   *ProxyAuthConfig `json:"proxy_auth,omitempty"`

	// CredentialStore is where the secret is kept. Empty means file.
	CredentialStore CredentialStore `json:"credential_store,omitempty"`

	// profile is set by ProfileManager for credentials it loaded or saved.
	// Nil for credentials built by hand.
	profile *profileBinding
}

// profileBinding ties credentials to the profile that owns them, which is
// what Session needs to find a secret kept outside config.json.
type profileBinding struct {
	alias     string
	configDir string

	// persisted is where config.json, as last loaded or written, says the
	// secret is. Session reads from here and ProfileManager cleans up from
	// here, not from the exported fields: a caller may edit a loaded profile
	// in place before passing it back to Create.
	persisted placement
}

// placement says where a profile's secret is kept. The zero value means in
// config.json.
type placement struct {
	store CredentialStore
	id    secretID
}

func (p placement) inline() bool { return p.store == "" }

// Store returns the credential store of these credentials, with the empty
// value normalised to CredentialStoreFile.
func (s *StoredCredentials) Store() CredentialStore {
	if s.CredentialStore.isFile() {
		return CredentialStoreFile
	}
	return s.CredentialStore
}

// secretField returns the field that holds the secret for this credentials
// type. It is the only code that knows which field that is.
func (s *StoredCredentials) secretField() *string {
	if s.Type == CredentialsTypeAPIKey {
		return &s.KeySecret
	}
	return &s.AccessToken
}

// MarshalJSON keeps the secret out of the encoding for every credential store
// other than file, unknown stores included. The file store is encoded as an
// absent "credential_store".
func (s StoredCredentials) MarshalJSON() ([]byte, error) {
	type wire StoredCredentials
	w := wire(s)
	if s.CredentialStore.isFile() {
		w.CredentialStore = ""
	} else {
		w.AccessToken, w.KeySecret = "", ""
	}
	return json.Marshal(w)
}

// Session creates a Spacelift Session from stored credentials. It is the only
// place a secret is read from a credential store other than config.json.
func (s *StoredCredentials) Session(ctx context.Context, client *http.Client) (Session, error) {
	creds, err := s.unsealed()
	if err != nil {
		return nil, err
	}

	switch creds.Type {
	case CredentialsTypeAPIKey:
		return FromAPIKey(ctx, client)(creds.Endpoint, creds.KeyID, creds.KeySecret)
	case CredentialsTypeGitHubToken:
		return FromGitHubToken(ctx, client)(creds.Endpoint, creds.AccessToken)
	case CredentialsTypeAPIToken:
		return FromAPIToken(ctx, client)(creds.Endpoint, creds.AccessToken)
	default:
		return nil, fmt.Errorf("unexpected credentials type: %d", creds.Type)
	}
}

// unsealed returns a copy of s that holds the secret. A secret already in
// memory wins, which is how a login validates credentials before saving them.
// s itself is never modified, so a loaded secret cannot outlive the call.
func (s *StoredCredentials) unsealed() (StoredCredentials, error) {
	if s.CredentialStore.isFile() || *s.secretField() != "" {
		return *s, nil
	}

	if s.profile == nil || s.profile.persisted.inline() {
		return StoredCredentials{}, fmt.Errorf("credentials use the %s credential store, but no ProfileManager saved them there", s.CredentialStore)
	}
	alias, at := s.profile.alias, s.profile.persisted

	store, err := at.store.open(s.profile.configDir)
	if err != nil {
		return StoredCredentials{}, fmt.Errorf("profile '%s': %w", alias, err)
	}

	secret, err := store.get(at.id)
	if errors.Is(err, errSecretNotFound) {
		return StoredCredentials{}, fmt.Errorf("no credentials found for profile '%s' in the %s credential store (%s) - run `spacectl profile login %s`",
			alias, at.store, store.describe(at.id), alias)
	}
	if err != nil {
		return StoredCredentials{}, fmt.Errorf("could not read the credentials of profile '%s' from the %s credential store: %w - if this persists, run `spacectl profile login --credential-store %s %s`",
			alias, at.store, err, CredentialStoreFile, alias)
	}

	unsealed := *s
	*unsealed.secretField() = secret
	return unsealed, nil
}

// secretID derives the address of these credentials' secret under alias. The
// address is still usable when the endpoint has no host: nothing is stored
// under it, so reads report that the credentials are missing.
func (s *StoredCredentials) secretID(alias string) (secretID, error) {
	id := secretID{Alias: alias}
	if endpoint, err := url.Parse(s.Endpoint); err == nil {
		id.Host = strings.ToLower(endpoint.Host)
	}
	if id.Host == "" {
		return id, fmt.Errorf("endpoint %q has no host to name the stored credentials by", s.Endpoint)
	}
	return id, nil
}

// placement derives where these credentials keep their secret under alias.
func (s *StoredCredentials) placement(alias string) (placement, error) {
	if s.CredentialStore.isFile() {
		return placement{}, nil
	}
	id, err := s.secretID(alias)
	return placement{store: s.CredentialStore, id: id}, err
}

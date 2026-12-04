package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/pterm/pterm"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/spacelift-io/spacectl/client/session"
)

// TestMain replaces the OS keyring with go-keyring's in-memory one, so that no test in this
// package can read or write a developer's real credential store.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

// setupCredentialStoreLogin prepares a login to "target" next to an existing, selected file
// profile, with an empty in-memory keyring.
func setupCredentialStoreLogin(t *testing.T) {
	t.Helper()

	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
	t.Setenv(session.EnvSpacectlCredentialStore, "")
	setupProxyAuthLogin(t)
}

// breakKeyring makes every later keyring call fail with err.
func breakKeyring(t *testing.T, err error) {
	t.Helper()
	keyring.MockInitWithError(err)
	t.Cleanup(keyring.MockInit)
}

func runLogin(server *proxyAuthLoginServer, method string, args ...string) error {
	return newProfileCommand().Run(context.Background(),
		append([]string{"profile", "login", "--method", method, "--endpoint", server.URL}, args...))
}

// keyringAccount is the keyring account of the profile "target" on server.
func keyringAccount(server *proxyAuthLoginServer) string {
	return strings.TrimPrefix(server.URL, "http://") + "/target"
}

func savedProfile(t *testing.T, alias string) *session.Profile {
	t.Helper()

	reloaded, err := session.UserProfileManager()
	require.NoError(t, err)
	profile, err := reloaded.Get(alias)
	require.NoError(t, err)
	require.NotNil(t, profile)
	return profile
}

func TestLoginToKeyringLeavesNoSecretInConfigFile(t *testing.T) {
	for method, secret := range map[string]string{methodAPI: "key-secret", methodGithub: "github-token"} {
		t.Run(method, func(t *testing.T) {
			setupCredentialStoreLogin(t)
			server := newProxyAuthLoginServer(t, method, "", http.StatusOK)

			require.NoError(t, runLogin(server, method, "--credential-store", "keyring", "target"))

			config := string(readProxyAuthLoginConfig(t))
			require.NotContains(t, config, secret)
			require.Contains(t, config, `"credential_store": "keyring"`)

			stored, err := keyring.Get("spacectl", keyringAccount(server))
			require.NoError(t, err)
			require.Equal(t, secret, stored)

			sess, err := savedProfile(t, "target").Credentials.Session(context.Background(), http.DefaultClient)
			require.NoError(t, err)
			token, err := sess.BearerToken(context.Background())
			require.NoError(t, err)
			require.Equal(t, "token", token)
		})
	}
}

func TestLoginCredentialStoreResolution(t *testing.T) {
	t.Run("the flag applies to that login only", func(t *testing.T) {
		setupCredentialStoreLogin(t)
		server := newProxyAuthLoginServer(t, methodAPI, "", http.StatusOK)

		require.NoError(t, runLogin(server, methodAPI, "--credential-store", "keyring", "target"))
		require.NoError(t, runLogin(server, methodAPI, "another"))

		require.Equal(t, session.CredentialStoreKeyring, savedProfile(t, "target").Credentials.Store())
		require.Equal(t, session.CredentialStoreFile, savedProfile(t, "another").Credentials.Store())
		require.Equal(t, "key-secret", savedProfile(t, "another").Credentials.KeySecret)
	})

	t.Run("logging in again keeps the profile's store", func(t *testing.T) {
		setupCredentialStoreLogin(t)
		server := newProxyAuthLoginServer(t, methodAPI, "", http.StatusOK)
		require.NoError(t, runLogin(server, methodAPI, "--credential-store", "keyring", "target"))
		t.Setenv(session.EnvSpaceliftAPIKeySecret, "rotated-secret")

		require.NoError(t, runLogin(server, methodAPI, "target"))

		require.NotContains(t, string(readProxyAuthLoginConfig(t)), "rotated-secret")
		stored, err := keyring.Get("spacectl", keyringAccount(server))
		require.NoError(t, err)
		require.Equal(t, "rotated-secret", stored)
	})

	t.Run("the environment variable selects the store and the flag wins over it", func(t *testing.T) {
		setupCredentialStoreLogin(t)
		server := newProxyAuthLoginServer(t, methodAPI, "", http.StatusOK)
		t.Setenv(session.EnvSpacectlCredentialStore, "keyring")

		require.NoError(t, runLogin(server, methodAPI, "target"))
		require.Equal(t, session.CredentialStoreKeyring, savedProfile(t, "target").Credentials.Store())

		require.NoError(t, runLogin(server, methodAPI, "--credential-store", "file", "another"))
		require.Equal(t, session.CredentialStoreFile, savedProfile(t, "another").Credentials.Store())
	})

	t.Run("defaultCredentialStore applies to new profiles and survives the login", func(t *testing.T) {
		setupCredentialStoreLogin(t)
		server := newProxyAuthLoginServer(t, methodAPI, "", http.StatusOK)
		createProxyAuthLoginProfile(t, server.URL, nil)
		setDefaultCredentialStore(t, "keyring")

		require.NoError(t, runLogin(server, methodAPI, "target"))
		require.NoError(t, runLogin(server, methodAPI, "another"))

		require.Equal(t, session.CredentialStoreFile, savedProfile(t, "target").Credentials.Store(), "an existing file profile must stay in the file")
		require.Equal(t, session.CredentialStoreKeyring, savedProfile(t, "another").Credentials.Store())
		require.Contains(t, string(readProxyAuthLoginConfig(t)), `"defaultCredentialStore": "keyring"`)
	})

	t.Run("an unknown store fails before the user authenticates", func(t *testing.T) {
		setupCredentialStoreLogin(t)
		server := newProxyAuthLoginServer(t, methodAPI, "", http.StatusOK)

		err := runLogin(server, methodAPI, "--credential-store", "vault", "target")

		require.ErrorContains(t, err, `unknown credential store "vault"`)
		require.Zero(t, server.requests)
	})
}

// setDefaultCredentialStore edits config.json the way a user would, since no command sets
// the default.
func setDefaultCredentialStore(t *testing.T, store string) {
	t.Helper()

	var config map[string]any
	require.NoError(t, json.Unmarshal(readProxyAuthLoginConfig(t), &config))
	config["defaultCredentialStore"] = store
	data, err := json.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manager.ConfigurationFile, data, 0o600))
}

func TestLoginMovesAKeyringProfileBackToFile(t *testing.T) {
	setupCredentialStoreLogin(t)
	server := newProxyAuthLoginServer(t, methodAPI, "", http.StatusOK)
	require.NoError(t, runLogin(server, methodAPI, "--credential-store", "keyring", "target"))

	require.NoError(t, runLogin(server, methodAPI, "--credential-store", "file", "target"))

	require.Equal(t, "key-secret", savedProfile(t, "target").Credentials.KeySecret)
	require.NotContains(t, string(readProxyAuthLoginConfig(t)), "credential_store")
	_, err := keyring.Get("spacectl", keyringAccount(server))
	require.ErrorIs(t, err, keyring.ErrNotFound)
}

func TestLoginWithUnavailableKeyringFailsBeforeAuthenticating(t *testing.T) {
	setupCredentialStoreLogin(t)
	server := newProxyAuthLoginServer(t, methodAPI, "", http.StatusOK)
	originalConfig := readProxyAuthLoginConfig(t)
	breakKeyring(t, errors.New("no secret service"))

	err := runLogin(server, methodAPI, "--credential-store", "keyring", "target")

	require.ErrorContains(t, err, "no secret service")
	require.ErrorContains(t, err, "--credential-store file")
	require.Zero(t, server.requests)
	require.Equal(t, originalConfig, readProxyAuthLoginConfig(t), "a rejected login changed the profile configuration")
}

// TestPersistAccessCredentialsSecretTooLarge covers a secret that the platform's credential
// store cannot hold. The size of a Spacelift session token is not guaranteed to fit.
func TestPersistAccessCredentialsSecretTooLarge(t *testing.T) {
	setupCredentialStoreLogin(t)
	originalConfig := readProxyAuthLoginConfig(t)
	breakKeyring(t, keyring.ErrSetDataTooBig)
	profileAlias = "target"

	err := persistAccessCredentials(&session.StoredCredentials{
		Type:            session.CredentialsTypeAPIToken,
		Endpoint:        "https://spacectl.app.spacelift.io",
		AccessToken:     sampleAPIToken,
		CredentialStore: session.CredentialStoreKeyring,
	})

	require.ErrorContains(t, err, "too large")
	require.ErrorContains(t, err, "--credential-store file")
	require.Equal(t, originalConfig, readProxyAuthLoginConfig(t), "a rejected login changed the profile configuration")
}

func TestLogoutRemovesTheKeyringEntry(t *testing.T) {
	setupCredentialStoreLogin(t)
	server := newProxyAuthLoginServer(t, methodAPI, "", http.StatusOK)
	require.NoError(t, runLogin(server, methodAPI, "--credential-store", "keyring", "target"))

	require.NoError(t, Command().Run(context.Background(), []string{"profile", "logout", "target"}))

	_, err := keyring.Get("spacectl", keyringAccount(server))
	require.ErrorIs(t, err, keyring.ErrNotFound)
	reloaded, err := session.UserProfileManager()
	require.NoError(t, err)
	profile, err := reloaded.Get("target")
	require.NoError(t, err)
	require.Nil(t, profile)
}

// TestListShowsTheCredentialStore also covers that listing profiles works while the keyring
// is unavailable: the store is metadata, and reading it must not need the secret.
func TestListShowsTheCredentialStore(t *testing.T) {
	setupCredentialStoreLogin(t)
	server := newProxyAuthLoginServer(t, methodAPI, "", http.StatusOK)
	require.NoError(t, runLogin(server, methodAPI, "--credential-store", "keyring", "target"))
	breakKeyring(t, errors.New("keyring must not be used"))

	t.Run("json", func(t *testing.T) {
		var listed []map[string]any
		output := captureStdout(t, func() {
			require.NoError(t, Command().Run(context.Background(), []string{"profile", "list", "--output", "json"}))
		})
		require.NoError(t, json.Unmarshal([]byte(output), &listed))

		stores := map[string]any{}
		for _, profile := range listed {
			stores[profile["alias"].(string)] = profile["credentialStore"]
		}
		require.Equal(t, map[string]any{"selected": "file", "target": "keyring"}, stores)
	})

	t.Run("table", func(t *testing.T) {
		var output bytes.Buffer
		pterm.SetDefaultOutput(&output)
		t.Cleanup(func() { pterm.SetDefaultOutput(os.Stdout) })

		require.NoError(t, Command().Run(context.Background(), []string{"profile", "list", "--no-color"}))

		require.Regexp(t, `Type\s+│\s+Store`, output.String())
		require.Regexp(t, `target.*API Key\s+│\s+keyring`, output.String())
		require.Regexp(t, `selected.*API Token\s+│\s+file`, output.String())
	})
}

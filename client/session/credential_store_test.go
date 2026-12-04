package session_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/onsi/gomega"
	"github.com/zalando/go-keyring"

	"github.com/spacelift-io/spacectl/client/session"
)

const (
	keyringService  = "spacectl"
	keyringEndpoint = "https://Unicorn.app.spacelift.io:8443/"
	keyringAccount  = "unicorn.app.spacelift.io:8443/work"
)

// TestMain replaces the OS keyring with go-keyring's in-memory one, so that no test in this
// package can read or write a developer's real credential store.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

// useKeyring gives a test an empty in-memory keyring.
func useKeyring(t *testing.T) {
	t.Helper()
	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
}

// breakKeyring makes every later keyring call fail with err. The entries stored so far are lost.
func breakKeyring(t *testing.T, err error) {
	t.Helper()
	keyring.MockInitWithError(err)
	t.Cleanup(keyring.MockInit)
}

func newKeyringManager(t *testing.T) (*session.ProfileManager, *bytes.Buffer) {
	t.Helper()
	t.Setenv(session.EnvSpaceliftProfile, "")

	return openManager(t, filepath.Join(t.TempDir(), "profiles"))
}

func openManager(t *testing.T, dir string) (*session.ProfileManager, *bytes.Buffer) {
	t.Helper()

	manager, err := session.NewProfileManager(dir)
	if err != nil {
		t.Fatalf("could not create profile manager: %v", err)
	}
	warnings := &bytes.Buffer{}
	manager.Warnings = warnings
	return manager, warnings
}

func reopen(t *testing.T, manager *session.ProfileManager) (*session.ProfileManager, *bytes.Buffer) {
	t.Helper()
	return openManager(t, filepath.Dir(manager.ConfigurationFile))
}

func readConfig(t *testing.T, manager *session.ProfileManager) string {
	t.Helper()

	data, err := os.ReadFile(manager.ConfigurationFile)
	if err != nil {
		t.Fatalf("could not read config file: %v", err)
	}
	return string(data)
}

func writeConfig(t *testing.T, config string) *session.ProfileManager {
	t.Helper()
	t.Setenv(session.EnvSpaceliftProfile, "")

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, session.ConfigFileName), []byte(config), 0o600); err != nil {
		t.Fatalf("could not write config file: %v", err)
	}
	manager, _ := openManager(t, dir)
	return manager
}

func apiTokenCredentials(store session.CredentialStore, token string) *session.StoredCredentials {
	return &session.StoredCredentials{
		Type:            session.CredentialsTypeAPIToken,
		Endpoint:        keyringEndpoint,
		AccessToken:     token,
		CredentialStore: store,
	}
}

func keyringEntry(account string) (string, error) {
	return keyring.Get(keyringService, account)
}

func TestKeyringProfileKeepsTheSecretOutOfTheConfigFile(t *testing.T) {
	for _, test := range []struct {
		name        string
		credentials *session.StoredCredentials
		secret      string
		kept        string
	}{
		{
			name:        "API token",
			credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
			secret:      sampleAPIToken,
		},
		{
			name: "GitHub token",
			credentials: &session.StoredCredentials{
				Type: session.CredentialsTypeGitHubToken, Endpoint: keyringEndpoint,
				AccessToken: "github-secret", CredentialStore: session.CredentialStoreKeyring,
			},
			secret: "github-secret",
		},
		{
			name: "API key",
			credentials: &session.StoredCredentials{
				Type: session.CredentialsTypeAPIKey, Endpoint: keyringEndpoint,
				KeyID: "the-key-id", KeySecret: "key-secret", CredentialStore: session.CredentialStoreKeyring,
			},
			secret: "key-secret",
			kept:   `"key_id": "the-key-id"`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			g := gomega.NewWithT(t)
			useKeyring(t)
			manager, _ := newKeyringManager(t)

			g.Expect(manager.Create(&session.Profile{Alias: "work", Credentials: test.credentials})).To(gomega.Succeed())

			config := readConfig(t, manager)
			g.Expect(config).NotTo(gomega.ContainSubstring(test.secret))
			g.Expect(config).To(gomega.ContainSubstring(`"credential_store": "keyring"`))
			g.Expect(config).To(gomega.ContainSubstring(test.kept))

			g.Expect(keyringEntry(keyringAccount)).To(gomega.Equal(test.secret))
		})
	}
}

func TestKeyringProfileBuildsASession(t *testing.T) {
	g := gomega.NewWithT(t)
	useKeyring(t)
	manager, _ := newKeyringManager(t)
	g.Expect(manager.Create(&session.Profile{
		Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
	})).To(gomega.Succeed())

	manager, _ = reopen(t, manager)
	profile := manager.Current()
	g.Expect(profile).NotTo(gomega.BeNil())

	sess, err := profile.Credentials.Session(context.Background(), http.DefaultClient)
	g.Expect(err).NotTo(gomega.HaveOccurred())
	assertBearerToken(t, sess, sampleAPIToken)

	g.Expect(profile.Credentials.AccessToken).To(gomega.BeEmpty(), "building a session must not leave the secret on the loaded profile")
}

func TestKeyringProfileSurvivesAMetadataOnlyRewrite(t *testing.T) {
	g := gomega.NewWithT(t)
	useKeyring(t)
	manager, _ := newKeyringManager(t)
	g.Expect(manager.Create(&session.Profile{
		Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
	})).To(gomega.Succeed())

	manager, warnings := reopen(t, manager)
	profile, err := manager.Get("work")
	g.Expect(err).NotTo(gomega.HaveOccurred())
	proxyAuth := &session.ProxyAuthConfig{Command: []string{"/usr/local/bin/proxy-auth"}}
	profile.Credentials.ProxyAuth = proxyAuth
	g.Expect(manager.Create(profile)).To(gomega.Succeed())
	g.Expect(manager.Select("work")).To(gomega.Succeed())

	manager, _ = reopen(t, manager)
	g.Expect(manager.Current().Credentials.ProxyAuth).To(gomega.Equal(proxyAuth))
	g.Expect(manager.Current().Credentials.Store()).To(gomega.Equal(session.CredentialStoreKeyring))
	g.Expect(keyringEntry(keyringAccount)).To(gomega.Equal(sampleAPIToken))
	g.Expect(warnings.String()).To(gomega.BeEmpty())
}

func TestDeleteRemovesTheKeyringEntry(t *testing.T) {
	g := gomega.NewWithT(t)
	useKeyring(t)
	manager, _ := newKeyringManager(t)
	g.Expect(manager.Create(&session.Profile{
		Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
	})).To(gomega.Succeed())

	manager, warnings := reopen(t, manager)
	g.Expect(manager.Delete("work")).To(gomega.Succeed())

	_, err := keyringEntry(keyringAccount)
	g.Expect(err).To(gomega.MatchError(keyring.ErrNotFound))
	g.Expect(readConfig(t, manager)).NotTo(gomega.ContainSubstring(`"alias": "work"`))
	g.Expect(warnings.String()).To(gomega.BeEmpty())
}

func TestDeleteSucceedsAndWarnsWhenTheKeyringIsUnavailable(t *testing.T) {
	g := gomega.NewWithT(t)
	useKeyring(t)
	manager, _ := newKeyringManager(t)
	g.Expect(manager.Create(&session.Profile{
		Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
	})).To(gomega.Succeed())

	manager, warnings := reopen(t, manager)
	breakKeyring(t, errors.New("no secret service"))
	g.Expect(manager.Delete("work")).To(gomega.Succeed())

	g.Expect(readConfig(t, manager)).NotTo(gomega.ContainSubstring(`"alias": "work"`))
	g.Expect(warnings.String()).To(gomega.SatisfyAll(
		gomega.ContainSubstring("no secret service"),
		gomega.ContainSubstring(`service "spacectl"`),
		gomega.ContainSubstring(`account "`+keyringAccount+`"`),
	))
}

func TestMovingAProfileBackToFile(t *testing.T) {
	t.Run("writes the secret to the config file and removes the entry", func(t *testing.T) {
		g := gomega.NewWithT(t)
		useKeyring(t)
		manager, _ := newKeyringManager(t)
		g.Expect(manager.Create(&session.Profile{
			Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
		})).To(gomega.Succeed())

		manager, warnings := reopen(t, manager)
		g.Expect(manager.Create(&session.Profile{
			Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreFile, sampleAPIToken),
		})).To(gomega.Succeed())

		config := readConfig(t, manager)
		g.Expect(config).To(gomega.ContainSubstring(sampleAPIToken))
		g.Expect(config).NotTo(gomega.ContainSubstring("credential_store"))
		_, err := keyringEntry(keyringAccount)
		g.Expect(err).To(gomega.MatchError(keyring.ErrNotFound))
		g.Expect(warnings.String()).To(gomega.BeEmpty())
	})

	t.Run("is refused without the secret in hand, so the only copy is not deleted", func(t *testing.T) {
		g := gomega.NewWithT(t)
		useKeyring(t)
		manager, _ := newKeyringManager(t)
		g.Expect(manager.Create(&session.Profile{
			Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
		})).To(gomega.Succeed())

		manager, _ = reopen(t, manager)
		before := readConfig(t, manager)
		profile, err := manager.Get("work")
		g.Expect(err).NotTo(gomega.HaveOccurred())
		profile.Credentials.CredentialStore = session.CredentialStoreFile

		g.Expect(manager.Create(profile)).To(gomega.MatchError(gomega.ContainSubstring("spacectl profile login --credential-store file work")))

		g.Expect(readConfig(t, manager)).To(gomega.Equal(before))
		g.Expect(keyringEntry(keyringAccount)).To(gomega.Equal(sampleAPIToken))
	})
}

func TestReLoginToAnotherHostRemovesTheOldEntry(t *testing.T) {
	g := gomega.NewWithT(t)
	useKeyring(t)
	manager, _ := newKeyringManager(t)
	g.Expect(manager.Create(&session.Profile{
		Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
	})).To(gomega.Succeed())

	moved := apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken)
	moved.Endpoint = "https://other.app.spacelift.io"
	g.Expect(manager.Create(&session.Profile{Alias: "work", Credentials: moved})).To(gomega.Succeed())

	g.Expect(keyringEntry("other.app.spacelift.io/work")).To(gomega.Equal(sampleAPIToken))
	_, err := keyringEntry(keyringAccount)
	g.Expect(err).To(gomega.MatchError(keyring.ErrNotFound))
}

func TestCreateFailsWithoutWritingPlainTextWhenTheKeyringRefuses(t *testing.T) {
	for _, test := range []struct {
		name       string
		keyringErr error
		wantErr    string
	}{
		{name: "keyring unavailable", keyringErr: errors.New("no secret service"), wantErr: "no secret service"},
		{name: "secret too large", keyringErr: keyring.ErrSetDataTooBig, wantErr: "too large"},
	} {
		t.Run(test.name, func(t *testing.T) {
			g := gomega.NewWithT(t)
			manager, _ := newKeyringManager(t)
			g.Expect(manager.Create(&session.Profile{
				Alias: "other", Credentials: apiTokenCredentials(session.CredentialStoreFile, aliasToken("other")),
			})).To(gomega.Succeed())
			before := readConfig(t, manager)
			breakKeyring(t, test.keyringErr)

			err := manager.Create(&session.Profile{
				Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
			})

			g.Expect(err).To(gomega.MatchError(gomega.SatisfyAll(
				gomega.ContainSubstring(test.wantErr),
				gomega.ContainSubstring("--credential-store file"),
			)))
			g.Expect(readConfig(t, manager)).To(gomega.Equal(before))
			g.Expect(manager.Current().Alias).To(gomega.Equal("other"))
		})
	}
}

func TestCreateWhenTheConfigFileCannotBeWritten(t *testing.T) {
	// A directory in place of the config file makes every write fail.
	breakConfigFile := func(t *testing.T, manager *session.ProfileManager) {
		t.Helper()
		manager.ConfigurationFile = filepath.Join(filepath.Dir(manager.ConfigurationFile), "unwritable")
		if err := os.Mkdir(manager.ConfigurationFile, 0o700); err != nil {
			t.Fatalf("could not create directory: %v", err)
		}
	}

	t.Run("removes the entry of a profile that was not in the keyring before", func(t *testing.T) {
		g := gomega.NewWithT(t)
		useKeyring(t)
		manager, _ := newKeyringManager(t)
		g.Expect(manager.Create(&session.Profile{
			Alias: "other", Credentials: apiTokenCredentials(session.CredentialStoreFile, aliasToken("other")),
		})).To(gomega.Succeed())
		breakConfigFile(t, manager)

		err := manager.Create(&session.Profile{
			Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
		})

		g.Expect(err).To(gomega.HaveOccurred())
		_, err = keyringEntry(keyringAccount)
		g.Expect(err).To(gomega.MatchError(keyring.ErrNotFound))
		g.Expect(manager.GetAll()).To(gomega.HaveLen(1))
		g.Expect(manager.Current().Alias).To(gomega.Equal("other"))
	})

	t.Run("keeps the new secret of a profile that was already in the keyring", func(t *testing.T) {
		g := gomega.NewWithT(t)
		useKeyring(t)
		manager, _ := newKeyringManager(t)
		g.Expect(manager.Create(&session.Profile{
			Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
		})).To(gomega.Succeed())
		breakConfigFile(t, manager)

		renewed := aliasToken("renewed")
		err := manager.Create(&session.Profile{
			Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, renewed),
		})

		g.Expect(err).To(gomega.HaveOccurred())
		g.Expect(keyringEntry(keyringAccount)).To(gomega.Equal(renewed))
	})
}

func TestSessionFromAKeyringProfileWhoseSecretIsMissing(t *testing.T) {
	create := func(t *testing.T) *session.ProfileManager {
		t.Helper()
		useKeyring(t)
		manager, _ := newKeyringManager(t)
		if err := manager.Create(&session.Profile{
			Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
		}); err != nil {
			t.Fatalf("could not create profile: %v", err)
		}
		manager, _ = reopen(t, manager)
		return manager
	}

	t.Run("entry deleted", func(t *testing.T) {
		g := gomega.NewWithT(t)
		manager := create(t)
		g.Expect(keyring.Delete(keyringService, keyringAccount)).To(gomega.Succeed())

		_, err := manager.Current().Credentials.Session(context.Background(), http.DefaultClient)

		g.Expect(err).To(gomega.MatchError(gomega.SatisfyAll(
			gomega.ContainSubstring("spacectl profile login work"),
			gomega.ContainSubstring(keyringAccount),
		)))
	})

	t.Run("keyring unavailable", func(t *testing.T) {
		g := gomega.NewWithT(t)
		manager := create(t)
		breakKeyring(t, errors.New("no secret service"))

		_, err := manager.Current().Credentials.Session(context.Background(), http.DefaultClient)

		g.Expect(err).To(gomega.MatchError(gomega.SatisfyAll(
			gomega.ContainSubstring("no secret service"),
			gomega.ContainSubstring("spacectl profile login"),
		)))
	})
}

func TestSessionFromHandBuiltKeyringCredentials(t *testing.T) {
	t.Run("uses a secret that is in memory", func(t *testing.T) {
		g := gomega.NewWithT(t)
		breakKeyring(t, errors.New("keyring must not be used"))

		sess, err := apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken).Session(context.Background(), http.DefaultClient)

		g.Expect(err).NotTo(gomega.HaveOccurred())
		assertBearerToken(t, sess, sampleAPIToken)
	})

	t.Run("fails without one", func(t *testing.T) {
		g := gomega.NewWithT(t)
		useKeyring(t)

		_, err := apiTokenCredentials(session.CredentialStoreKeyring, "").Session(context.Background(), http.DefaultClient)

		g.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("keyring credential store")))
	})
}

// TestMetadataReadersNeverUseTheKeyring covers everything that reads a profile without needing
// its secret, such as `profile list` and the proxy authentication setup that runs on every
// invocation. None of it may depend on the keyring being reachable.
func TestMetadataReadersNeverUseTheKeyring(t *testing.T) {
	g := gomega.NewWithT(t)
	useKeyring(t)
	manager, _ := newKeyringManager(t)
	for _, alias := range []string{"work", "other"} {
		credentials := apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken)
		credentials.ProxyAuth = &session.ProxyAuthConfig{Command: []string{"/usr/local/bin/proxy-auth"}}
		g.Expect(manager.Create(&session.Profile{Alias: alias, Credentials: credentials})).To(gomega.Succeed())
	}
	breakKeyring(t, errors.New("keyring must not be used"))

	manager, warnings := reopen(t, manager)

	profile, err := manager.Get("work")
	g.Expect(err).NotTo(gomega.HaveOccurred())
	g.Expect(profile.Credentials.Endpoint).To(gomega.Equal(keyringEndpoint))
	g.Expect(profile.Credentials.Store()).To(gomega.Equal(session.CredentialStoreKeyring))
	g.Expect(profile.Credentials.ProxyAuth.Command).To(gomega.Equal([]string{"/usr/local/bin/proxy-auth"}))

	g.Expect(manager.GetAll()).To(gomega.HaveLen(2))
	g.Expect(manager.Select("work")).To(gomega.Succeed())
	g.Expect(manager.Current().Alias).To(gomega.Equal("work"))
	current, err := manager.CurrentValidated()
	g.Expect(err).NotTo(gomega.HaveOccurred())
	g.Expect(current.Alias).To(gomega.Equal("work"))
	g.Expect(manager.ResolveCredentialStore("work", "")).To(gomega.Equal(session.CredentialStoreKeyring))
	g.Expect(warnings.String()).To(gomega.BeEmpty())

	_, err = current.Credentials.Session(context.Background(), http.DefaultClient)
	g.Expect(err).To(gomega.MatchError(gomega.ContainSubstring("keyring must not be used")), "the keyring mock is not in the way of Session")
}

func TestStoredCredentialsNeverEncodeTheSecretOfANonFileStore(t *testing.T) {
	for _, store := range []session.CredentialStore{session.CredentialStoreKeyring, "device"} {
		for _, credentialsType := range []session.CredentialsType{
			session.CredentialsTypeAPIKey, session.CredentialsTypeGitHubToken, session.CredentialsTypeAPIToken,
		} {
			t.Run(string(store)+"/"+credentialsType.String(), func(t *testing.T) {
				g := gomega.NewWithT(t)

				encoded, err := json.Marshal(map[string]any{
					"pointer": &session.Profile{Alias: "work", Credentials: &session.StoredCredentials{
						Type: credentialsType, Endpoint: keyringEndpoint, CredentialStore: store,
						AccessToken: "access-secret", KeyID: "the-key-id", KeySecret: "key-secret",
					}},
					"value": session.StoredCredentials{
						Type: credentialsType, Endpoint: keyringEndpoint, CredentialStore: store,
						AccessToken: "access-secret", KeyID: "the-key-id", KeySecret: "key-secret",
					},
				})

				g.Expect(err).NotTo(gomega.HaveOccurred())
				g.Expect(string(encoded)).NotTo(gomega.ContainSubstring("access-secret"))
				g.Expect(string(encoded)).NotTo(gomega.ContainSubstring("key-secret"))
				g.Expect(string(encoded)).To(gomega.ContainSubstring(`"credential_store":"` + string(store) + `"`))
				g.Expect(string(encoded)).To(gomega.ContainSubstring(`"key_id":"the-key-id"`))
			})
		}
	}
}

// legacyConfig is a config file as spacectl wrote it before credential stores existed.
const legacyConfig = `{
  "currentProfileAlias": "work",
  "profiles": {
    "key": {
      "alias": "key",
      "credentials": {
        "type": 1,
        "endpoint": "https://unicorn.app.spacelift.io",
        "key_id": "the-key-id",
        "key_secret": "key-secret"
      }
    },
    "work": {
      "alias": "work",
      "credentials": {
        "type": 3,
        "endpoint": "https://unicorn.app.spacelift.io",
        "access_token": "access-secret",
        "proxy_auth": {
          "token_file": "/tmp/proxy-token"
        }
      }
    }
  }
}
`

func TestConfigWithoutCredentialStoresIsRewrittenUnchanged(t *testing.T) {
	g := gomega.NewWithT(t)
	breakKeyring(t, errors.New("keyring must not be used"))
	manager := writeConfig(t, legacyConfig)

	profile, err := manager.Get("key")
	g.Expect(err).NotTo(gomega.HaveOccurred())
	g.Expect(profile.Credentials.KeySecret).To(gomega.Equal("key-secret"))
	g.Expect(profile.Credentials.Store()).To(gomega.Equal(session.CredentialStoreFile))

	g.Expect(manager.Create(profile)).To(gomega.Succeed())
	g.Expect(manager.Select("work")).To(gomega.Succeed())

	g.Expect(readConfig(t, manager)).To(gomega.Equal(legacyConfig))
}

func TestDefaultCredentialStoreSurvivesARewrite(t *testing.T) {
	g := gomega.NewWithT(t)
	manager := writeConfig(t, `{"defaultCredentialStore": "keyring", "currentProfileAlias": "work", "profiles": {
		"work": {"alias": "work", "credentials": {"type": 3, "endpoint": "https://unicorn.app.spacelift.io", "access_token": "access-secret"}},
		"other": {"alias": "other", "credentials": {"type": 3, "endpoint": "https://unicorn.app.spacelift.io", "access_token": "access-secret"}}
	}}`)

	g.Expect(manager.Select("other")).To(gomega.Succeed())

	g.Expect(readConfig(t, manager)).To(gomega.ContainSubstring(`"defaultCredentialStore": "keyring"`))
}

func TestResolveCredentialStore(t *testing.T) {
	const profiles = `"profiles": {
		"plain": {"alias": "plain", "credentials": {"type": 3, "endpoint": "https://unicorn.app.spacelift.io", "access_token": "access-secret"}},
		"sealed": {"alias": "sealed", "credentials": {"type": 3, "endpoint": "https://unicorn.app.spacelift.io", "credential_store": "keyring"}},
		"newer": {"alias": "newer", "credentials": {"type": 3, "endpoint": "https://unicorn.app.spacelift.io", "credential_store": "device"}}
	}`

	for _, test := range []struct {
		name         string
		defaultStore string
		alias        string
		requested    session.CredentialStore
		want         session.CredentialStore
		wantErr      string
	}{
		{name: "nothing set means file", alias: "new", want: session.CredentialStoreFile},
		{name: "the config default applies to a new profile", defaultStore: "keyring", alias: "new", want: session.CredentialStoreKeyring},
		{name: "an existing file profile wins over the config default", defaultStore: "keyring", alias: "plain", want: session.CredentialStoreFile},
		{name: "an existing keyring profile stays in the keyring", alias: "sealed", want: session.CredentialStoreKeyring},
		{name: "the requested store wins over the profile", alias: "sealed", requested: session.CredentialStoreFile, want: session.CredentialStoreFile},
		{name: "the requested store wins over the config default", defaultStore: "file", alias: "new", requested: session.CredentialStoreKeyring, want: session.CredentialStoreKeyring},
		{name: "an unknown requested store is an error", alias: "new", requested: "vault", wantErr: `unknown credential store "vault" (supported: file, keyring)`},
		{name: "an unknown config default is an error for a new profile", defaultStore: "vault", alias: "new", wantErr: "defaultCredentialStore"},
		{name: "an unknown config default is not consulted for an existing profile", defaultStore: "vault", alias: "plain", want: session.CredentialStoreFile},
		{name: "an unknown config default is not consulted when a store is requested", defaultStore: "vault", alias: "new", requested: session.CredentialStoreKeyring, want: session.CredentialStoreKeyring},
		{name: "an unknown store on the profile is an error", alias: "newer", wantErr: "profile 'newer'"},
		{name: "the requested store wins over an unknown store on the profile", alias: "newer", requested: session.CredentialStoreKeyring, want: session.CredentialStoreKeyring},
	} {
		t.Run(test.name, func(t *testing.T) {
			g := gomega.NewWithT(t)
			breakKeyring(t, errors.New("keyring must not be used"))
			config := "{" + profiles + "}"
			if test.defaultStore != "" {
				config = `{"defaultCredentialStore": "` + test.defaultStore + `", ` + profiles + "}"
			}
			manager := writeConfig(t, config)

			store, err := manager.ResolveCredentialStore(test.alias, test.requested)

			if test.wantErr != "" {
				g.Expect(err).To(gomega.MatchError(gomega.ContainSubstring(test.wantErr)))
				return
			}
			g.Expect(err).NotTo(gomega.HaveOccurred())
			g.Expect(store).To(gomega.Equal(test.want))
		})
	}
}

func TestProbeCredentialStore(t *testing.T) {
	t.Run("a reachable keyring passes, with or without an entry", func(t *testing.T) {
		g := gomega.NewWithT(t)
		useKeyring(t)
		manager, _ := newKeyringManager(t)

		g.Expect(manager.ProbeCredentialStore("work", session.CredentialStoreKeyring)).To(gomega.Succeed())

		g.Expect(manager.Create(&session.Profile{
			Alias: "work", Credentials: apiTokenCredentials(session.CredentialStoreKeyring, sampleAPIToken),
		})).To(gomega.Succeed())
		g.Expect(manager.ProbeCredentialStore("work", session.CredentialStoreKeyring)).To(gomega.Succeed())
	})

	t.Run("an unreachable keyring fails and names the alternative", func(t *testing.T) {
		g := gomega.NewWithT(t)
		breakKeyring(t, errors.New("no secret service"))
		manager, _ := newKeyringManager(t)

		g.Expect(manager.ProbeCredentialStore("work", session.CredentialStoreKeyring)).To(gomega.MatchError(gomega.SatisfyAll(
			gomega.ContainSubstring("no secret service"),
			gomega.ContainSubstring("--credential-store file"),
		)))
	})

	t.Run("the file store never uses the keyring", func(t *testing.T) {
		g := gomega.NewWithT(t)
		breakKeyring(t, errors.New("keyring must not be used"))
		manager, _ := newKeyringManager(t)

		g.Expect(manager.ProbeCredentialStore("work", session.CredentialStoreFile)).To(gomega.Succeed())
	})
}

// TestProfileFromANewerCredentialStore covers a config file that names a store this version
// does not know. Only what needs that profile's secret may fail.
func TestProfileFromANewerCredentialStore(t *testing.T) {
	g := gomega.NewWithT(t)
	useKeyring(t)
	manager := writeConfig(t, `{"currentProfileAlias": "newer", "profiles": {
		"newer": {"alias": "newer", "credentials": {"type": 3, "endpoint": "https://unicorn.app.spacelift.io", "credential_store": "device"}},
		"plain": {"alias": "plain", "credentials": {"type": 3, "endpoint": "https://unicorn.app.spacelift.io", "access_token": "`+sampleAPIToken+`"}}
	}}`)
	warnings := &bytes.Buffer{}
	manager.Warnings = warnings

	g.Expect(manager.Current().Credentials.Store()).To(gomega.Equal(session.CredentialStore("device")))

	_, err := manager.Current().Credentials.Session(context.Background(), http.DefaultClient)
	g.Expect(err).To(gomega.MatchError(gomega.ContainSubstring(`unknown credential store "device"`)))

	plain, err := manager.Get("plain")
	g.Expect(err).NotTo(gomega.HaveOccurred())
	sess, err := plain.Credentials.Session(context.Background(), http.DefaultClient)
	g.Expect(err).NotTo(gomega.HaveOccurred())
	assertBearerToken(t, sess, sampleAPIToken)

	g.Expect(manager.Select("plain")).To(gomega.Succeed())
	g.Expect(readConfig(t, manager)).To(gomega.ContainSubstring(`"credential_store": "device"`))

	g.Expect(manager.Delete("newer")).To(gomega.Succeed())
	g.Expect(readConfig(t, manager)).NotTo(gomega.ContainSubstring(`"alias": "newer"`))
	g.Expect(warnings.String()).To(gomega.ContainSubstring(`unknown credential store "device"`))
}

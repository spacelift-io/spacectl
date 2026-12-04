package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/onsi/gomega"
	"github.com/zalando/go-keyring"

	"github.com/spacelift-io/spacectl/client/session"
)

const (
	keyringEndpoint = "https://Unicorn.app.spacelift.io:8443/"
)

func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

func useKeyring(t *testing.T) {
	t.Helper()
	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
}

func breakKeyring(t *testing.T, err error) {
	t.Helper()
	keyring.MockInitWithError(err)
	t.Cleanup(keyring.MockInit)
}

func apiTokenCredentials(store session.CredentialStore, token string) *session.StoredCredentials {
	return &session.StoredCredentials{
		Type:            session.CredentialsTypeAPIToken,
		Endpoint:        keyringEndpoint,
		AccessToken:     token,
		CredentialStore: store,
	}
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

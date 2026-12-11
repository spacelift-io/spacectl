package profile

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/spacelift-io/spacectl/client/session"
)

func TestLogoutEndsSession(t *testing.T) {
	apiToken := session.StoredCredentials{Type: session.CredentialsTypeAPIToken, AccessToken: sampleAPIToken}
	apiKey := session.StoredCredentials{Type: session.CredentialsTypeAPIKey, KeyID: "key-id", KeySecret: "key-secret"}

	for _, test := range []struct {
		name        string
		credentials session.StoredCredentials
		response    string
		serverDown  bool
		wantLogout  string
	}{
		{
			name:        "API token",
			credentials: apiToken,
			response:    `{"data":{"logout":{"id":"session-id"}}}`,
			wantLogout:  "Bearer " + sampleAPIToken,
		},
		{
			name:        "expired API token",
			credentials: apiToken,
			response:    `{"errors":[{"message":"unauthorized"}]}`,
			wantLogout:  "Bearer " + sampleAPIToken,
		},
		{
			name:        "unreachable server",
			credentials: apiToken,
			serverDown:  true,
		},
		{
			name:        "API key",
			credentials: apiKey,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var logout string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if strings.Contains(string(body), "logout") {
					logout = r.Header.Get("Authorization")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, test.response)
			}))
			defer server.Close()
			if test.serverDown {
				server.Close()
			}

			newConfigDir(t, "target")
			newManager(t)
			t.Cleanup(func() { profileAlias = "" })

			test.credentials.Endpoint = server.URL
			require.NoError(t, manager.Create(&session.Profile{Alias: "target", Credentials: &test.credentials}))

			require.NoError(t, newProfileCommand().Run(context.Background(), []string{"profile", "logout", "target"}))
			require.Equal(t, test.wantLogout, logout)

			reloaded, err := session.UserProfileManager()
			require.NoError(t, err)
			require.Empty(t, reloaded.GetAll())
		})
	}
}

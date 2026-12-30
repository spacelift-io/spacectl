package policy

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/spacelift-io/spacectl/client/session"
	"github.com/spacelift-io/spacectl/internal/cmd"
	"github.com/spacelift-io/spacectl/internal/cmd/authenticated"
)

func TestListPoliciesSendsOrderWithEveryPage(t *testing.T) {
	var orders []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string `json:"query"`
			Variables struct {
				Input struct {
					OrderBy json.RawMessage `json:"orderBy"`
				} `json:"input"`
			} `json:"variables"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		if !strings.Contains(body.Query, "searchPolicies") {
			_, _ = io.WriteString(w, `{"data":{}}`)
			return
		}
		orders = append(orders, string(body.Variables.Input.OrderBy))

		// Report a second page on the first request only.
		_, _ = io.WriteString(w, fmt.Sprintf(
			`{"data":{"searchPolicies":{"edges":[{"node":{"id":"a","name":"a"}}],"pageInfo":{"endCursor":"next","hasNextPage":%t}}}}`,
			len(orders) == 1,
		))
	}))
	defer server.Close()

	claims, err := json.Marshal(map[string]any{"aud": []string{server.URL}, "exp": time.Now().Add(time.Hour).Unix()})
	require.NoError(t, err)
	encode := base64.RawURLEncoding.EncodeToString

	t.Setenv(session.EnvSpaceliftConfigDirectory, t.TempDir())
	t.Setenv(session.EnvSpaceliftAPIPreferredMethod, "")
	t.Setenv(session.EnvSpaceliftAPIToken, encode([]byte(`{"alg":"HS256","typ":"JWT"}`))+"."+encode(claims)+".c2ln")
	_, err = authenticated.Ensure(t.Context(), nil)
	require.NoError(t, err)

	app := &cli.Command{
		Flags:  []cli.Flag{cmd.FlagOutputFormat},
		Action: (&listCommand{}).list,
	}
	require.NoError(t, app.Run(t.Context(), []string{"list"}))

	want := `{"field":"name","direction":"ASC"}`
	require.Len(t, orders, 2)
	assert.JSONEq(t, want, orders[0])
	assert.JSONEq(t, want, orders[1])
}

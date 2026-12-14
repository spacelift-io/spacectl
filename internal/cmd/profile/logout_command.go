package profile

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/spacelift-io/spacectl/client"
	"github.com/spacelift-io/spacectl/client/session"
)

func logoutCommand() *cli.Command {
	return &cli.Command{
		Name:      "logout",
		Usage:     "Remove Spacelift credentials for an existing profile",
		ArgsUsage: "<account-alias>",
		Before: func(ctx context.Context, cliCmd *cli.Command) (context.Context, error) {
			_, err := setGlobalProfileAlias(cliCmd)
			return ctx, err
		},
		Action: func(ctx context.Context, _ *cli.Command) error {
			if profile, _ := manager.Get(profileAlias); profile != nil {
				if err := endSession(ctx, profile.Credentials); err != nil {
					fmt.Printf("WARNING: could not end the Spacelift session, its token stays valid until it expires: %v\n", err)
				}
			}

			return manager.Delete(profileAlias)
		},
	}
}

// endSession logs a stored API token out of Spacelift. API keys and GitHub
// tokens are exchanged for a new session on every run, so they have none to end.
func endSession(ctx context.Context, creds *session.StoredCredentials) error {
	if creds == nil || creds.Type != session.CredentialsTypeAPIToken {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	httpClient, err := client.NewHTTPClientWithProxyAuth(creds.ProxyAuth, manager.ConfigurationFile, creds.Endpoint)
	if err != nil {
		return err
	}

	sess, err := creds.Session(ctx, httpClient)
	if err != nil {
		return err
	}

	var mutation struct {
		Logout struct {
			ID string `graphql:"id"`
		} `graphql:"logout"`
	}

	err = client.New(httpClient, sess).Mutate(ctx, &mutation, nil)
	if err != nil && strings.Contains(err.Error(), "unauthorized") {
		// The token was already expired or revoked.
		return nil
	}

	return err
}

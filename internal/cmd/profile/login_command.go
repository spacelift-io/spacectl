package profile

import (
	"bufio"
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/manifoldco/promptui"
	"github.com/pkg/browser"
	"github.com/pkg/errors"
	"github.com/urfave/cli/v3"
	"golang.org/x/term"

	"github.com/spacelift-io/spacectl/browserauth"
	"github.com/spacelift-io/spacectl/client"
	"github.com/spacelift-io/spacectl/client/session"
)

func loginCommand() *cli.Command {
	return &cli.Command{
		Name:                      "login",
		Usage:                     "Create a profile for a Spacelift account",
		Before:                    getAliasWithAPITokenProfile,
		ArgsUsage:                 "<account-alias>",
		Action:                    loginAction,
		DisableSliceFlagSeparator: true,
		Flags: []cli.Flag{
			flagMethod,
			flagBindHost,
			flagBindPort,
			flagEndpoint,
			flagNoBrowser,
			flagCredentialStore,
		},
		MutuallyExclusiveFlags: []cli.MutuallyExclusiveFlags{
			{
				Flags: [][]cli.Flag{
					{flagProxyAuthCommand},
					{flagProxyAuthTokenFile},
				},
			},
		},
	}
}

func loginAction(ctx context.Context, cliCmd *cli.Command) error {
	defer printEnvWarning()

	var (
		storedCredentials session.StoredCredentials
		configFile        string
	)

	// Both checks run before any prompt or browser round trip, so that a login the credential
	// store would reject fails before the user authenticates.
	credentialStore, err := manager.ResolveCredentialStore(profileAlias, session.CredentialStore(cliCmd.String(flagCredentialStore.Name)))
	if err != nil {
		return err
	}
	if err := manager.ProbeCredentialStore(profileAlias, credentialStore); err != nil {
		return err
	}
	storedCredentials.CredentialStore = credentialStore

	if proxyAuthTokenFile := cliCmd.String(flagProxyAuthTokenFile.Name); cliCmd.IsSet(flagProxyAuthTokenFile.Name) {
		storedCredentials.ProxyAuth = &session.ProxyAuthConfig{TokenFile: proxyAuthTokenFile}
	} else if proxyAuthCommand := cliCmd.StringSlice(flagProxyAuthCommand.Name); len(proxyAuthCommand) > 0 {
		storedCredentials.ProxyAuth = &session.ProxyAuthConfig{Command: proxyAuthCommand}
	} else if existing, _ := manager.Get(profileAlias); existing != nil && existing.Credentials != nil {
		storedCredentials.ProxyAuth = existing.Credentials.ProxyAuth
		configFile = manager.ConfigurationFile
	}

	// Let's try to re-authenticate user.
	if apiTokenProfile != nil {
		storedCredentials.Endpoint = apiTokenProfile.Credentials.Endpoint
		storedCredentials.Type = apiTokenProfile.Credentials.Type

		return loginUsingWebBrowser(ctx, cliCmd, &storedCredentials)
	}

	reader := bufio.NewReader(os.Stdin)

	endpoint, err := readEndpoint(cliCmd, reader)
	if err != nil {
		return err
	}
	storedCredentials.Endpoint = endpoint

	credentialsType, err := getCredentialsType(cliCmd)
	if err != nil {
		return err
	}
	storedCredentials.Type = credentialsType

	switch storedCredentials.Type {
	case session.CredentialsTypeAPIKey:
		if err := loginUsingAPIKey(reader, &storedCredentials); err != nil {
			return err
		}
	case session.CredentialsTypeGitHubToken:
		if err := loginUsingGitHubAccessToken(&storedCredentials); err != nil {
			return err
		}
	case session.CredentialsTypeAPIToken:
		return loginUsingWebBrowser(ctx, cliCmd, &storedCredentials)
	default:
		return fmt.Errorf("invalid selection (%s), please try again", storedCredentials.Type)
	}

	// Check if the credentials are valid before we try persisting them.
	httpClient, err := client.NewHTTPClientWithProxyAuth(storedCredentials.ProxyAuth, configFile, storedCredentials.Endpoint)
	if err != nil {
		return err
	}
	if _, err := storedCredentials.Session(ctx, httpClient); err != nil {
		return fmt.Errorf("credentials look invalid: %w", err)
	}

	return persistAccessCredentials(&storedCredentials)
}

func getCredentialsType(cliCmd *cli.Command) (session.CredentialsType, error) {
	if cliCmd.IsSet(flagMethod.Name) {
		got := methodToCredentialsType[cliCmd.String(flagMethod.Name)]
		return got, nil
	}

	prompt := promptui.Select{
		Label: "Select authentication flow:",
		Items: []string{"API key", "GitHub access token", "Login with a web browser"},
		Size:  3,
	}
	result, _, err := prompt.Run()
	if err != nil {
		return 0, err
	}

	return session.CredentialsType(result + 1), nil
}

func readEndpoint(cliCmd *cli.Command, reader *bufio.Reader) (string, error) {
	var endpoint string
	if cliCmd.IsSet(flagEndpoint.Name) {
		endpoint = cliCmd.String(flagEndpoint.Name)
	} else {
		fmt.Print("Enter Spacelift endpoint (eg. https://unicorn.app.spacelift.io/): ")

		var err error
		endpoint, err = reader.ReadString('\n')
		if err != nil {
			return "", fmt.Errorf("could not read Spacelift endpoint: %w", err)
		}

		endpoint = strings.TrimSpace(endpoint)
		if endpoint == "" {
			return "", errors.New("Spacelift endpoint cannot be empty")
		}
	}

	url, err := url.ParseRequestURI(endpoint)
	if err != nil {
		return "", fmt.Errorf("invalid Spacelift endpoint: %w", err)
	}
	if url.Scheme == "" || url.Host == "" {
		return "", fmt.Errorf("scheme and host must be valid: parsed scheme %q and host %q", url.Scheme, url.Host)
	}

	return endpoint, nil
}

func loginUsingAPIKey(reader *bufio.Reader, creds *session.StoredCredentials) error {
	if keyID := os.Getenv(session.EnvSpaceliftAPIKeyID); keyID != "" {
		creds.KeyID = keyID
	} else {
		fmt.Print("Enter API key ID: ")
		keyID, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		creds.KeyID = strings.TrimSpace(keyID)
	}

	if keySecret := os.Getenv(session.EnvSpaceliftAPIKeySecret); keySecret != "" {
		creds.KeySecret = keySecret
	} else {
		fmt.Print("Enter API key secret: ")
		keySecret, err := term.ReadPassword(int(syscall.Stdin)) //nolint: unconvert
		if err != nil {
			return err
		}
		creds.KeySecret = strings.TrimSpace(string(keySecret))
		fmt.Println()
	}

	return nil
}

func loginUsingGitHubAccessToken(creds *session.StoredCredentials) error {
	if accessToken := os.Getenv(session.EnvSpaceliftAPIGitHubToken); accessToken != "" {
		creds.AccessToken = accessToken
	} else {
		fmt.Print("Enter GitHub access token: ")

		accessToken, err := term.ReadPassword(int(syscall.Stdin)) //nolint: unconvert
		if err != nil {
			return err
		}
		creds.AccessToken = strings.TrimSpace(string(accessToken))

		fmt.Println()
	}

	return nil
}

func loginUsingWebBrowser(ctx context.Context, _ *cli.Command, creds *session.StoredCredentials) error {
	// Begin the interactive browser auth flow
	handler, err := browserauth.BeginWithBindAddress(ctx, creds, bindHost, bindPort)
	if err != nil {
		return err
	}

	fmt.Printf("Waiting for login responses at %s:%d\n", handler.Host, handler.Port)
	fmt.Printf("\nOpening browser to %s\n\n", handler.AuthenticationURL)

	// Attempt to automatically open the URL in the user's browser
	if noBrowser {
		fmt.Printf("Please open the following URL in your browser to complete login:\n%s\n\n", handler.AuthenticationURL)
	} else if err := browser.OpenURL(handler.AuthenticationURL); err != nil {
		fmt.Printf("Failed to open the browser: %s\nPlease open the URL manually\n\n", err.Error())
	}

	fmt.Println("Waiting for login...")

	// Create a context that will timeout after 2 minutes while we wait for auth completion
	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	// Wait for the timeout or an auth callback
	if err := handler.Wait(waitCtx); err != nil {
		return err
	}

	// Save the shiny new token
	if err := persistAccessCredentials(creds); err != nil {
		return err
	}

	fmt.Println("Done!")

	return nil
}

func persistAccessCredentials(creds *session.StoredCredentials) error {
	// Fresh credentials may omit proxy authentication configuration. Preserve it
	// from this profile unless the login explicitly supplied a replacement.
	if creds.ProxyAuth == nil {
		if existing, _ := manager.Get(profileAlias); existing != nil && existing.Credentials != nil {
			creds.ProxyAuth = existing.Credentials.ProxyAuth
		}
	}

	if err := manager.Create(&session.Profile{
		Alias:       profileAlias,
		Credentials: creds,
	}); err != nil {
		return err
	}

	// Create leaves the stored selection alone when it is re-authenticating the profile
	// SPACELIFT_PROFILE names, so that a per-shell choice is never persisted. An alias typed
	// on the command line is a different thing entirely, and still selects.
	if aliasFromArgs && manager.Configuration.CurrentProfileAlias != profileAlias {
		return manager.Select(profileAlias)
	}

	return nil
}

func printEnvWarning() {
	override := os.Getenv(session.EnvSpaceliftProfile)

	// SPACELIFT_PROFILE selects a profile rather than supplying credentials, so it gets its own
	// warning - but only when it names a profile other than the one just logged into.
	if override != "" && override != profileAlias {
		fmt.Printf("WARNING: %s is set to '%s', and takes precedence over the profile selected by logging in.\n",
			session.EnvSpaceliftProfile, override)
	}

	envVars := checkEnvironmentVariables()
	if len(envVars) == 0 {
		return
	}

	fmt.Println("WARNING: The following Spacelift environment variables are set:")
	for _, envVar := range envVars {
		fmt.Printf("   - %s\n", envVar)
	}

	// Naming a profile skips the environment entirely, so the usual precedence advice would
	// be backwards here.
	if override != "" {
		fmt.Printf("\nThese are ignored while %s is set.\n", session.EnvSpaceliftProfile)
		return
	}

	fmt.Println("\nEnvironment variables take precedence over profile credentials.")
	fmt.Println("If these credentials are expired or invalid, commands will fail even after successful login.")
}

// checkEnvironmentVariables checks for Spacelift environment variables and returns a list of those that are set.
func checkEnvironmentVariables() []string {
	var envVars []string

	checkVars := []string{
		session.EnvSpaceliftAPIToken,
		session.EnvSpaceliftAPIKeyEndpoint,
		session.EnvSpaceliftAPIEndpoint,
		session.EnvSpaceliftAPIGitHubToken,
		session.EnvSpaceliftAPIKeyID,
		session.EnvSpaceliftAPIKeySecret,
	}

	for _, envVar := range checkVars {
		if value := os.Getenv(envVar); value != "" {
			envVars = append(envVars, envVar)
		}
	}

	return envVars
}

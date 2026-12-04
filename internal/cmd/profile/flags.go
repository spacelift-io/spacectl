package profile

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/spacelift-io/spacectl/client/session"
)

var bindHost string
var flagBindHost = &cli.StringFlag{
	Name:        "bind-host",
	Usage:       "[Optional] specify the host used for binding the server when logging in through a browser",
	Required:    false,
	Value:       "localhost",
	Destination: &bindHost,
	Sources:     cli.EnvVars("SPACECTL_BIND_HOST"),
}

var bindPort int
var flagBindPort = &cli.IntFlag{
	Name:        "bind",
	Usage:       "[Optional] specify the port used for binding the server when logging in through a browser",
	Required:    false,
	Value:       0,
	Destination: &bindPort,
	Sources:     cli.EnvVars("SPACECTL_BIND_PORT"),
}

const (
	methodBrowser = "browser"
	methodAPI     = "api"
	methodGithub  = "github"
)

var methodToCredentialsType = map[string]session.CredentialsType{
	methodGithub:  session.CredentialsTypeGitHubToken,
	methodAPI:     session.CredentialsTypeAPIKey,
	methodBrowser: session.CredentialsTypeAPIToken,
}

var flagMethod = &cli.StringFlag{
	Name:     "method",
	Usage:    fmt.Sprintf("[Optional] the method to use for logging in to Spacelift: %s", strings.Join([]string{methodBrowser, methodAPI, methodGithub}, ", ")),
	Required: false,
	Sources:  cli.EnvVars("SPACECTL_LOGIN_METHOD"),
	Action: func(_ context.Context, _ *cli.Command, v string) error {
		if v == "" {
			return nil
		}

		switch v {
		case methodBrowser, methodAPI, methodGithub:
			return nil
		default:
			return fmt.Errorf("flag 'method' was provided an invalid value, possible values: %s, %s %s", methodBrowser, methodAPI, methodGithub)
		}
	},
}

var flagEndpoint = &cli.StringFlag{
	Name:     "endpoint",
	Usage:    "[Optional] the endpoint to use for logging in to Spacelift",
	Required: false,
	Sources:  cli.EnvVars("SPACECTL_LOGIN_ENDPOINT"),
}

var noBrowser bool
var flagNoBrowser = &cli.BoolFlag{
	Name:        "no-browser",
	Usage:       "[Optional] do not open the authentication URL in a browser",
	Required:    false,
	Value:       false,
	Destination: &noBrowser,
	Sources:     cli.EnvVars("SPACECTL_NO_BROWSER"),
}

var flagProxyAuthCommand = &cli.StringSliceFlag{
	Name:     "proxy-auth-command",
	Usage:    "[Optional] absolute path of a command that prints a proxy auth token; repeat for each argument (no shell expansion)",
	Required: false,
	Action: func(_ context.Context, _ *cli.Command, command []string) error {
		if len(command) == 0 || !filepath.IsAbs(command[0]) {
			return fmt.Errorf("--proxy-auth-command must start with an absolute executable path")
		}
		return nil
	},
}

var flagProxyAuthTokenFile = &cli.StringFlag{
	Name:      "proxy-auth-token-file",
	Usage:     "[Optional] absolute path of a file containing a proxy auth token",
	Required:  false,
	TakesFile: true,
	Action: func(_ context.Context, _ *cli.Command, path string) error {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("--proxy-auth-token-file must be an absolute file path")
		}
		return nil
	},
}

var flagCredentialStore = &cli.StringFlag{
	Name: "credential-store",
	Usage: fmt.Sprintf("[Optional] where to keep the profile's secret: %s (default: the store the profile already uses, then defaultCredentialStore in config.json, then %s)",
		joinCredentialStores(), session.CredentialStoreFile),
	Required: false,
	Sources:  cli.EnvVars(session.EnvSpacectlCredentialStore),
}

func joinCredentialStores() string {
	var names []string
	for _, store := range session.CredentialStores() {
		names = append(names, string(store))
	}
	return strings.Join(names, ", ")
}

const (
	usageViewCSVTimeFormat   = "2006-01-02"
	usageViewCSVDefaultRange = time.Duration(-1*30*24) * time.Hour
)

var flagUsageViewCSVSince = &cli.StringFlag{
	Name:     "since",
	Usage:    "[Optional] the start of the time range to query for usage data in format YYYY-MM-DD",
	Required: false,
	Sources:  cli.EnvVars("SPACECTL_USAGE_VIEW_CSV_SINCE"),
	Value:    time.Now().Add(usageViewCSVDefaultRange).Format(usageViewCSVTimeFormat),
	Action: func(_ context.Context, _ *cli.Command, s string) error {
		_, err := time.Parse(usageViewCSVTimeFormat, s)
		if err != nil {
			return err
		}
		return nil
	},
}

var flagUsageViewCSVUntil = &cli.StringFlag{
	Name:     "until",
	Usage:    "[Optional] the end of the time range to query for usage data in format YYYY-MM-DD",
	Required: false,
	Sources:  cli.EnvVars("SPACECTL_USAGE_VIEW_CSV_UNTIL"),
	Value:    time.Now().Format(usageViewCSVTimeFormat),
	Action: func(_ context.Context, _ *cli.Command, s string) error {
		_, err := time.Parse(usageViewCSVTimeFormat, s)
		if err != nil {
			return err
		}
		return nil
	},
}

const (
	aspectRunMinutes  = "run-minutes"
	aspectWorkerCount = "worker-count"
)

var aspects = map[string]struct{}{
	aspectRunMinutes:  {},
	aspectWorkerCount: {},
}

var flagUsageViewCSVAspect = &cli.StringFlag{
	Name:     "aspect",
	Usage:    "[Optional] the aspect to query for usage data",
	Required: false,
	Sources:  cli.EnvVars("SPACECTL_USAGE_VIEW_CSV_ASPECT"),
	Value:    aspectWorkerCount,
	Action: func(_ context.Context, _ *cli.Command, s string) error {
		if _, isValidAspect := aspects[s]; !isValidAspect {
			return fmt.Errorf("invalid aspect: %s", s)
		}
		return nil
	},
}

const (
	groupByRunState = "run-state"
	groupByRunType  = "run-type"
)

var groupBys = map[string]struct{}{
	groupByRunState: {},
	groupByRunType:  {},
}

var flagUsageViewCSVGroupBy = &cli.StringFlag{
	Name:     "group-by",
	Usage:    "[Optional] the aspect to group run minutes by",
	Required: false,
	Sources:  cli.EnvVars("SPACECTL_USAGE_VIEW_CSV_GROUP_BY"),
	Value:    groupByRunType,
	Action: func(_ context.Context, _ *cli.Command, s string) error {
		if _, isValidGroupBy := groupBys[s]; !isValidGroupBy {
			return fmt.Errorf("invalid group-by: %s", s)
		}
		return nil
	},
}

var flagUsageViewCSVFile = &cli.StringFlag{
	Name:     "file",
	Usage:    "[Optional] the file to save the CSV to",
	Required: false,
	Sources:  cli.EnvVars("SPACECTL_USAGE_VIEW_CSV_FILE"),
}

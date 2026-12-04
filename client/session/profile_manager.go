package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// SpaceliftConfigDirectory is the name of the Spacelift config directory.
	SpaceliftConfigDirectory = ".spacelift"

	// ConfigFileName is the name of the file containing the spacectl config.
	ConfigFileName = "config.json"

	// EnvSpaceliftConfigDirectory is the name of the environment variable that,
	// when set, overrides the directory spacectl uses to store its profiles and
	// configuration. When unset, spacectl falls back to ${HOME}/.spacelift.
	EnvSpaceliftConfigDirectory = "SPACELIFT_CONFIG_DIR"

	// EnvSpaceliftProfile is the name of the environment variable that, when set,
	// selects the profile to use for the current process, without modifying the
	// profile selected by `spacectl profile select`. When unset, the selected
	// profile stored in the configuration is used.
	EnvSpaceliftProfile = "SPACELIFT_PROFILE"
)

// invalidProfileAliases contains a list of strings that cannot be used as profile aliases.
var invalidProfileAliases = []string{"/", "\\", "current", ".", ".."}

// configuration is used to serialise the spacectl configuration to file.
type configuration struct {
	// DefaultCredentialStore is the credential store a login uses for a new
	// profile when neither the flag nor the environment names one.
	DefaultCredentialStore CredentialStore `json:"defaultCredentialStore,omitempty"`

	// CurrentProfileAlias contains the alias of the currently selected profile.
	CurrentProfileAlias string `json:"currentProfileAlias,omitempty"`

	// Profiles contains all the profiles.
	Profiles map[string]*Profile `json:"profiles"`
}

// A Profile represents a spacectl profile which is used to store credential information
// for accessing Spacelift.
type Profile struct {
	// The alias (name) of the profile.
	Alias string `json:"alias,omitempty"`

	// The credentials used to make Spacelift API requests.
	Credentials *StoredCredentials `json:"credentials,omitempty"`
}

// A ProfileManager is used to interact with Spacelift profiles.
type ProfileManager struct {
	// The full path to the spacectl config file.
	ConfigurationFile string

	// The spacectl configuration.
	Configuration *configuration

	// Warnings receives a line for each problem that did not stop an operation,
	// such as a secret that may remain in a credential store. Nil means
	// os.Stderr.
	Warnings io.Writer

	// The alias of the profile selected via SPACELIFT_PROFILE, if any. It takes
	// precedence over the selected profile stored in the configuration, but is
	// never persisted to it.
	profileOverride string
}

// UserProfileManager creates a new ProfileManager using the user home directory to store the profile data.
// If SPACELIFT_CONFIG_DIR is set, that directory is used instead. This is useful in containerized or CI
// environments where $HOME may not be writable or the config should live in a well-known location.
func UserProfileManager() (*ProfileManager, error) {
	configDir, err := userConfigDirectory()
	if err != nil {
		return nil, err
	}

	manager, err := NewProfileManager(configDir)
	if err != nil {
		return nil, fmt.Errorf("could not create profile manager: %w", err)
	}
	return manager, nil
}

// userConfigDirectory resolves the directory used to store spacectl profiles and configuration.
// It honors SPACELIFT_CONFIG_DIR when set, otherwise falling back to ${HOME}/.spacelift.
func userConfigDirectory() (string, error) {
	if dir := os.Getenv(EnvSpaceliftConfigDirectory); dir != "" {
		return dir, nil
	}

	userHomeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("could not find user home directory: %w", err)
	}

	return filepath.Join(userHomeDir, SpaceliftConfigDirectory), nil
}

// NewProfileManager creates a new ProfileManager using the specified directory to store the profile data.
func NewProfileManager(profilesDirectory string) (*ProfileManager, error) {
	if err := os.MkdirAll(profilesDirectory, 0700); err != nil {
		return nil, fmt.Errorf("could not create '%s' directory to store Spacelift profiles: %w", profilesDirectory, err)
	}

	manager := &ProfileManager{
		ConfigurationFile: filepath.Join(profilesDirectory, ConfigFileName),
		profileOverride:   os.Getenv(EnvSpaceliftProfile),
	}

	if err := manager.loadConfiguration(); err != nil {
		return nil, fmt.Errorf("failed to load configuration information: %w", err)
	}

	return manager, nil
}

// Get returns the profile with the specified alias, returning nil if that profile does not exist.
func (m *ProfileManager) Get(profileAlias string) (*Profile, error) {
	if profileAlias == "" {
		return nil, errors.New("a profile alias must be specified")
	}

	return m.Configuration.Profiles[profileAlias], nil
}

// Current gets the user's currently selected profile, and returns nil if no profile is selected.
// A profile selected via SPACELIFT_PROFILE takes precedence over the one stored in the configuration.
func (m *ProfileManager) Current() *Profile {
	alias := m.Configuration.CurrentProfileAlias
	if m.profileOverride != "" {
		alias = m.profileOverride
	}

	if alias == "" {
		return nil
	}

	return m.Configuration.Profiles[alias]
}

// CurrentValidated returns the same profile as Current, but reports an error when
// SPACELIFT_PROFILE names a profile that does not exist - the one case Current cannot
// distinguish from "no profile is selected". Prefer it over Current wherever a nil profile
// would otherwise be reported to the user as a missing login.
func (m *ProfileManager) CurrentValidated() (*Profile, error) {
	if err := m.ValidateProfileOverride(); err != nil {
		return nil, err
	}

	return m.Current(), nil
}

// ProfileOverride returns the profile alias set via SPACELIFT_PROFILE, and whether it was set at all.
func (m *ProfileManager) ProfileOverride() (string, bool) {
	return m.profileOverride, m.profileOverride != ""
}

// ValidateProfileOverride returns a descriptive error if SPACELIFT_PROFILE names a profile that does
// not exist, so that a typo surfaces as such instead of looking like a missing login. It returns nil
// if the variable is unset or names an existing profile.
func (m *ProfileManager) ValidateProfileOverride() error {
	if m.profileOverride == "" || m.Configuration.Profiles[m.profileOverride] != nil {
		return nil
	}

	return fmt.Errorf(
		"%s is set to '%s', but no profile with that alias exists - run `spacectl profile login %s`, or unset %s to use the selected profile",
		EnvSpaceliftProfile, m.profileOverride, m.profileOverride, EnvSpaceliftProfile,
	)
}

// Select sets the currently selected profile.
func (m *ProfileManager) Select(profileAlias string) error {
	profile, err := m.Get(profileAlias)
	if err != nil {
		return fmt.Errorf("could not find a profile named '%s': %w", profileAlias, err)
	}

	if profile == nil {
		return fmt.Errorf("could not find a profile named '%s'", profileAlias)
	}

	m.Configuration.CurrentProfileAlias = profileAlias

	return m.writeConfigurationToFile()
}

// Create adds a new Spacelift profile, and selects it unless doing so would persist the
// profile named by SPACELIFT_PROFILE. Re-authenticating that profile - what `spacectl profile
// login` with no alias does - must not turn a per-shell choice into the stored selection.
// A brand new profile is still selected, so logging in for the first time behaves as before.
//
// The secret goes where profile.Credentials.CredentialStore says. The order is always the new
// place, then the configuration file, then the old place. A failure part-way leaves at worst an
// entry that no profile refers to, never a profile whose secret is gone.
func (m *ProfileManager) Create(profile *Profile) error {
	if err := validateProfile(profile); err != nil {
		return err
	}

	creds := profile.Credentials
	secret := *creds.secretField()
	previous, alreadyExists := m.Configuration.Profiles[profile.Alias]
	oldAt := persistedPlacement(previous)

	newAt, err := creds.placement(profile.Alias)
	if err != nil {
		return err
	}

	var store secretStore
	switch {
	case newAt.inline():
		if !oldAt.inline() && secret == "" {
			return fmt.Errorf("moving profile '%s' to the %s credential store needs its credentials - run `spacectl profile login --credential-store %s %s`",
				profile.Alias, CredentialStoreFile, CredentialStoreFile, profile.Alias)
		}
	case secret != "":
		if store, err = newAt.store.open(m.configDir()); err != nil {
			return err
		}
		if err := store.set(newAt.id, secret); err != nil {
			return storeError(profile.Alias, newAt.store, secret, err)
		}
	case newAt != oldAt:
		return fmt.Errorf("no credentials to keep in the %s credential store for profile '%s'", newAt.store, profile.Alias)
	}

	previousCurrent := m.Configuration.CurrentProfileAlias
	reauthenticatingOverride := m.profileOverride == profile.Alias && alreadyExists

	m.Configuration.Profiles[profile.Alias] = profile
	if !reauthenticatingOverride {
		m.Configuration.CurrentProfileAlias = profile.Alias
	}

	if err := m.writeConfigurationToFile(); err != nil {
		m.Configuration.CurrentProfileAlias = previousCurrent
		if alreadyExists {
			m.Configuration.Profiles[profile.Alias] = previous
		} else {
			delete(m.Configuration.Profiles, profile.Alias)
		}
		// An entry the profile already used is left alone: it holds the new,
		// validated secret, and the profile on disk still points at it.
		if store != nil && newAt != oldAt {
			m.forget(profile.Alias, newAt)
		}
		return err
	}

	creds.profile = &profileBinding{alias: profile.Alias, configDir: m.configDir(), persisted: newAt}

	if !oldAt.inline() && oldAt != newAt {
		m.forget(profile.Alias, oldAt)
	}

	return nil
}

// Delete removes the profile with the specified alias, and un-selects it as the current profile
// if it was selected. A secret kept outside the configuration is removed too. If that fails, the
// profile is still deleted and a warning that names the remaining entry goes to Warnings.
func (m *ProfileManager) Delete(profileAlias string) error {
	if profileAlias == "" {
		return errors.New("a profile alias must be specified")
	}

	profile := m.Configuration.Profiles[profileAlias]

	if profile == nil {
		return fmt.Errorf("no profile named '%s' exists", profileAlias)
	}

	if m.Configuration.CurrentProfileAlias == profileAlias {
		m.Configuration.CurrentProfileAlias = ""
	}

	delete(m.Configuration.Profiles, profileAlias)
	if err := m.writeConfigurationToFile(); err != nil {
		return err
	}

	if at := persistedPlacement(profile); !at.inline() {
		m.forget(profileAlias, at)
	}

	return nil
}

// ResolveCredentialStore decides which credential store a login to profileAlias uses. requested
// is the store the user asked for on this invocation, or empty. The first of these that is set
// wins: requested, the store the profile already uses, defaultCredentialStore from the
// configuration, file. An unknown value is an error only when it is the one that wins.
func (m *ProfileManager) ResolveCredentialStore(profileAlias string, requested CredentialStore) (CredentialStore, error) {
	store, source := m.Configuration.DefaultCredentialStore, fmt.Sprintf("defaultCredentialStore in '%s'", m.ConfigurationFile)
	if existing := m.Configuration.Profiles[profileAlias]; existing != nil && existing.Credentials != nil {
		store, source = existing.Credentials.Store(), fmt.Sprintf("profile '%s'", profileAlias)
	}
	if requested != "" {
		store, source = requested, "--credential-store or "+EnvSpacectlCredentialStore
	}

	if err := store.validate(); err != nil {
		return "", fmt.Errorf("%s: %w", source, err)
	}
	if store.isFile() {
		return CredentialStoreFile, nil
	}
	return store, nil
}

// ProbeCredentialStore reports whether store can be reached, so that a login can fail before the
// user authenticates instead of after. It reads the profile's entry and treats a missing one as
// success.
func (m *ProfileManager) ProbeCredentialStore(profileAlias string, store CredentialStore) error {
	if store.isFile() {
		return nil
	}

	external, err := store.open(m.configDir())
	if err != nil {
		return err
	}

	// A new profile has no endpoint yet. Any account answers the question.
	id := secretID{Alias: profileAlias}
	if existing := m.Configuration.Profiles[profileAlias]; existing != nil && existing.Credentials != nil {
		id, _ = existing.Credentials.secretID(profileAlias)
	}

	if _, err := external.get(id); err != nil && !errors.Is(err, errSecretNotFound) {
		return fmt.Errorf("the %s credential store is not available: %w - to keep the credentials in '%s', log in with --credential-store %s",
			store, err, m.ConfigurationFile, CredentialStoreFile)
	}
	return nil
}

// GetAll returns all the currently stored profiles, returning an empty slice if no profiles exist.
func (m *ProfileManager) GetAll() []*Profile {
	var profiles []*Profile

	for _, profile := range m.Configuration.Profiles {
		profiles = append(profiles, profile)
	}

	return profiles
}

func validateProfile(profile *Profile) error {
	if profile == nil {
		return errors.New("profile must not be nil")
	}

	if profile.Alias == "" {
		return errors.New("a profile alias must be specified")
	}

	for _, invalidAlias := range invalidProfileAliases {
		if strings.Contains(profile.Alias, invalidAlias) {
			return fmt.Errorf("'%s' is not a valid profile alias", profile.Alias)
		}
	}

	if profile.Credentials.Endpoint == "" {
		return errors.New("'Endpoint' must be provided")
	}

	switch credentialType := profile.Credentials.Type; credentialType {
	case CredentialsTypeGitHubToken:
		if err := validateGitHubCredentials(profile); err != nil {
			return err
		}

	case CredentialsTypeAPIKey:
		if err := validateAPIKeyCredentials(profile); err != nil {
			return err
		}
	case CredentialsTypeAPIToken:
		return nil

	default:
		return fmt.Errorf("'%d' is an invalid credential type", credentialType)
	}

	return nil
}

func validateGitHubCredentials(profile *Profile) error {
	if missingInlineSecret(profile.Credentials) {
		return errors.New("'AccessToken' must be provided for GitHub token credentials")
	}

	return nil
}

func validateAPIKeyCredentials(profile *Profile) error {
	if profile.Credentials.KeyID == "" {
		return errors.New("'KeyID' must be provided for API Key credentials")
	}

	if missingInlineSecret(profile.Credentials) {
		return errors.New("'KeySecret' must be provided for API Key credentials")
	}

	return nil
}

// missingInlineSecret reports whether credentials that keep their secret in the configuration
// have none. For any other credential store, Create decides whether a secret is needed.
func missingInlineSecret(creds *StoredCredentials) bool {
	return creds.CredentialStore.isFile() && *creds.secretField() == ""
}

func persistedPlacement(profile *Profile) placement {
	if profile == nil || profile.Credentials == nil || profile.Credentials.profile == nil {
		return placement{}
	}
	return profile.Credentials.profile.persisted
}

func storeError(alias string, store CredentialStore, secret string, err error) error {
	if errors.Is(err, errSecretTooBig) {
		return fmt.Errorf("the credentials of profile '%s' are too large (%d bytes) for the %s credential store on this platform - log in with --credential-store %s",
			alias, len(secret), store, CredentialStoreFile)
	}
	return fmt.Errorf("could not keep the credentials of profile '%s' in the %s credential store: %w - log in with --credential-store %s to keep them in the configuration file",
		alias, store, err, CredentialStoreFile)
}

func (m *ProfileManager) configDir() string {
	return filepath.Dir(m.ConfigurationFile)
}

// forget removes the secret at a placement that no profile uses any more. Failing to is not an
// error, or a profile could never be removed from a machine whose credential store has stopped
// working.
func (m *ProfileManager) forget(alias string, at placement) {
	remaining := "An entry may remain."
	store, err := at.store.open(m.configDir())
	if err == nil {
		remaining = fmt.Sprintf("An entry may remain: %s.", store.describe(at.id))
		err = store.remove(at.id)
	}
	if err == nil {
		return
	}

	var warnings io.Writer = os.Stderr
	if m.Warnings != nil {
		warnings = m.Warnings
	}
	fmt.Fprintf(warnings, "WARNING: could not remove the credentials of profile '%s' from the %s credential store (%v). %s\n",
		alias, at.store, err, remaining)
}

func (m *ProfileManager) loadConfiguration() error {
	data, err := os.ReadFile(m.ConfigurationFile)
	if err != nil {
		// The config file doesn't exist - just create an empty config
		if os.IsNotExist(err) {
			m.Configuration = &configuration{Profiles: make(map[string]*Profile)}
			return nil
		}

		return fmt.Errorf("could not read configuration file from '%s': %w", m.ConfigurationFile, err)
	}

	var config configuration
	if err := json.Unmarshal(data, &config); err != nil {
		return fmt.Errorf("could not unmarshal spacectl config from '%s': %w", m.ConfigurationFile, err)
	}

	if config.Profiles == nil {
		config.Profiles = make(map[string]*Profile)
	}

	for alias, profile := range config.Profiles {
		if profile == nil || profile.Credentials == nil {
			continue
		}
		at, _ := profile.Credentials.placement(alias)
		profile.Credentials.profile = &profileBinding{alias: alias, configDir: m.configDir(), persisted: at}
	}

	m.Configuration = &config

	return nil
}

func (m *ProfileManager) writeConfigurationToFile() error {
	file, err := os.OpenFile(m.ConfigurationFile, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("could not create config file at '%s': %w", m.ConfigurationFile, err)
	}

	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")

	if err := encoder.Encode(m.Configuration); err != nil {
		return fmt.Errorf("could not write config file at '%s': %w", m.ConfigurationFile, err)
	}

	if err := file.Close(); err != nil {
		return fmt.Errorf("could not close the config file at '%s': %w", m.ConfigurationFile, err)
	}

	return nil
}

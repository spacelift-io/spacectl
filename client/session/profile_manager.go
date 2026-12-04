package session

import (
	"encoding/json"
	"errors"
	"fmt"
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
func (m *ProfileManager) Create(profile *Profile) error {
	if err := validateProfile(profile); err != nil {
		return err
	}

	_, alreadyExists := m.Configuration.Profiles[profile.Alias]
	reauthenticatingOverride := m.profileOverride == profile.Alias && alreadyExists

	m.Configuration.Profiles[profile.Alias] = profile
	if !reauthenticatingOverride {
		m.Configuration.CurrentProfileAlias = profile.Alias
	}

	return m.writeConfigurationToFile()
}

// Delete removes the profile with the specified alias, and un-selects it as the current profile
// if it was selected.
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
	return m.writeConfigurationToFile()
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
	if profile.Credentials.AccessToken == "" {
		return errors.New("'AccessToken' must be provided for GitHub token credentials")
	}

	return nil
}

func validateAPIKeyCredentials(profile *Profile) error {
	if profile.Credentials.KeyID == "" {
		return errors.New("'KeyID' must be provided for API Key credentials")
	}

	if profile.Credentials.KeySecret == "" {
		return errors.New("'KeySecret' must be provided for API Key credentials")
	}

	return nil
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

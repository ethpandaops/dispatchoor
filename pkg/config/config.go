package config

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"gopkg.in/yaml.v3"
)

// Config is the root configuration for dispatchoor.
type Config struct {
	Server     ServerConfig     `yaml:"server"`
	Database   DatabaseConfig   `yaml:"database"`
	GitHub     GitHubConfig     `yaml:"github"`
	Dispatcher DispatcherConfig `yaml:"dispatcher"`
	Auth       AuthConfig       `yaml:"auth"`
	History    HistoryConfig    `yaml:"history"`
	Groups     GroupsConfig     `yaml:"groups"`
}

// ServerConfig contains HTTP server settings.
type ServerConfig struct {
	Listen      string          `yaml:"listen"`
	CORSOrigins []string        `yaml:"cors_origins"`
	RateLimit   RateLimitConfig `yaml:"rate_limit"`
}

// RateLimitConfig contains rate limiting settings for different endpoint tiers.
type RateLimitConfig struct {
	Enabled       bool                `yaml:"enabled"`
	Auth          RateLimitTierConfig `yaml:"auth"`
	Public        RateLimitTierConfig `yaml:"public"`
	Authenticated RateLimitTierConfig `yaml:"authenticated"`
}

// RateLimitTierConfig contains rate limit settings for a specific tier.
type RateLimitTierConfig struct {
	RequestsPerMinute int `yaml:"requests_per_minute"`
}

// DatabaseConfig contains database connection settings.
type DatabaseConfig struct {
	Driver   string         `yaml:"driver"`
	SQLite   SQLiteConfig   `yaml:"sqlite"`
	Postgres PostgresConfig `yaml:"postgres"`
}

// SQLiteConfig contains SQLite-specific settings.
type SQLiteConfig struct {
	Path string `yaml:"path"`
}

// PostgresConfig contains PostgreSQL-specific settings.
type PostgresConfig struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	Database string `yaml:"database"`
	SSLMode  string `yaml:"sslmode"`
}

// GitHubConfig contains GitHub API settings.
type GitHubConfig struct {
	Token           string          `yaml:"token"`
	App             GitHubAppConfig `yaml:"app"`
	RunnersToken    string          `yaml:"runners_token"`
	PollInterval    time.Duration   `yaml:"poll_interval"`
	RateLimitBuffer int             `yaml:"rate_limit_buffer"`
}

// GitHubAppConfig contains GitHub App installation credentials. The main GitHub
// client authenticates with installation access tokens minted from these when
// token is not set.
type GitHubAppConfig struct {
	AppID          int64  `yaml:"app_id"`
	InstallationID int64  `yaml:"installation_id"`
	PrivateKey     string `yaml:"private_key"`      // PEM-encoded private key.
	PrivateKeyFile string `yaml:"private_key_file"` // Path to a PEM-encoded private key.
}

// IsConfigured returns true if any GitHub App field is set.
func (a *GitHubAppConfig) IsConfigured() bool {
	return a.AppID != 0 || a.InstallationID != 0 || a.PrivateKey != "" || a.PrivateKeyFile != ""
}

// LoadPrivateKey returns the PEM-encoded private key from private_key or private_key_file.
func (a *GitHubAppConfig) LoadPrivateKey() ([]byte, error) {
	if a.PrivateKey != "" {
		return []byte(a.PrivateKey), nil
	}

	data, err := os.ReadFile(a.PrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("reading private_key_file: %w", err)
	}

	return data, nil
}

// validate checks that the App IDs are set and exactly one private key source parses as an RSA key.
func (a *GitHubAppConfig) validate() error {
	if a.AppID <= 0 {
		return fmt.Errorf("github.app.app_id must be a positive integer")
	}

	if a.InstallationID <= 0 {
		return fmt.Errorf("github.app.installation_id must be a positive integer")
	}

	if (a.PrivateKey == "") == (a.PrivateKeyFile == "") {
		return fmt.Errorf("exactly one of github.app.private_key or github.app.private_key_file must be set")
	}

	key, err := a.LoadPrivateKey()
	if err != nil {
		return fmt.Errorf("github.app: %w", err)
	}

	if _, err := jwt.ParseRSAPrivateKeyFromPEM(key); err != nil {
		return fmt.Errorf("github.app: parsing private key: %w", err)
	}

	return nil
}

// DispatcherConfig contains dispatch loop settings.
type DispatcherConfig struct {
	Enabled          bool          `yaml:"enabled"`
	Interval         time.Duration `yaml:"interval"`
	TrackingInterval time.Duration `yaml:"tracking_interval"`
	// QueuedTimeout fails a job whose workflow run stays queued longer than this.
	// A triggered job blocks further dispatches for its group, so a run GitHub
	// never schedules would otherwise stall the group indefinitely.
	QueuedTimeout time.Duration `yaml:"queued_timeout"`
}

// AuthConfig contains authentication settings.
type AuthConfig struct {
	SessionTTL time.Duration    `yaml:"session_ttl"`
	Basic      BasicAuthConfig  `yaml:"basic"`
	GitHub     GitHubAuthConfig `yaml:"github"`
}

// BasicAuthConfig contains basic auth settings.
type BasicAuthConfig struct {
	Enabled bool       `yaml:"enabled"`
	Users   []UserAuth `yaml:"users"`
}

// UserAuth represents a user configured for basic auth.
type UserAuth struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	Role     string `yaml:"role"`
}

// GitHubAuthConfig contains GitHub OAuth settings.
type GitHubAuthConfig struct {
	Enabled         bool              `yaml:"enabled"`
	ClientID        string            `yaml:"client_id"`
	ClientSecret    string            `yaml:"client_secret"`
	RedirectURL     string            `yaml:"redirect_url"`
	OrgRoleMapping  map[string]string `yaml:"org_role_mapping"`
	UserRoleMapping map[string]string `yaml:"user_role_mapping"`
}

// HistoryConfig contains job history retention settings.
type HistoryConfig struct {
	RetentionDays   int           `yaml:"retention_days"`   // default 30, -1 to disable
	CleanupInterval time.Duration `yaml:"cleanup_interval"` // default 1h
}

// GroupsConfig contains all group configurations.
type GroupsConfig struct {
	GitHub []Group `yaml:"github"`
}

// DefaultGroupCategory is the category assigned to groups without an explicit one.
const DefaultGroupCategory = "Global"

// Group represents a runner pool and its associated workflow dispatch jobs.
type Group struct {
	ID                             string                     `yaml:"id"`
	Name                           string                     `yaml:"name"`
	Description                    string                     `yaml:"description"`
	Category                       string                     `yaml:"category"`
	RunnerLabels                   []string                   `yaml:"runner_labels"`
	WorkflowDispatchTemplates      []WorkflowDispatchTemplate `yaml:"workflow_dispatch_templates"`
	WorkflowDispatchTemplatesFiles []string                   `yaml:"workflow_dispatch_templates_files"`
	WorkflowDispatchTemplatesURLs  []string                   `yaml:"workflow_dispatch_templates_urls"`
	AutoEnqueueNewTemplates        bool                       `yaml:"auto_enqueue_new_templates"`
}

// WorkflowDispatchTemplate represents a workflow dispatch template configuration.
type WorkflowDispatchTemplate struct {
	ID         string            `yaml:"id"`
	Name       string            `yaml:"name"`
	Owner      string            `yaml:"owner"`
	Repo       string            `yaml:"repo"`
	WorkflowID string            `yaml:"workflow_id"`
	Ref        string            `yaml:"ref"`
	Inputs     map[string]string `yaml:"inputs"`
	Labels     map[string]string `yaml:"labels"`
	SourceType string            `yaml:"-"` // "inline", "file", or "url" - set during loading
	SourcePath string            `yaml:"-"` // filename or URL (empty for inline) - set during loading
}

// Load reads and parses configuration from a YAML file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config file: %w", err)
	}

	// Expand environment variables.
	expanded := expandEnvVars(string(data))

	var cfg Config
	if err := yaml.Unmarshal([]byte(expanded), &cfg); err != nil {
		return nil, fmt.Errorf("parsing config file: %w", err)
	}

	// Mark inline templates with source type.
	markInlineTemplates(&cfg)

	configDir := filepath.Dir(path)

	// Resolve the GitHub App private key path relative to the config file directory.
	if keyFile := cfg.GitHub.App.PrivateKeyFile; keyFile != "" && !filepath.IsAbs(keyFile) {
		cfg.GitHub.App.PrivateKeyFile = filepath.Join(configDir, keyFile)
	}

	// Load templates from external files.
	if err := loadTemplateFiles(&cfg, configDir); err != nil {
		return nil, fmt.Errorf("loading template files: %w", err)
	}

	// Load templates from remote URLs.
	if err := loadTemplateURLs(&cfg); err != nil {
		return nil, fmt.Errorf("loading template URLs: %w", err)
	}

	// Apply defaults.
	applyDefaults(&cfg)

	// Validate configuration.
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("validating config: %w", err)
	}

	return &cfg, nil
}

// markInlineTemplates marks templates defined inline in the config with source type.
func markInlineTemplates(cfg *Config) {
	for i := range cfg.Groups.GitHub {
		for j := range cfg.Groups.GitHub[i].WorkflowDispatchTemplates {
			cfg.Groups.GitHub[i].WorkflowDispatchTemplates[j].SourceType = "inline"
			cfg.Groups.GitHub[i].WorkflowDispatchTemplates[j].SourcePath = ""
		}
	}
}

// loadTemplateFiles loads workflow dispatch templates from external files.
func loadTemplateFiles(cfg *Config, configDir string) error {
	for i := range cfg.Groups.GitHub {
		group := &cfg.Groups.GitHub[i]

		for _, templateFile := range group.WorkflowDispatchTemplatesFiles {
			// Resolve path relative to config file directory.
			templatePath := templateFile
			if !filepath.IsAbs(templatePath) {
				templatePath = filepath.Join(configDir, templatePath)
			}

			// Read and parse template file.
			data, err := os.ReadFile(templatePath)
			if err != nil {
				return fmt.Errorf("reading template file %s for group %s: %w",
					templateFile, group.ID, err)
			}

			// Expand environment variables.
			expanded := expandEnvVars(string(data))

			var templates []WorkflowDispatchTemplate
			if err := yaml.Unmarshal([]byte(expanded), &templates); err != nil {
				return fmt.Errorf("parsing template file %s for group %s: %w",
					templateFile, group.ID, err)
			}

			// Set source type and path for each template from file.
			for j := range templates {
				templates[j].SourceType = "file"
				templates[j].SourcePath = templateFile
			}

			// Append templates from file to any inline templates.
			group.WorkflowDispatchTemplates = append(group.WorkflowDispatchTemplates, templates...)
		}
	}

	return nil
}

// loadTemplateURLs loads workflow dispatch templates from remote URLs.
func loadTemplateURLs(cfg *Config) error {
	client := &http.Client{
		Timeout: 30 * time.Second,
	}

	for i := range cfg.Groups.GitHub {
		group := &cfg.Groups.GitHub[i]

		for _, templateURL := range group.WorkflowDispatchTemplatesURLs {
			resp, err := client.Get(templateURL)
			if err != nil {
				return fmt.Errorf("fetching template URL %s for group %s: %w",
					templateURL, group.ID, err)
			}

			data, err := io.ReadAll(resp.Body)

			closeErr := resp.Body.Close()
			if err != nil {
				return fmt.Errorf("reading response from %s for group %s: %w",
					templateURL, group.ID, err)
			}

			if closeErr != nil {
				return fmt.Errorf("closing response body from %s for group %s: %w",
					templateURL, group.ID, closeErr)
			}

			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("fetching template URL %s for group %s: HTTP %d",
					templateURL, group.ID, resp.StatusCode)
			}

			// Expand environment variables.
			expanded := expandEnvVars(string(data))

			var templates []WorkflowDispatchTemplate
			if err := yaml.Unmarshal([]byte(expanded), &templates); err != nil {
				return fmt.Errorf("parsing template URL %s for group %s: %w",
					templateURL, group.ID, err)
			}

			// Set source type and path for each template from URL.
			for j := range templates {
				templates[j].SourceType = "url"
				templates[j].SourcePath = templateURL
			}

			// Append templates from URL to any existing templates.
			group.WorkflowDispatchTemplates = append(group.WorkflowDispatchTemplates, templates...)
		}
	}

	return nil
}

// expandEnvVars replaces ${VAR} and $VAR patterns with environment variable values.
func expandEnvVars(s string) string {
	// Match ${VAR} pattern.
	re := regexp.MustCompile(`\$\{([a-zA-Z_][a-zA-Z0-9_]*)\}`)
	s = re.ReplaceAllStringFunc(s, func(match string) string {
		varName := match[2 : len(match)-1]
		if val, ok := os.LookupEnv(varName); ok {
			return val
		}

		return match
	})

	// Match $VAR pattern (only at word boundaries).
	re = regexp.MustCompile(`\$([a-zA-Z_][a-zA-Z0-9_]*)`)
	s = re.ReplaceAllStringFunc(s, func(match string) string {
		varName := match[1:]
		if val, ok := os.LookupEnv(varName); ok {
			return val
		}

		return match
	})

	return s
}

// applyDefaults sets default values for unset configuration fields.
func applyDefaults(cfg *Config) {
	if cfg.Server.Listen == "" {
		cfg.Server.Listen = ":9090"
	}

	for i := range cfg.Groups.GitHub {
		if cfg.Groups.GitHub[i].Category == "" {
			cfg.Groups.GitHub[i].Category = DefaultGroupCategory
		}
	}

	if cfg.Database.Driver == "" {
		cfg.Database.Driver = "sqlite"
	}

	if cfg.Database.SQLite.Path == "" {
		cfg.Database.SQLite.Path = "./dispatchoor.db"
	}

	if cfg.Database.Postgres.Port == 0 {
		cfg.Database.Postgres.Port = 5432
	}

	if cfg.Database.Postgres.SSLMode == "" {
		cfg.Database.Postgres.SSLMode = "disable"
	}

	if cfg.GitHub.PollInterval == 0 {
		cfg.GitHub.PollInterval = 60 * time.Second
	}

	if cfg.GitHub.RateLimitBuffer == 0 {
		cfg.GitHub.RateLimitBuffer = 100
	}

	if cfg.Dispatcher.Interval == 0 {
		cfg.Dispatcher.Interval = 30 * time.Second
	}

	if cfg.Dispatcher.TrackingInterval == 0 {
		cfg.Dispatcher.TrackingInterval = 30 * time.Second
	}

	if cfg.Dispatcher.QueuedTimeout == 0 {
		cfg.Dispatcher.QueuedTimeout = time.Hour
	}

	if cfg.Auth.SessionTTL == 0 {
		cfg.Auth.SessionTTL = 24 * time.Hour
	}

	if cfg.History.RetentionDays == 0 {
		cfg.History.RetentionDays = 30
	}

	if cfg.History.CleanupInterval == 0 {
		cfg.History.CleanupInterval = time.Hour
	}

	// Set default rate limits per endpoint tier.
	if cfg.Server.RateLimit.Auth.RequestsPerMinute == 0 {
		cfg.Server.RateLimit.Auth.RequestsPerMinute = 10
	}

	if cfg.Server.RateLimit.Public.RequestsPerMinute == 0 {
		cfg.Server.RateLimit.Public.RequestsPerMinute = 60
	}

	if cfg.Server.RateLimit.Authenticated.RequestsPerMinute == 0 {
		cfg.Server.RateLimit.Authenticated.RequestsPerMinute = 120
	}

	// Set default refs for workflow dispatch templates.
	for i := range cfg.Groups.GitHub {
		for j := range cfg.Groups.GitHub[i].WorkflowDispatchTemplates {
			if cfg.Groups.GitHub[i].WorkflowDispatchTemplates[j].Ref == "" {
				cfg.Groups.GitHub[i].WorkflowDispatchTemplates[j].Ref = "main"
			}
		}
	}
}

// Validate checks the configuration for errors.
func (c *Config) Validate() error {
	// Validate database config.
	switch c.Database.Driver {
	case "sqlite":
		if c.Database.SQLite.Path == "" {
			return fmt.Errorf("sqlite.path is required when driver is sqlite")
		}
	case "postgres":
		if c.Database.Postgres.Host == "" {
			return fmt.Errorf("postgres.host is required when driver is postgres")
		}

		if c.Database.Postgres.Database == "" {
			return fmt.Errorf("postgres.database is required when driver is postgres")
		}
	default:
		return fmt.Errorf("unsupported database driver: %s", c.Database.Driver)
	}

	// Validate GitHub App config. A block with every field empty is ignored.
	if c.GitHub.App.IsConfigured() {
		if err := c.GitHub.App.validate(); err != nil {
			return err
		}
	}

	// Validate auth config.
	if !c.Auth.Basic.Enabled && !c.Auth.GitHub.Enabled {
		return fmt.Errorf("at least one auth method (basic or github) must be enabled")
	}

	if c.Auth.GitHub.Enabled {
		if c.Auth.GitHub.ClientID == "" {
			return fmt.Errorf("auth.github.client_id is required when github auth is enabled")
		}

		if c.Auth.GitHub.ClientSecret == "" {
			return fmt.Errorf("auth.github.client_secret is required when github auth is enabled")
		}
	}

	// Validate groups.
	groupIDs := make(map[string]bool)
	jobIDs := make(map[string]bool)

	for _, group := range c.Groups.GitHub {
		if group.ID == "" {
			return fmt.Errorf("group id is required")
		}

		if groupIDs[group.ID] {
			return fmt.Errorf("duplicate group id: %s", group.ID)
		}

		groupIDs[group.ID] = true

		if len(group.RunnerLabels) == 0 {
			return fmt.Errorf("group %s: runner_labels is required", group.ID)
		}

		for _, tmpl := range group.WorkflowDispatchTemplates {
			if tmpl.ID == "" {
				return fmt.Errorf("group %s: workflow_dispatch_template id is required", group.ID)
			}

			if jobIDs[tmpl.ID] {
				return fmt.Errorf("duplicate workflow_dispatch_template id: %s", tmpl.ID)
			}

			jobIDs[tmpl.ID] = true

			if tmpl.Owner == "" {
				return fmt.Errorf("template %s: owner is required", tmpl.ID)
			}

			if tmpl.Repo == "" {
				return fmt.Errorf("template %s: repo is required", tmpl.ID)
			}

			if tmpl.WorkflowID == "" {
				return fmt.Errorf("template %s: workflow_id is required", tmpl.ID)
			}
		}
	}

	return nil
}

// GetDSN returns the database connection string.
func (c *Config) GetDSN() string {
	switch c.Database.Driver {
	case "sqlite":
		return c.Database.SQLite.Path
	case "postgres":
		return fmt.Sprintf(
			"host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
			c.Database.Postgres.Host,
			c.Database.Postgres.Port,
			c.Database.Postgres.User,
			c.Database.Postgres.Password,
			c.Database.Postgres.Database,
			c.Database.Postgres.SSLMode,
		)
	default:
		return ""
	}
}

// HasGitHubAuth returns true if the main GitHub client has credentials: a token or a GitHub App.
func (c *Config) HasGitHubAuth() bool {
	return c.GitHub.Token != "" || c.GitHub.App.IsConfigured()
}

// UseGitHubApp returns true if the main GitHub client authenticates as a GitHub App.
// token takes precedence when both are set.
func (c *Config) UseGitHubApp() bool {
	return c.GitHub.Token == "" && c.GitHub.App.IsConfigured()
}

// GetRunnersToken returns the token to use for listing runners.
// Returns RunnersToken if configured, otherwise falls back to Token.
// GitHub App credentials are not used for listing runners.
func (c *Config) GetRunnersToken() string {
	if c.GitHub.RunnersToken != "" {
		return c.GitHub.RunnersToken
	}

	return c.GitHub.Token
}

// HasRunnersToken returns true if a token for listing runners is available.
func (c *Config) HasRunnersToken() bool {
	return c.GetRunnersToken() != ""
}

// String returns a sanitized string representation of the config (no secrets).
func (c *Config) String() string {
	var sb strings.Builder

	sb.WriteString(fmt.Sprintf("Server: listen=%s\n", c.Server.Listen))
	sb.WriteString(fmt.Sprintf("Database: driver=%s\n", c.Database.Driver))
	sb.WriteString(fmt.Sprintf("GitHub: poll_interval=%s\n", c.GitHub.PollInterval))
	sb.WriteString(fmt.Sprintf("Dispatcher: enabled=%t interval=%s tracking_interval=%s queued_timeout=%s\n",
		c.Dispatcher.Enabled, c.Dispatcher.Interval, c.Dispatcher.TrackingInterval, c.Dispatcher.QueuedTimeout))
	sb.WriteString(fmt.Sprintf("Auth: basic=%t github=%t\n",
		c.Auth.Basic.Enabled, c.Auth.GitHub.Enabled))
	sb.WriteString(fmt.Sprintf("Groups: %d\n", len(c.Groups.GitHub)))

	return sb.String()
}

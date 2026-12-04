package config

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func testKeyPEM(t *testing.T) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	}))
}

func baseConfig() *Config {
	return &Config{
		Database: DatabaseConfig{Driver: "sqlite", SQLite: SQLiteConfig{Path: "test.db"}},
		Auth:     AuthConfig{Basic: BasicAuthConfig{Enabled: true}},
	}
}

func TestGitHubAppValidation(t *testing.T) {
	keyPEM := testKeyPEM(t)

	keyFile := filepath.Join(t.TempDir(), "app.pem")
	require.NoError(t, os.WriteFile(keyFile, []byte(keyPEM), 0o600))

	tests := []struct {
		name    string
		token   string
		app     GitHubAppConfig
		wantErr string
		hasAuth bool
		useApp  bool
	}{
		{
			name: "empty app block is ignored",
		},
		{
			name:    "empty app block with token",
			token:   "pat",
			hasAuth: true,
		},
		{
			name:    "inline private key",
			app:     GitHubAppConfig{AppID: 1, InstallationID: 2, PrivateKey: keyPEM},
			hasAuth: true,
			useApp:  true,
		},
		{
			name:    "private key file",
			app:     GitHubAppConfig{AppID: 1, InstallationID: 2, PrivateKeyFile: keyFile},
			hasAuth: true,
			useApp:  true,
		},
		{
			name:    "token takes precedence over app",
			token:   "pat",
			app:     GitHubAppConfig{AppID: 1, InstallationID: 2, PrivateKey: keyPEM},
			hasAuth: true,
		},
		{
			name:    "missing app_id",
			app:     GitHubAppConfig{InstallationID: 2, PrivateKey: keyPEM},
			wantErr: "app_id must be a positive integer",
		},
		{
			name:    "negative app_id",
			app:     GitHubAppConfig{AppID: -1, InstallationID: 2, PrivateKey: keyPEM},
			wantErr: "app_id must be a positive integer",
		},
		{
			name:    "missing installation_id",
			app:     GitHubAppConfig{AppID: 1, PrivateKey: keyPEM},
			wantErr: "installation_id must be a positive integer",
		},
		{
			name:    "no private key source",
			app:     GitHubAppConfig{AppID: 1, InstallationID: 2},
			wantErr: "exactly one of github.app.private_key or github.app.private_key_file",
		},
		{
			name:    "both private key sources",
			app:     GitHubAppConfig{AppID: 1, InstallationID: 2, PrivateKey: keyPEM, PrivateKeyFile: keyFile},
			wantErr: "exactly one of github.app.private_key or github.app.private_key_file",
		},
		{
			name:    "invalid private key",
			app:     GitHubAppConfig{AppID: 1, InstallationID: 2, PrivateKey: "not a key"},
			wantErr: "parsing private key",
		},
		{
			name:    "missing private key file",
			app:     GitHubAppConfig{AppID: 1, InstallationID: 2, PrivateKeyFile: keyFile + ".missing"},
			wantErr: "reading private_key_file",
		},
		{
			name:    "app is validated even when token is set",
			token:   "pat",
			app:     GitHubAppConfig{AppID: 1},
			wantErr: "installation_id must be a positive integer",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.GitHub.Token = tt.token
			cfg.GitHub.App = tt.app

			err := cfg.Validate()
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)

				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.hasAuth, cfg.HasGitHubAuth())
			require.Equal(t, tt.useApp, cfg.UseGitHubApp())
			// The runners token never comes from the App.
			require.Equal(t, tt.token, cfg.GetRunnersToken())
		})
	}
}

func TestLoadGitHubAppFromEnv(t *testing.T) {
	keyPEM := testKeyPEM(t)

	t.Setenv("TEST_GITHUB_APP_ID", "123")
	t.Setenv("TEST_GITHUB_APP_INSTALLATION_ID", "456")
	// Newlines escaped as \n so the key survives substitution into a double-quoted YAML string.
	t.Setenv("TEST_GITHUB_APP_PRIVATE_KEY", strings.ReplaceAll(keyPEM, "\n", `\n`))

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	require.NoError(t, os.WriteFile(path, []byte(`
github:
  app:
    app_id: ${TEST_GITHUB_APP_ID}
    installation_id: ${TEST_GITHUB_APP_INSTALLATION_ID}
    private_key: "${TEST_GITHUB_APP_PRIVATE_KEY}"
auth:
  basic:
    enabled: true
`), 0o600))

	cfg, err := Load(path)
	require.NoError(t, err)
	require.Equal(t, int64(123), cfg.GitHub.App.AppID)
	require.Equal(t, int64(456), cfg.GitHub.App.InstallationID)
	require.Equal(t, keyPEM, cfg.GitHub.App.PrivateKey)
	require.True(t, cfg.UseGitHubApp())
}

func TestLoadGitHubAppPrivateKeyFileRelativeToConfig(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.pem"), []byte(testKeyPEM(t)), 0o600))

	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`
github:
  app:
    app_id: 1
    installation_id: 2
    private_key_file: app.pem
auth:
  basic:
    enabled: true
`), 0o600))

	cfg, err := Load(path)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "app.pem"), cfg.GitHub.App.PrivateKeyFile)
	require.True(t, cfg.UseGitHubApp())
}

func TestLoadEmptyGitHubAppBlock(t *testing.T) {
	t.Setenv("TEST_GITHUB_TOKEN", "pat")

	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`
github:
  token: ${TEST_GITHUB_TOKEN}
  app:
    app_id:
    installation_id:
    private_key:
    private_key_file:
auth:
  basic:
    enabled: true
`), 0o600))

	cfg, err := Load(path)
	require.NoError(t, err)
	require.False(t, cfg.GitHub.App.IsConfigured())
	require.False(t, cfg.UseGitHubApp())
	require.Equal(t, "pat", cfg.GitHub.Token)
}

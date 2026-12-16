package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func clearDatabaseEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"CONFIG_FILE",
		"DATA_DIR",
		"DATABASE_HOST",
		"DATABASE_PORT",
		"DATABASE_USER",
		"DATABASE_PASSWORD",
		"DATABASE_DBNAME",
		"DATABASE_SSLMODE",
		"DATABASE_MIGRATION_MODE",
	} {
		t.Setenv(key, "")
	}
}

func TestLoadCurrentDatabaseConfig_IsolatesGlobalViper(t *testing.T) {
	resetViperWithJWTSecret(t)
	clearDatabaseEnv(t)

	viper.Set("database.host", "global-sentinel-host")
	viper.Set("custom.sentinel", "untouched")

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(
		"database:\n"+
			"  host: db-from-disk\n"+
			"  port: 5433\n"+
			"  user: appuser\n"+
			"  password: disk-password\n"+
			"  dbname: prod_db\n"+
			"  sslmode: require\n"+
			"  migration_mode: validate\n",
	), 0o600))
	t.Setenv("CONFIG_FILE", cfgPath)

	got, err := LoadCurrentDatabaseConfig()
	require.NoError(t, err)
	require.Equal(t, "db-from-disk", got.Host)
	require.Equal(t, 5433, got.Port)
	require.Equal(t, "appuser", got.User)
	require.Equal(t, "disk-password", got.Password)
	require.Equal(t, "prod_db", got.DBName)
	require.Equal(t, "require", got.SSLMode)
	require.Equal(t, DatabaseMigrationModeValidate, got.MigrationMode)

	// Global viper must remain completely untouched.
	require.Equal(t, "global-sentinel-host", viper.GetString("database.host"))
	require.Equal(t, "untouched", viper.GetString("custom.sentinel"))
}

func TestLoadCurrentDatabaseConfig_EnvPrecedenceAndEmptyPasswordMatchesBootstrap(t *testing.T) {
	resetViperWithJWTSecret(t)
	clearDatabaseEnv(t)

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	// Explicit empty password in YAML overrides built-in default "postgres".
	require.NoError(t, os.WriteFile(cfgPath, []byte(
		"database:\n"+
			"  host: yaml-host\n"+
			"  port: 5434\n"+
			"  user: yaml-user\n"+
			"  password: \"\"\n"+
			"  dbname: yaml_db\n"+
			"  sslmode: disable\n"+
			"  migration_mode: validate\n",
	), 0o600))
	t.Setenv("CONFIG_FILE", cfgPath)
	// Non-empty env overrides YAML; empty env var (DATABASE_PASSWORD="") is ignored by Viper
	// and falls back to the explicit YAML value (""), matching LoadForBootstrap verbatim.
	t.Setenv("DATABASE_HOST", "env-override-host")
	t.Setenv("DATABASE_PASSWORD", "")

	boot, err := LoadForBootstrap()
	require.NoError(t, err)

	got, err := LoadCurrentDatabaseConfig()
	require.NoError(t, err)

	require.Equal(t, "env-override-host", got.Host)
	require.Equal(t, 5434, got.Port)
	require.Equal(t, "yaml-user", got.User)
	require.Equal(t, "", got.Password)
	require.Equal(t, "yaml_db", got.DBName)
	require.Equal(t, "disable", got.SSLMode)
	require.Equal(t, DatabaseMigrationModeValidate, got.MigrationMode)

	require.True(t, boot.Database.ConnectionEqual(got))
	require.Equal(t, boot.Database.MigrationMode, got.MigrationMode)
}

func TestLoadCurrentDatabaseConfig_EmptyEnvFallsThroughToYAMLPassword(t *testing.T) {
	resetViperWithJWTSecret(t)
	clearDatabaseEnv(t)

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(
		"database:\n"+
			"  host: yaml-host\n"+
			"  password: yaml-secret\n"+
			"  migration_mode: validate\n",
	), 0o600))
	t.Setenv("CONFIG_FILE", cfgPath)
	t.Setenv("DATABASE_PASSWORD", "")

	got, err := LoadCurrentDatabaseConfig()
	require.NoError(t, err)
	require.Equal(t, "yaml-secret", got.Password)
}

func TestLoadCurrentDatabaseConfig_FailsClosedOnMissingExplicitFileMalformedYAMLOrInvalidMigrationMode(t *testing.T) {
	t.Run("missing explicit CONFIG_FILE", func(t *testing.T) {
		resetViperWithJWTSecret(t)
		clearDatabaseEnv(t)
		t.Setenv("CONFIG_FILE", filepath.Join(t.TempDir(), "does-not-exist.yaml"))

		_, err := LoadCurrentDatabaseConfig()
		require.Error(t, err)
		require.Contains(t, err.Error(), "read config error")
	})

	t.Run("malformed YAML", func(t *testing.T) {
		resetViperWithJWTSecret(t)
		clearDatabaseEnv(t)
		cfgPath := filepath.Join(t.TempDir(), "broken.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte("database:\n  port: [not-valid\n"), 0o600))
		t.Setenv("CONFIG_FILE", cfgPath)

		_, err := LoadCurrentDatabaseConfig()
		require.Error(t, err)
	})

	t.Run("invalid migration_mode", func(t *testing.T) {
		resetViperWithJWTSecret(t)
		clearDatabaseEnv(t)
		cfgPath := filepath.Join(t.TempDir(), "badmode.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte("database:\n  migration_mode: bogus\n"), 0o600))
		t.Setenv("CONFIG_FILE", cfgPath)

		_, err := LoadCurrentDatabaseConfig()
		require.Error(t, err)
		require.Contains(t, err.Error(), "database.migration_mode")
	})
}

func TestDatabaseConfigConnectionEqual(t *testing.T) {
	base := DatabaseConfig{
		Host:          "db.internal",
		Port:          5432,
		User:          "sub2api",
		Password:      "secret-1",
		DBName:        "sub2api",
		SSLMode:       "require",
		MigrationMode: DatabaseMigrationModeValidate,
	}
	require.True(t, base.ConnectionEqual(base))

	// Pool settings do not affect ConnectionEqual.
	sameConn := base
	sameConn.MaxOpenConns = 999
	require.True(t, base.ConnectionEqual(sameConn))

	for _, tc := range []struct {
		name   string
		mutate func(*DatabaseConfig)
	}{
		{"host", func(c *DatabaseConfig) { c.Host = "db2.internal" }},
		{"port", func(c *DatabaseConfig) { c.Port = 5433 }},
		{"user", func(c *DatabaseConfig) { c.User = "other" }},
		{"password", func(c *DatabaseConfig) { c.Password = "secret-2" }},
		{"dbname", func(c *DatabaseConfig) { c.DBName = "other_db" }},
		{"sslmode", func(c *DatabaseConfig) { c.SSLMode = "disable" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := base
			tc.mutate(&other)
			require.False(t, base.ConnectionEqual(other))
		})
	}
}

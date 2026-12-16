package config

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

// LoadCurrentDatabaseConfig reads the effective database configuration from
// environment variables and on-disk config files using an isolated viper
// instance so live request paths never mutate the package-global viper state.
//
// Precedence and defaults mirror LoadForBootstrap():
// non-empty environment variables > config file > built-in defaults.
// Explicit CONFIG_FILE read failures and malformed YAML fail closed.
func LoadCurrentDatabaseConfig() (DatabaseConfig, error) {
	v := viper.New()
	v.SetConfigName("config")
	v.SetConfigType("yaml")
	configureConfigSource(v.SetConfigFile, v.AddConfigPath)

	v.AutomaticEnv()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))

	v.SetDefault("database.host", "localhost")
	v.SetDefault("database.port", 5432)
	v.SetDefault("database.user", "postgres")
	v.SetDefault("database.password", "postgres")
	v.SetDefault("database.dbname", "sub2api")
	v.SetDefault("database.sslmode", "prefer")
	v.SetDefault("database.migration_mode", DatabaseMigrationModeApply)

	if err := v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return DatabaseConfig{}, fmt.Errorf("read config error: %w", err)
		}
	}

	var wrapper struct {
		Database DatabaseConfig `mapstructure:"database"`
	}
	if err := v.Unmarshal(&wrapper); err != nil {
		return DatabaseConfig{}, fmt.Errorf("unmarshal database config error: %w", err)
	}

	db := wrapper.Database
	db.MigrationMode = strings.ToLower(strings.TrimSpace(db.MigrationMode))
	if db.MigrationMode == "" {
		db.MigrationMode = DatabaseMigrationModeApply
	}
	switch db.MigrationMode {
	case DatabaseMigrationModeApply, DatabaseMigrationModeValidate:
	default:
		return DatabaseConfig{}, fmt.Errorf("database.migration_mode must be %q or %q", DatabaseMigrationModeApply, DatabaseMigrationModeValidate)
	}
	return db, nil
}

// ConnectionEqual reports whether two DatabaseConfig values point to the same
// PostgreSQL target and credentials. Password is compared in constant time.
func (d DatabaseConfig) ConnectionEqual(other DatabaseConfig) bool {
	return d.Host == other.Host &&
		d.Port == other.Port &&
		d.User == other.User &&
		d.DBName == other.DBName &&
		d.SSLMode == other.SSLMode &&
		subtle.ConstantTimeCompare([]byte(d.Password), []byte(other.Password)) == 1
}

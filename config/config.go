package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var (
	aliasPattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

	validSSLModes = map[string]bool{
		"disable":     true,
		"allow":       true,
		"prefer":      true,
		"require":     true,
		"verify-ca":   true,
		"verify-full": true,
	}

	validLogLevels = map[string]bool{
		"debug": true,
		"info":  true,
		"warn":  true,
		"error": true,
	}
)

// Config holds the full PG CrossDB configuration.
type Config struct {
	Server    ServerConfig              `yaml:"server"`
	Databases map[string]DatabaseConfig `yaml:"databases"`
}

// ServerConfig holds gateway listener and execution settings.
type ServerConfig struct {
	Host           string        `yaml:"host"`
	Port           int           `yaml:"port"`
	MaxConnections int           `yaml:"max_connections"`
	QueryTimeout   time.Duration `yaml:"query_timeout"`
	ReadOnly       *bool         `yaml:"read_only"`
	LogLevel       string        `yaml:"log_level,omitempty"`
	MemoryLimitMB  int64         `yaml:"memory_limit_mb,omitempty"`
	TLSCertFile    string        `yaml:"tls_cert_file,omitempty"`
	TLSKeyFile     string        `yaml:"tls_key_file,omitempty"`
	MetricsAddr    string        `yaml:"metrics_addr,omitempty"`
}

// IsReadOnly returns whether the server is configured for read-only mode (default true).
func (s ServerConfig) IsReadOnly() bool {
	if s.ReadOnly == nil {
		return true
	}
	return *s.ReadOnly
}

// Address returns the host:port listen address.
func (s ServerConfig) Address() string {
	return fmt.Sprintf("%s:%d", s.Host, s.Port)
}

// DatabaseConfig holds connection settings for a single registered database alias.
type DatabaseConfig struct {
	Alias          string `yaml:"-"`
	Driver         string `yaml:"driver"`
	Host           string `yaml:"host"`
	Port           int    `yaml:"port"`
	Database       string `yaml:"database"`
	Username       string `yaml:"username"`
	PasswordEnv    string `yaml:"password_env"`
	Schema         string `yaml:"schema"`
	MaxConnections int32  `yaml:"max_connections"`
	SSLMode        string `yaml:"ssl_mode,omitempty"`

	password string
}

// Password returns the password resolved from the configured environment variable.
func (d DatabaseConfig) Password() string {
	return d.password
}

// String returns a redacted representation safe for logging (never includes passwords).
func (d DatabaseConfig) String() string {
	return fmt.Sprintf(
		"alias=%s driver=%s host=%s port=%d database=%s username=%s schema=%s max_connections=%d ssl_mode=%s password=[REDACTED]",
		d.Alias, d.Driver, d.Host, d.Port, d.Database, d.Username, d.Schema, d.MaxConnections, d.SSLMode,
	)
}

// Load reads, parses, validates, and resolves environment secrets for a YAML config file.
func Load(path string) (*Config, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("config path must not be empty")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file %q: %w", path, err)
	}

	return Parse(bytes.NewReader(data), os.LookupEnv)
}

// LookupEnvFunc matches os.LookupEnv for dependency injection in tests.
type LookupEnvFunc func(key string) (string, bool)

// Parse decodes YAML configuration from r, enforces strict schema rules,
// validates all fields, and resolves database passwords via lookupEnv.
func Parse(r io.Reader, lookupEnv LookupEnvFunc) (*Config, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read config stream: %w", err)
	}

	if err := rejectPlaintextPasswords(raw); err != nil {
		return nil, err
	}

	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse YAML config: %w", err)
	}

	cfg.applyDefaults()
	if err := cfg.validate(lookupEnv); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// rejectPlaintextPasswords inspects the YAML AST to ensure no database entry
// defines a plaintext "password" key instead of "password_env".
func rejectPlaintextPasswords(raw []byte) error {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return fmt.Errorf("parse YAML config: %w", err)
	}
	if len(root.Content) == 0 {
		return nil
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return nil
	}

	for i := 0; i < len(doc.Content)-1; i += 2 {
		if doc.Content[i].Value != "databases" {
			continue
		}
		dbsNode := doc.Content[i+1]
		if dbsNode.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j < len(dbsNode.Content)-1; j += 2 {
			alias := dbsNode.Content[j].Value
			dbNode := dbsNode.Content[j+1]
			if dbNode.Kind != yaml.MappingNode {
				continue
			}
			for k := 0; k < len(dbNode.Content)-1; k += 2 {
				if strings.EqualFold(dbNode.Content[k].Value, "password") {
					return fmt.Errorf("database %q: plaintext 'password' field is not allowed in YAML; use 'password_env' instead", alias)
				}
			}
		}
	}
	return nil
}

func (c *Config) applyDefaults() {
	if strings.TrimSpace(c.Server.Host) == "" {
		c.Server.Host = "127.0.0.1"
	}
	if c.Server.Port == 0 {
		c.Server.Port = 55432
	}
	if c.Server.MaxConnections == 0 {
		c.Server.MaxConnections = 100
	}
	if c.Server.QueryTimeout == 0 {
		c.Server.QueryTimeout = 60 * time.Second
	}
	if c.Server.ReadOnly == nil {
		ro := true
		c.Server.ReadOnly = &ro
	}
	if strings.TrimSpace(c.Server.LogLevel) == "" {
		c.Server.LogLevel = "info"
	} else {
		c.Server.LogLevel = strings.ToLower(strings.TrimSpace(c.Server.LogLevel))
	}

	for alias, db := range c.Databases {
		db.Alias = alias
		if strings.TrimSpace(db.Schema) == "" {
			db.Schema = "public"
		}
		if db.MaxConnections == 0 {
			db.MaxConnections = 10
		}
		if strings.TrimSpace(db.SSLMode) == "" {
			db.SSLMode = "prefer"
		} else {
			db.SSLMode = strings.ToLower(strings.TrimSpace(db.SSLMode))
		}
		db.Driver = strings.ToLower(strings.TrimSpace(db.Driver))
		c.Databases[alias] = db
	}
}

func (c *Config) validate(lookupEnv LookupEnvFunc) error {
	var errs []error

	if c.Server.Port < 1 || c.Server.Port > 65535 {
		errs = append(errs, fmt.Errorf("server.port must be between 1 and 65535, got %d", c.Server.Port))
	}
	if c.Server.MaxConnections < 1 {
		errs = append(errs, fmt.Errorf("server.max_connections must be positive, got %d", c.Server.MaxConnections))
	}
	if c.Server.QueryTimeout <= 0 {
		errs = append(errs, fmt.Errorf("server.query_timeout must be positive, got %s", c.Server.QueryTimeout))
	}
	if c.Server.MemoryLimitMB < 0 {
		errs = append(errs, fmt.Errorf("server.memory_limit_mb must not be negative, got %d", c.Server.MemoryLimitMB))
	}
	if (c.Server.TLSCertFile != "") != (c.Server.TLSKeyFile != "") {
		errs = append(errs, errors.New("server.tls_cert_file and server.tls_key_file must both be set to enable TLS"))
	}
	if !validLogLevels[c.Server.LogLevel] {
		errs = append(errs, fmt.Errorf("server.log_level must be one of debug, info, warn, error; got %q", c.Server.LogLevel))
	}
	if len(c.Databases) == 0 {
		errs = append(errs, errors.New("at least one database must be configured under 'databases'"))
	}

	seenLower := make(map[string]string, len(c.Databases))
	for _, alias := range c.SortedAliases() {
		db := c.Databases[alias]
		if !aliasPattern.MatchString(alias) {
			errs = append(errs, fmt.Errorf("database alias %q is invalid (must match %s)", alias, aliasPattern.String()))
		}
		lower := strings.ToLower(alias)
		if prev, exists := seenLower[lower]; exists {
			errs = append(errs, fmt.Errorf("duplicate database alias %q conflicts with %q (case-insensitive)", alias, prev))
		}
		seenLower[lower] = alias

		if db.Driver != "postgres" {
			errs = append(errs, fmt.Errorf("database %q: unsupported driver %q (only \"postgres\" is supported)", alias, db.Driver))
		}
		if strings.TrimSpace(db.Host) == "" {
			errs = append(errs, fmt.Errorf("database %q: host is required", alias))
		}
		if db.Port < 1 || db.Port > 65535 {
			errs = append(errs, fmt.Errorf("database %q: port must be between 1 and 65535, got %d", alias, db.Port))
		}
		if strings.TrimSpace(db.Database) == "" {
			errs = append(errs, fmt.Errorf("database %q: database name is required", alias))
		}
		if strings.TrimSpace(db.Username) == "" {
			errs = append(errs, fmt.Errorf("database %q: username is required", alias))
		}
		if db.MaxConnections < 1 {
			errs = append(errs, fmt.Errorf("database %q: max_connections must be positive, got %d", alias, db.MaxConnections))
		}
		if !validSSLModes[db.SSLMode] {
			errs = append(errs, fmt.Errorf("database %q: invalid ssl_mode %q", alias, db.SSLMode))
		}
		if strings.TrimSpace(db.PasswordEnv) == "" {
			errs = append(errs, fmt.Errorf("database %q: password_env is required", alias))
		} else {
			pw, ok := lookupEnv(db.PasswordEnv)
			if !ok {
				errs = append(errs, fmt.Errorf("database %q: environment variable %q is not set", alias, db.PasswordEnv))
			} else {
				db.password = pw
				c.Databases[alias] = db
			}
		}
	}

	return errors.Join(errs...)
}

// SortedAliases returns all configured database aliases in deterministic sorted order.
func (c *Config) SortedAliases() []string {
	aliases := make([]string, 0, len(c.Databases))
	for alias := range c.Databases {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	return aliases
}

package config

import (
	"strings"
	"testing"
	"time"
)

func mockEnv(values map[string]string) LookupEnvFunc {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func TestParseValidConfig(t *testing.T) {
	yamlCfg := `
server:
  host: "127.0.0.1"
  port: 55432
  max_connections: 100
  query_timeout: 60s
  read_only: true

databases:
  database1:
    driver: postgres
    host: localhost
    port: 5433
    database: database1
    username: postgres
    password_env: CROSSDB_DB1_PASSWORD
    schema: public
    max_connections: 10
  database2:
    driver: postgres
    host: localhost
    port: 5433
    database: database2
    username: postgres
    password_env: CROSSDB_DB2_PASSWORD
`
	env := mockEnv(map[string]string{
		"CROSSDB_DB1_PASSWORD": "super-secret-1",
		"CROSSDB_DB2_PASSWORD": "super-secret-2",
	})

	cfg, err := Parse(strings.NewReader(yamlCfg), env)
	if err != nil {
		t.Fatalf("Parse() unexpected error: %v", err)
	}

	if cfg.Server.Address() != "127.0.0.1:55432" {
		t.Errorf("got address %q, want 127.0.0.1:55432", cfg.Server.Address())
	}
	if cfg.Server.QueryTimeout != 60*time.Second {
		t.Errorf("got timeout %v, want 60s", cfg.Server.QueryTimeout)
	}
	if !cfg.Server.IsReadOnly() {
		t.Errorf("expected read_only to be true")
	}

	db1 := cfg.Databases["database1"]
	if db1.Password() != "super-secret-1" {
		t.Errorf("got password %q, want super-secret-1", db1.Password())
	}
	if strings.Contains(db1.String(), "super-secret-1") {
		t.Errorf("DatabaseConfig.String() leaked password: %s", db1.String())
	}

	db2 := cfg.Databases["database2"]
	if db2.Schema != "public" {
		t.Errorf("expected default schema 'public', got %q", db2.Schema)
	}
	if db2.MaxConnections != 10 {
		t.Errorf("expected default max_connections 10, got %d", db2.MaxConnections)
	}
	if db2.SSLMode != "prefer" {
		t.Errorf("expected default ssl_mode 'prefer', got %q", db2.SSLMode)
	}
}

func TestParseRejectsPlaintextPassword(t *testing.T) {
	yamlCfg := `
databases:
  database1:
    driver: postgres
    host: localhost
    port: 5433
    database: database1
    username: postgres
    password: "hardcoded_password"
    password_env: CROSSDB_DB1_PASSWORD
`
	env := mockEnv(map[string]string{"CROSSDB_DB1_PASSWORD": "secret"})

	_, err := Parse(strings.NewReader(yamlCfg), env)
	if err == nil {
		t.Fatal("expected error for plaintext password in YAML, got nil")
	}
	if !strings.Contains(err.Error(), "plaintext 'password'") {
		t.Errorf("expected plaintext password error, got: %v", err)
	}
}

func TestParseMissingEnvPassword(t *testing.T) {
	yamlCfg := `
databases:
  database1:
    driver: postgres
    host: localhost
    port: 5433
    database: database1
    username: postgres
    password_env: MISSING_ENV_VAR
`
	_, err := Parse(strings.NewReader(yamlCfg), mockEnv(map[string]string{}))
	if err == nil {
		t.Fatal("expected error when password_env is not set, got nil")
	}
	if !strings.Contains(err.Error(), "MISSING_ENV_VAR") {
		t.Errorf("expected error mentioning MISSING_ENV_VAR, got: %v", err)
	}
}

func TestParseValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		yamlCfg string
		wantErr string
	}{
		{
			name:    "no databases",
			yamlCfg: `server: { port: 55432 }`,
			wantErr: "at least one database",
		},
		{
			name: "unsupported driver",
			yamlCfg: `
databases:
  db1:
    driver: mysql
    host: localhost
    port: 3306
    database: app
    username: root
    password_env: PW
`,
			wantErr: "unsupported driver",
		},
		{
			name: "invalid port",
			yamlCfg: `
databases:
  db1:
    driver: postgres
    host: localhost
    port: 70000
    database: app
    username: postgres
    password_env: PW
`,
			wantErr: "port must be between",
		},
		{
			name: "invalid alias",
			yamlCfg: `
databases:
  "bad-alias":
    driver: postgres
    host: localhost
    port: 5433
    database: app
    username: postgres
    password_env: PW
`,
			wantErr: "is invalid",
		},
		{
			name: "case-insensitive duplicate aliases",
			yamlCfg: `
databases:
  Database1:
    driver: postgres
    host: localhost
    port: 5433
    database: app1
    username: postgres
    password_env: PW
  database1:
    driver: postgres
    host: localhost
    port: 5433
    database: app2
    username: postgres
    password_env: PW
`,
			wantErr: "duplicate database alias",
		},
	}

	env := mockEnv(map[string]string{"PW": "secret"})
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tc.yamlCfg), env)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("got error %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

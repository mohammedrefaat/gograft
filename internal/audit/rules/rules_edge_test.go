package rules_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"github.com/mohammedrefaat/gograft/internal/audit/rules"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRules_MetadataCoversAllEightRules(t *testing.T) {
	wantIDs := []string{
		rules.RuleSQLI,
		rules.RuleCMDI,
		rules.RuleWeakRand,
		rules.RuleBodyLimit,
		rules.RuleTLS,
		rules.RuleServer,
		rules.RuleSecret,
		rules.RuleWeakHash,
	}

	metas := rules.Metadata()
	require.Len(t, metas, 8)

	validSeverity := map[audit.Severity]bool{
		audit.SeverityHigh:   true,
		audit.SeverityMedium: true,
		audit.SeverityLow:    true,
		audit.SeverityInfo:   true,
	}
	validConfidence := map[audit.Confidence]bool{
		audit.ConfidenceHigh:   true,
		audit.ConfidenceMedium: true,
		audit.ConfidenceLow:    true,
	}

	for _, id := range wantIDs {
		meta, ok := metas[id]
		require.True(t, ok, "metadata missing rule %s", id)
		assert.Equal(t, id, meta.ID)
		assert.NotEmpty(t, meta.Title)
		assert.True(t, validSeverity[meta.Severity], "invalid severity %q for %s", meta.Severity, id)
		assert.True(t, validConfidence[meta.Confidence], "invalid confidence %q for %s", meta.Confidence, id)
		assert.Regexp(t, `^CWE-\d+$`, meta.CWE)
		assert.NotEmpty(t, meta.FixHint)
	}

	provider := rules.Provider()
	require.Len(t, provider.Analyzers, 8)
	require.Len(t, provider.Metadata, 8)
	assert.Equal(t, metas, provider.Metadata)

	names := make(map[string]bool, len(provider.Analyzers))
	for _, a := range provider.Analyzers {
		require.NotNil(t, a)
		assert.NotEmpty(t, a.Name)
		assert.NotEmpty(t, a.Doc)
		assert.False(t, names[a.Name], "duplicate analyzer name %s", a.Name)
		names[a.Name] = true
	}
}

func TestRules_SQLI_SqlTxAndConn(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "bad_tx_query_sprintf",
			src:  "package p\nimport (\"database/sql\"; \"fmt\")\nfunc f(tx *sql.Tx, id string) { _, _ = tx.Query(fmt.Sprintf(\"SELECT * FROM u WHERE id=%s\", id)) }\n",
			want: 1,
		},
		{
			name: "bad_tx_prepare_concat",
			src:  "package p\nimport \"database/sql\"\nfunc f(tx *sql.Tx, id string) { _, _ = tx.Prepare(\"SELECT * FROM u WHERE id=\" + id) }\n",
			want: 1,
		},
		{
			name: "bad_conn_exec_context_concat",
			src:  "package p\nimport (\"context\"; \"database/sql\")\nfunc f(ctx context.Context, c *sql.Conn, id string) { _, _ = c.ExecContext(ctx, \"DELETE FROM u WHERE id=\"+id) }\n",
			want: 1,
		},
		{
			name: "bad_conn_query_row_context_builder",
			src:  "package p\nimport (\"context\"; \"database/sql\"; \"strings\")\nfunc f(ctx context.Context, c *sql.Conn, id string) { var b strings.Builder; b.WriteString(\"SELECT \"); b.WriteString(id); _ = c.QueryRowContext(ctx, b.String()) }\n",
			want: 1,
		},
		{
			name: "good_tx_parameterized",
			src:  "package p\nimport \"database/sql\"\nfunc f(tx *sql.Tx, id string) { _, _ = tx.Query(\"SELECT * FROM u WHERE id = ?\", id) }\n",
			want: 0,
		},
		{
			name: "good_conn_constant",
			src:  "package p\nimport (\"context\"; \"database/sql\")\nfunc f(ctx context.Context, c *sql.Conn) { _, _ = c.ExecContext(ctx, \"DELETE FROM u\") }\n",
			want: 0,
		},
		{
			name: "good_tx_prepare_constant",
			src:  "package p\nimport \"database/sql\"\nfunc f(tx *sql.Tx) { _, _ = tx.Prepare(\"SELECT 1\") }\n",
			want: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := runRuleOnSrc(t, rules.RuleSQLI, tc.src)
			assert.Len(t, rep.Findings, tc.want)
		})
	}
}

func TestRules_SQLI_SQLXAndGormNonMatchSafety(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte(`module example.com/sqlxedge

go 1.27

require (
	github.com/jmoiron/sqlx v0.0.0
	gorm.io/gorm v0.0.0
)

replace github.com/jmoiron/sqlx => ./fake_sqlx
replace gorm.io/gorm => ./fake_gorm
`), 0644))

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "fake_sqlx"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fake_sqlx", "go.mod"), []byte("module github.com/jmoiron/sqlx\n\ngo 1.27\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fake_sqlx", "sqlx.go"), []byte(`package sqlx

type DB struct{}
type Tx struct{}
type Conn struct{}

func (*DB) Query(q string, args ...any) error                     { return nil }
func (*DB) Exec(q string, args ...any) error                      { return nil }
func (*DB) Get(dest any, q string, args ...any) error             { return nil }
func (*DB) Select(dest any, q string, args ...any) error          { return nil }
func (*DB) GetContext(ctx any, dest any, q string, args ...any) error    { return nil }
func (*DB) SelectContext(ctx any, dest any, q string, args ...any) error { return nil }
func (*DB) QueryRowx(q string, args ...any) any                   { return nil }
func (*Tx) Query(q string, args ...any) error                     { return nil }
func (*Conn) Exec(q string, args ...any) error                    { return nil }
`), 0644))

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "fake_gorm"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fake_gorm", "go.mod"), []byte("module gorm.io/gorm\n\ngo 1.27\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fake_gorm", "gorm.go"), []byte(`package gorm

type DB struct{}

func (*DB) Raw(q string, args ...any) *DB { return nil }
func (*DB) Exec(q string, args ...any) error { return nil }
func (*DB) Where(q string, args ...any) *DB { return nil }
func (*DB) Find(dest any, args ...any) error { return nil }
`), 0644))

	src := `package sample

import (
	"context"
	"fmt"

	"github.com/jmoiron/sqlx"
	"gorm.io/gorm"
)

func sqlxBad(db *sqlx.DB, tx *sqlx.Tx, conn *sqlx.Conn, id string) {
	_ = db.Query(fmt.Sprintf("SELECT %s", id))
	_ = db.Get(nil, "SELECT * FROM u WHERE id="+id)
	_ = db.Select(nil, fmt.Sprintf("SELECT %s", id))
	_ = tx.Query("SELECT * FROM u WHERE id="+id)
	_ = conn.Exec("DELETE FROM u WHERE id="+id)
	_ = db.GetContext(context.Background(), nil, "SELECT "+id)
	_ = db.SelectContext(context.Background(), nil, fmt.Sprintf("SELECT %s", id))
}

func sqlxGood(db *sqlx.DB, id string) {
	_ = db.Query("SELECT * FROM u WHERE id = ?", id)
	_ = db.Get(nil, "SELECT * FROM u WHERE id = ?", id)
	_ = db.Select(nil, "SELECT 1")
	_ = db.QueryRowx("SELECT * FROM u WHERE id=" + id)
}

func gormBad(db *gorm.DB, id string) {
	_ = db.Raw("SELECT * FROM u WHERE id=" + id)
	_ = db.Exec(fmt.Sprintf("DELETE FROM u WHERE id=%s", id))
}

func gormGood(db *gorm.DB, id string) {
	_ = db.Raw("SELECT 1")
	_ = db.Exec("DELETE FROM u WHERE id = ?", id)
	_ = db.Where("id = ?", id)
	_ = db.Find(nil, "SELECT "+id)
}

type DB struct{}

func (*DB) Query(string, ...any) error { return nil }
func (*DB) Raw(string, ...any) *DB     { return nil }
func (*DB) Exec(string, ...any) error  { return nil }

func localNonMatch(db *DB, id string) {
	_ = db.Query(fmt.Sprintf("SELECT %s", id))
	_ = db.Raw("SELECT " + id)
	_ = db.Exec(fmt.Sprintf("DELETE %s", id))
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sample.go"), []byte(src), 0644))

	report, err := audit.Run(context.Background(), audit.RunConfig{
		Dir:       dir,
		Patterns:  []string{"./..."},
		Analyzers: rules.All(),
		Metadata:  rules.Metadata(),
	})
	require.NoError(t, err)

	var matched []audit.Finding
	for _, f := range report.Findings {
		if f.RuleID == rules.RuleSQLI {
			matched = append(matched, f)
		}
	}
	assert.Len(t, matched, 9, "7 sqlx findings + 2 gorm findings; safe and local non-match code must not trigger")
}

func TestRules_CMDI_PowerShell(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "bad_powershell_command",
			src:  "package p\nimport \"os/exec\"\nfunc f(arg string) { _ = exec.Command(\"powershell\", \"-Command\", \"Get-ChildItem \"+arg) }\n",
			want: 1,
		},
		{
			name: "bad_powershell_exe_path_case_insensitive_flag",
			src: `package p
import "os/exec"
func f(arg string) { _ = exec.Command("C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe", "-command", "echo "+arg) }
`,
			want: 1,
		},
		{
			name: "bad_pwsh_context",
			src:  "package p\nimport (\"context\"; \"os/exec\")\nfunc f(ctx context.Context, arg string) { _ = exec.CommandContext(ctx, \"pwsh\", \"-Command\", \"Write-Output \"+arg) }\n",
			want: 1,
		},
		{
			name: "good_powershell_constant_script",
			src:  "package p\nimport \"os/exec\"\nfunc f() { _ = exec.Command(\"powershell\", \"-Command\", \"Get-Date\") }\n",
			want: 0,
		},
		{
			name: "good_powershell_other_flag",
			src:  "package p\nimport \"os/exec\"\nfunc f(script string) { _ = exec.Command(\"powershell\", \"-File\", script) }\n",
			want: 0,
		},
		{
			name: "good_powershell_missing_script_arg",
			src:  "package p\nimport \"os/exec\"\nfunc f() { _ = exec.Command(\"powershell\", \"-Command\") }\n",
			want: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := runRuleOnSrc(t, rules.RuleCMDI, tc.src)
			assert.Len(t, rep.Findings, tc.want)
		})
	}
}

func TestRules_Secret_PlaceholderFiltering(t *testing.T) {
	tests := []struct {
		name    string
		literal string
		want    int
	}{
		{name: "changeme", literal: "changeme-local-value", want: 0},
		{name: "example", literal: "example-secret-123", want: 0},
		{name: "placeholder", literal: "placeholder-token", want: 0},
		{name: "your dash", literal: "your-secret-here", want: 0},
		{name: "your underscore", literal: "your_api_key_12345", want: 0},
		{name: "todo", literal: "TODO_replace_this", want: 0},
		{name: "xxx", literal: "xxxxxxxxxxxx", want: 0},
		{name: "angle brackets", literal: "<insert-secret>", want: 0},
		{name: "env interpolation", literal: "${DB_PASSWORD}", want: 0},
		{name: "dummy", literal: "dummy-credential-1", want: 0},
		{name: "redacted", literal: "redacted-secret-1", want: 0},
		{name: "test-secret", literal: "test-secret-value", want: 0},
		{name: "fake", literal: "fake-token-value", want: 0},
		{name: "placeholder case insensitive", literal: "CHANGEME-NOW-VALUE", want: 0},
		{name: "too short", literal: "abc123", want: 0},
		{name: "short secret named value below floor", literal: "shortpass1", want: 0},
		{name: "real credential", literal: "SuperSecretProd99!", want: 1},
		{name: "another real credential", literal: "another-real-password-42", want: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := "package p\nvar db_password = \"" + tc.literal + "\"\n"
			rep := runRuleOnFile(t, rules.RuleSecret, "cfg.go", src)
			assert.Len(t, rep.Findings, tc.want)
		})
	}
}

func TestRules_Server_EdgeCases(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "empty server literal",
			src:  "package p\nimport \"net/http\"\nvar s = http.Server{}\n",
			want: 1,
		},
		{
			name: "pointer server literal",
			src:  "package p\nimport \"net/http\"\nvar s = &http.Server{}\n",
			want: 1,
		},
		{
			name: "read header timeout zero value is flagged",
			src:  "package p\nimport (\"net/http\"; \"time\")\nvar s = &http.Server{ReadHeaderTimeout: time.Duration(0)}\n",
			want: 1,
		},
		{
			name: "server_method_listen_and_serve_not_flagged",
			src:  "package p\nimport \"net/http\"\nfunc f(s *http.Server) { _ = s.ListenAndServe() }\n",
			want: 0,
		},
		{
			name: "custom server type does not match",
			src:  "package p\ntype Server struct{ Addr string }\nvar s = Server{}\n",
			want: 0,
		},
		{
			name: "listen and serve tls bare call",
			src:  "package p\nimport \"net/http\"\nfunc f() { _ = http.ListenAndServeTLS(\":8443\", \"cert\", \"key\", nil) }\n",
			want: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := runRuleOnSrc(t, rules.RuleServer, tc.src)
			assert.Len(t, rep.Findings, tc.want)
		})
	}
}

func TestRules_TLS_EdgeCases(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "skip verify explicit false",
			src:  "package p\nimport \"crypto/tls\"\nvar c = tls.Config{InsecureSkipVerify: false}\n",
			want: 0,
		},
		{
			name: "skip verify non constant",
			src:  "package p\nimport \"crypto/tls\"\nfunc f(v bool) tls.Config { return tls.Config{InsecureSkipVerify: v} }\n",
			want: 0,
		},
		{
			name: "min version zero constant",
			src:  "package p\nimport \"crypto/tls\"\nvar c = tls.Config{MinVersion: 0}\n",
			want: 1,
		},
		{
			name: "min version non constant",
			src:  "package p\nimport \"crypto/tls\"\nfunc f(v uint16) tls.Config { return tls.Config{MinVersion: v} }\n",
			want: 0,
		},
		{
			name: "both insecure fields produce two findings",
			src:  "package p\nimport \"crypto/tls\"\nvar c = tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10}\n",
			want: 2,
		},
		{
			name: "tls12 with skip verify true",
			src:  "package p\nimport \"crypto/tls\"\nvar c = tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}\n",
			want: 1,
		},
		{
			name: "custom config type does not match",
			src:  "package p\ntype Config struct { InsecureSkipVerify bool; MinVersion uint16 }\nvar c = Config{InsecureSkipVerify: true, MinVersion: 0}\n",
			want: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := runRuleOnSrc(t, rules.RuleTLS, tc.src)
			assert.Len(t, rep.Findings, tc.want)
		})
	}
}

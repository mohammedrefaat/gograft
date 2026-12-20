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

func runRuleOnSrc(t *testing.T, ruleID, src string) audit.Report {
	t.Helper()
	return runRuleOnFile(t, ruleID, "sample.go", src)
}

func runRuleOnFile(t *testing.T, ruleID, filename, src string) audit.Report {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/ruletest\n\ngo 1.27\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, filename), []byte(src), 0644))

	report, err := audit.Run(context.Background(), audit.RunConfig{
		Dir:       dir,
		Patterns:  []string{"./..."},
		Analyzers: rules.All(),
		Metadata:  rules.Metadata(),
	})
	require.NoError(t, err)

	var matched []audit.Finding
	for _, f := range report.Findings {
		if f.RuleID == ruleID {
			matched = append(matched, f)
		}
	}
	report.Findings = matched
	report.Summary = audit.BuildSummary(matched, report.Suppressed)
	return report
}

func TestRules_SQLI(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "bad_sprintf",
			src:  "package p\nimport (\"database/sql\"; \"fmt\")\nfunc f(db *sql.DB, id string) { _, _ = db.Query(fmt.Sprintf(\"SELECT * FROM u WHERE id=%s\", id)) }\n",
			want: 1,
		},
		{
			name: "bad_concat",
			src:  "package p\nimport \"database/sql\"\nfunc f(db *sql.DB, id string) { _, _ = db.Exec(\"DELETE FROM u WHERE id=\" + id) }\n",
			want: 1,
		},
		{
			name: "bad_builder_context",
			src:  "package p\nimport (\"context\"; \"database/sql\"; \"strings\")\nfunc f(ctx context.Context, db *sql.DB, id string) { var b strings.Builder; b.WriteString(\"SELECT \"); b.WriteString(id); _ = db.QueryRowContext(ctx, b.String()) }\n",
			want: 1,
		},
		{
			name: "good_constant",
			src:  "package p\nimport \"database/sql\"\nfunc f(db *sql.DB) { _, _ = db.Query(\"SELECT 1\") }\n",
			want: 0,
		},
		{
			name: "good_parameterized",
			src:  "package p\nimport \"database/sql\"\nfunc f(db *sql.DB, id string) { _, _ = db.Query(\"SELECT * FROM u WHERE id = ?\", id) }\n",
			want: 0,
		},
		{
			name: "good_const_concat",
			src:  "package p\nimport \"database/sql\"\nconst tbl = \"users\"\nfunc f(db *sql.DB) { _, _ = db.Query(\"SELECT * FROM \" + tbl) }\n",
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

func TestRules_CMDI(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "bad_sh_c",
			src:  "package p\nimport \"os/exec\"\nfunc f(arg string) { _ = exec.Command(\"sh\", \"-c\", \"echo \"+arg) }\n",
			want: 1,
		},
		{
			name: "bad_bash_context",
			src:  "package p\nimport (\"context\"; \"os/exec\")\nfunc f(ctx context.Context, s string) { _ = exec.CommandContext(ctx, \"bash\", \"-c\", s) }\n",
			want: 1,
		},
		{
			name: "bad_cmd_c",
			src:  "package p\nimport \"os/exec\"\nfunc f(s string) { _ = exec.Command(\"cmd.exe\", \"/c\", s) }\n",
			want: 1,
		},
		{
			name: "good_direct_args",
			src:  "package p\nimport \"os/exec\"\nfunc f(arg string) { _ = exec.Command(\"echo\", arg) }\n",
			want: 0,
		},
		{
			name: "good_constant_script",
			src:  "package p\nimport \"os/exec\"\nfunc f() { _ = exec.Command(\"sh\", \"-c\", \"echo ok\") }\n",
			want: 0,
		},
		{
			name: "good_no_flag",
			src:  "package p\nimport \"os/exec\"\nfunc f(path string) { _ = exec.Command(\"sh\", path) }\n",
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

func TestRules_WeakRand(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "bad_token_func",
			src:  "package p\nimport \"math/rand\"\nfunc generateToken() int { return rand.Intn(100) }\n",
			want: 1,
		},
		{
			name: "bad_otp_var",
			src:  "package p\nimport \"math/rand\"\nvar otpCode = rand.Intn(999999)\n",
			want: 1,
		},
		{
			name: "bad_v2_secret",
			src:  "package p\nimport randv2 \"math/rand/v2\"\nfunc makeSecret() int { return randv2.IntN(1000) }\n",
			want: 1,
		},
		{
			name: "good_crypto_rand",
			src:  "package p\nimport \"crypto/rand\"\nfunc generateToken() int { b := make([]byte, 8); _, _ = rand.Read(b); return len(b) }\n",
			want: 0,
		},
		{
			name: "good_non_sensitive_func",
			src:  "package p\nimport \"math/rand\"\nfunc pickColor() int { return rand.Intn(3) }\n",
			want: 0,
		},
		{
			name: "good_jitter_var",
			src:  "package p\nimport \"math/rand\"\nvar retryJitter = rand.Intn(50)\n",
			want: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := runRuleOnSrc(t, rules.RuleWeakRand, tc.src)
			assert.Len(t, rep.Findings, tc.want)
		})
	}
}

func TestRules_BodyLimit(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "bad_readall",
			src:  "package p\nimport (\"io\"; \"net/http\")\nfunc h(w http.ResponseWriter, r *http.Request) { _, _ = io.ReadAll(r.Body) }\n",
			want: 1,
		},
		{
			name: "bad_json_decoder",
			src:  "package p\nimport (\"encoding/json\"; \"net/http\")\nfunc h(w http.ResponseWriter, r *http.Request) { var m map[string]any; _ = json.NewDecoder(r.Body).Decode(&m) }\n",
			want: 1,
		},
		{
			name: "bad_funclit",
			src:  "package p\nimport (\"io\"; \"net/http\")\nvar h = func(w http.ResponseWriter, r *http.Request) { _, _ = io.ReadAll(r.Body) }\n",
			want: 1,
		},
		{
			name: "good_maxbytes_readall",
			src:  "package p\nimport (\"io\"; \"net/http\")\nfunc h(w http.ResponseWriter, r *http.Request) { r.Body = http.MaxBytesReader(w, r.Body, 1024); _, _ = io.ReadAll(r.Body) }\n",
			want: 0,
		},
		{
			name: "good_maxbytes_decoder",
			src:  "package p\nimport (\"encoding/json\"; \"net/http\")\nfunc h(w http.ResponseWriter, r *http.Request) { r.Body = http.MaxBytesReader(w, r.Body, 1024); var m map[string]any; _ = json.NewDecoder(r.Body).Decode(&m) }\n",
			want: 0,
		},
		{
			name: "good_non_http_reader",
			src:  "package p\nimport \"io\"\nfunc f(rd io.Reader) { _, _ = io.ReadAll(rd) }\n",
			want: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := runRuleOnSrc(t, rules.RuleBodyLimit, tc.src)
			assert.Len(t, rep.Findings, tc.want)
		})
	}
}

func TestRules_TLS(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "bad_skip_verify",
			src:  "package p\nimport \"crypto/tls\"\nvar c = tls.Config{InsecureSkipVerify: true}\n",
			want: 1,
		},
		{
			name: "bad_tls10",
			src:  "package p\nimport \"crypto/tls\"\nvar c = tls.Config{MinVersion: tls.VersionTLS10}\n",
			want: 1,
		},
		{
			name: "bad_tls11",
			src:  "package p\nimport \"crypto/tls\"\nvar c = tls.Config{MinVersion: tls.VersionTLS11}\n",
			want: 1,
		},
		{
			name: "good_tls12",
			src:  "package p\nimport \"crypto/tls\"\nvar c = tls.Config{MinVersion: tls.VersionTLS12}\n",
			want: 0,
		},
		{
			name: "good_tls13",
			src:  "package p\nimport \"crypto/tls\"\nvar c = tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: false}\n",
			want: 0,
		},
		{
			name: "good_default",
			src:  "package p\nimport \"crypto/tls\"\nvar c = tls.Config{}\n",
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

func TestRules_Server(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "bad_missing_timeout",
			src:  "package p\nimport \"net/http\"\nvar s = &http.Server{Addr: \":8080\"}\n",
			want: 1,
		},
		{
			name: "bad_listen_and_serve",
			src:  "package p\nimport \"net/http\"\nfunc f() { _ = http.ListenAndServe(\":8080\", nil) }\n",
			want: 1,
		},
		{
			name: "bad_listen_and_serve_tls",
			src:  "package p\nimport \"net/http\"\nfunc f() { _ = http.ListenAndServeTLS(\":8443\", \"c\", \"k\", nil) }\n",
			want: 1,
		},
		{
			name: "good_with_timeout",
			src:  "package p\nimport (\"net/http\"; \"time\")\nvar s = &http.Server{Addr: \":8080\", ReadHeaderTimeout: 5 * time.Second}\n",
			want: 0,
		},
		{
			name: "good_value_with_timeout",
			src:  "package p\nimport (\"net/http\"; \"time\")\nvar s = http.Server{ReadHeaderTimeout: time.Second}\n",
			want: 0,
		},
		{
			name: "good_serve_call",
			src:  "package p\nimport (\"net\"; \"net/http\"; \"time\")\nfunc f(ln net.Listener) { s := &http.Server{ReadHeaderTimeout: time.Second}; _ = s.Serve(ln) }\n",
			want: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := runRuleOnSrc(t, rules.RuleServer, tc.src)
			assert.Len(t, rep.Findings, tc.want)
		})
	}
}

func TestRules_Secret(t *testing.T) {
	// Split tokens at runtime so secret scanners don't flag this test file.
	ghToken := "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyz"
	googleKey := "AIza" + "SyDaGmWKa4JsXZ-HjGw7ISLn_3namBGewQe"
	tests := []struct {
		name     string
		filename string
		src      string
		want     int
	}{
		{
			name:     "bad_github_token",
			filename: "cfg.go",
			src:      "package p\nvar x = \"" + ghToken + "\"\n",
			want:     1,
		},
		{
			name:     "bad_google_key",
			filename: "cfg.go",
			src:      "package p\nconst apiKey = \"" + googleKey + "\"\n",
			want:     1,
		},
		{
			name:     "bad_named_password",
			filename: "cfg.go",
			src:      "package p\nvar db_password = \"SuperSecretProd99!\"\n",
			want:     1,
		},
		{
			name:     "good_placeholder",
			filename: "cfg.go",
			src:      "package p\nvar db_password = \"changeme-local-value\"\n",
			want:     0,
		},
		{
			name:     "good_env",
			filename: "cfg.go",
			src:      "package p\nimport \"os\"\nvar db_password = os.Getenv(\"DB_PASSWORD\")\n",
			want:     0,
		},
		{
			name:     "good_test_file_skipped",
			filename: "cfg_test.go",
			src:      "package p\nvar db_password = \"SuperSecretProd99!\"\n",
			want:     0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := runRuleOnFile(t, rules.RuleSecret, tc.filename, tc.src)
			assert.Len(t, rep.Findings, tc.want)
		})
	}
}

func TestRules_WeakHash(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{
			name: "bad_md5_password",
			src:  "package p\nimport \"crypto/md5\"\nfunc f(password []byte) { _ = md5.Sum(password) }\n",
			want: 1,
		},
		{
			name: "bad_sha1_token",
			src:  "package p\nimport \"crypto/sha1\"\nfunc f(token []byte) { _ = sha1.Sum(token) }\n",
			want: 1,
		},
		{
			name: "bad_md5_secret_str",
			src:  "package p\nimport \"crypto/md5\"\nfunc f(userSecret string) { _ = md5.Sum([]byte(userSecret)) }\n",
			want: 1,
		},
		{
			name: "good_md5_checksum",
			src:  "package p\nimport \"crypto/md5\"\nfunc f(fileData []byte) { _ = md5.Sum(fileData) }\n",
			want: 0,
		},
		{
			name: "good_sha1_etag",
			src:  "package p\nimport \"crypto/sha1\"\nfunc f(bodyBytes []byte) { _ = sha1.Sum(bodyBytes) }\n",
			want: 0,
		},
		{
			name: "good_sha256_password",
			src:  "package p\nimport \"crypto/sha256\"\nfunc f(password []byte) { _ = sha256.Sum256(password) }\n",
			want: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep := runRuleOnSrc(t, rules.RuleWeakHash, tc.src)
			assert.Len(t, rep.Findings, tc.want)
		})
	}
}

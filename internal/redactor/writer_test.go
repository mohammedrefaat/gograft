package redactor

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteRedactedFile_And_Stream_ScrubSecrets(t *testing.T) {
	const (
		fakeAWS    = "AKIAIOSFODNN7EXAMPLE"
		fakeBearer = "superSecretBearerToken12345"
		fakeGH     = "ghp_1234567890abcdef1234567890abcdef1234"
		fakeStripe = "sk_test_fakekey123456789012345678"
		fakeAPIKey = "prod_secret_api_key_998877"
	)

	tests := []struct {
		name      string
		payload   string
		asJSON    bool
		forbidden []string
		wantSub   string
	}{
		{
			name:      "plain_text_aws_key",
			payload:   "FAIL: stdout=total=999 aws=" + fakeAWS + "\n",
			forbidden: []string{fakeAWS},
			wantSub:   "AKIA",
		},
		{
			name:      "plain_text_bearer_and_github_and_stripe",
			payload:   "Authorization: Bearer " + fakeBearer + " gh=" + fakeGH + " stripe=" + fakeStripe,
			forbidden: []string{fakeBearer, fakeGH, fakeStripe},
			wantSub:   "Bearer ",
		},
		{
			name:      "json_report_with_secrets_and_api_key_field",
			payload:   `{"status":"fail","api_key":"` + fakeAPIKey + `","output":"key=` + fakeAWS + `","auth":"Bearer ` + fakeBearer + `","count":9223372036854775807,"cmp":"a < b & c"}`,
			asJSON:    true,
			forbidden: []string{fakeAPIKey, fakeAWS, fakeBearer},
			wantSub:   "9223372036854775807",
		},
		{
			name:      "json_array_with_aws_key",
			payload:   `[{"actual":"` + fakeAWS + `"}]`,
			asJSON:    true,
			forbidden: []string{fakeAWS},
			wantSub:   "AKIA",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			outPath := filepath.Join(dir, "reports", "out.txt")

			var err error
			if tc.asJSON {
				err = WriteRedactedJSONFile(outPath, []byte(tc.payload), 0o644)
			} else {
				err = WriteRedactedFile(outPath, []byte(tc.payload), 0o644)
			}
			require.NoError(t, err)

			diskBytes, err := os.ReadFile(outPath)
			require.NoError(t, err)
			disk := string(diskBytes)

			var buf bytes.Buffer
			require.NoError(t, WriteRedactedBytes(&buf, []byte(tc.payload)))
			stream := buf.String()

			for _, secret := range tc.forbidden {
				assert.NotContains(t, disk, secret, "raw secret leaked to disk")
				assert.NotContains(t, stream, secret, "raw secret leaked to writer")
			}
			assert.Contains(t, disk, tc.wantSub)
			assert.Contains(t, stream, tc.wantSub)

			if tc.asJSON {
				assert.True(t, json.Valid(diskBytes), "redacted JSON output must remain valid JSON")
				if tc.name == "json_report_with_secrets_and_api_key_field" {
					assert.Contains(t, disk, "a < b & c", "HTML characters should not be escaped")
				}
			}

			// Verify determinism
			secondBytes, err := RedactBytes([]byte(tc.payload))
			require.NoError(t, err)
			assert.Equal(t, string(diskBytes), string(secondBytes))
		})
	}
}

func TestWriteRedactedFile_FailClosedAbortsWithoutWriting(t *testing.T) {
	const fakeAWS = "AKIAIOSFODNN7EXAMPLE"

	tests := []struct {
		name    string
		payload []byte
		useJSON bool
	}{
		{
			name:    "truncated_json",
			payload: []byte(`{"actual":"` + fakeAWS + `"`),
			useJSON: true,
		},
		{
			name:    "trailing_garbage_after_json",
			payload: []byte(`{"ok":true} {"leak":"` + fakeAWS + `"}`),
			useJSON: false,
		},
		{
			name:    "malformed_embedded_json_field",
			payload: []byte(`{"nested":"{\"secret\":\"` + fakeAWS + `\""}`),
			useJSON: true,
		},
		{
			name:    "non_json_passed_to_json_writer",
			payload: []byte("plain text " + fakeAWS),
			useJSON: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			newPath := filepath.Join(dir, "never-created", "report.json")

			var err error
			if tc.useJSON {
				err = WriteRedactedJSONFile(newPath, tc.payload, 0o644)
			} else {
				err = WriteRedactedFile(newPath, tc.payload, 0o644)
			}
			require.ErrorIs(t, err, ErrUnparseablePayload)
			assert.NoFileExists(t, newPath, "failed redaction must not create target file")
			assert.NoDirExists(t, filepath.Dir(newPath), "failed redaction must not create parent directory")

			// Pre-existing file must remain untouched
			existingPath := filepath.Join(dir, "existing.json")
			require.NoError(t, os.WriteFile(existingPath, []byte("original-safe-content"), 0o644))
			if tc.useJSON {
				err = WriteRedactedJSONFile(existingPath, tc.payload, 0o644)
			} else {
				err = WriteRedactedFile(existingPath, tc.payload, 0o644)
			}
			require.ErrorIs(t, err, ErrUnparseablePayload)
			got, readErr := os.ReadFile(existingPath)
			require.NoError(t, readErr)
			assert.Equal(t, "original-safe-content", string(got))

			// Stream writer must emit zero bytes on redaction failure
			var buf bytes.Buffer
			if tc.useJSON {
				_, err = New().RedactJSONIndented(tc.payload, "  ")
				require.ErrorIs(t, err, ErrUnparseablePayload)
			}
			if !tc.useJSON || tc.name != "non_json_passed_to_json_writer" {
				err = WriteRedactedBytes(&buf, tc.payload)
				require.ErrorIs(t, err, ErrUnparseablePayload)
				assert.Zero(t, buf.Len(), "failed redaction must write zero bytes to io.Writer")
			}
		})
	}
}

func TestRedactValueForDisplay_And_RedactLines(t *testing.T) {
	const (
		fakeAWS    = "AKIAIOSFODNN7EXAMPLE"
		fakeAPIKey = "super_secret_key_value_99"
	)
	r := New()

	display, err := r.RedactValueForDisplay(map[string]any{
		"api_key": fakeAPIKey,
		"msg":     "printed " + fakeAWS,
	})
	require.NoError(t, err)
	assert.NotContains(t, display, fakeAPIKey)
	assert.NotContains(t, display, fakeAWS)
	assert.Contains(t, display, "AKIA")

	nilDisplay, err := r.RedactValueForDisplay(nil)
	require.NoError(t, err)
	assert.Equal(t, "<nil>", nilDisplay)

	lines, err := RedactLines([]string{"ok", "leak=" + fakeAWS})
	require.NoError(t, err)
	require.Len(t, lines, 2)
	assert.Equal(t, "ok", lines[0])
	assert.NotContains(t, lines[1], fakeAWS)
	assert.Contains(t, lines[1], "AKIA")

	var nilRed *Redactor
	_, err = nilRed.RedactBytes([]byte("x"))
	assert.Error(t, err)
	_, err = nilRed.RedactJSONIndented([]byte("{}"), "")
	assert.Error(t, err)
	err = nilRed.WriteRedactedString(&bytes.Buffer{}, "x")
	assert.Error(t, err)
	_, err = nilRed.RedactValueForDisplay("x")
	assert.Error(t, err)
}

func TestRedactJSON_SecretMismatchPaths(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		actual    string
		wantLeak  bool
		wantSubst bool
	}{
		{name: "api_key_path", path: "$.api_key", actual: "prod_secret_api_key_abc123", wantSubst: true},
		{name: "nested_password_path", path: "$.user.password", actual: "s3cur3P@ssword", wantSubst: true},
		{name: "header_auth_path", path: "headers.Authorization", actual: "opaque-token-value", wantSubst: true},
		{name: "array_client_secret", path: "$.items[0].client_secret", actual: "top_secret_value", wantSubst: true},
		{name: "signature_path", path: "$.signature", actual: "hmac_hex_value", wantSubst: true},
		{name: "missing_sentinel_preserved", path: "$.api_key", actual: "<missing>", wantSubst: false},
		{name: "non_secret_path_preserved", path: "$.total", actual: "total=999999", wantLeak: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{
				"path":     tc.path,
				"expected": "<missing>",
				"actual":   tc.actual,
			})
			require.NoError(t, err)

			redacted, err := RedactJSONBytes(raw, "  ")
			require.NoError(t, err)
			out := string(redacted)

			if tc.wantSubst {
				assert.NotContains(t, out, tc.actual)
			} else {
				assert.Contains(t, out, tc.actual)
			}
			if tc.wantLeak {
				assert.Contains(t, out, tc.actual)
			}
		})
	}
}

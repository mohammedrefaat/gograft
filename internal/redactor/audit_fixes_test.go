package redactor

import (
	"encoding/json"
	"testing"

	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedactCase_AuditA07_MissingFields(t *testing.T) {
	const (
		fakeAWS    = "AKIAIOSFODNN7EXAMPLE"
		fakeCustom = "secret1234"
		fakePEMMid = "MIIEpAIBAAKCAQEAsecretBody123456"
		fakeEmail  = "alice.ops@megacorp.internal"
		fakeEmail2 = "bob.sec@megacorp.internal"
		fakeDBPass = "dbSuperSecret99"
		fakeDotEnv = "myRawDotEnvVal987"
	)

	t.Run("redacts_all_missing_fields", func(t *testing.T) {
		r := New()
		c := &adapterkit.Case{
			SchemaVersion:  "v1",
			CaseID:         "audit-a07-001",
			UnitID:         "unit-a07",
			Kind:           adapterkit.KindHappy,
			SourceRevision: "deadbeef",
			Runtime:        "go1.27",
			CapturedAt:     "2026-12-26T15:00:00Z",
			Input: adapterkit.CaseInput{
				Files: map[string]string{
					".env":              "AWS_ACCESS_KEY_ID=" + fakeAWS + "\nDB_PASS=" + fakeDotEnv + "\n# comment\nEMPTY=\nQUOTED=\"myQuotedSecret\"\n",
					"config/.env.local": "CUSTOM_KEY=" + fakeCustom + "\n",
					"id_rsa":            "-----BEGIN RSA PRIVATE KEY-----\n" + fakePEMMid + "\n-----END RSA PRIVATE KEY-----",
					"credentials.txt":   "Authorization: Custom " + fakeCustom,
					"payload.json":      `{"api_key":"raw-file-api-key-99","signature":"sig_file_123"}`,
					"service.log":       "[WARN] " + fakeAWS + " detected",
				},
			},
			ExpectedOutput: adapterkit.CaseOutput{
				ErrorMessage: "auth failed for " + fakeAWS + " with Bearer rawErrBearer12345",
				Effects: []adapterkit.Effect{
					{
						Type:         "http",
						Order:        0,
						Target:       "https://user:" + fakeDBPass + "@out.internal/hook?k=" + fakeAWS,
						Headers:      map[string]string{"Authorization": "Custom " + fakeCustom, "X-Hub-Signature-256": "sha256=deadbeef"},
						EnvelopeFrom: fakeEmail,
						EnvelopeTo:   []string{fakeEmail2},
						Subject:      "expected alert " + fakeAWS,
					},
				},
			},
			Effects: []adapterkit.Effect{
				{
					Type:         "smtp",
					Order:        0,
					Target:       "https://svc:" + fakeDBPass + "@notify.internal/send?key=" + fakeAWS,
					Headers:      map[string]string{"Authorization": "Custom " + fakeCustom, "X-Signature-256": "sig_eff_1"},
					EnvelopeFrom: fakeEmail,
					EnvelopeTo:   []string{fakeEmail2, "cc " + fakeAWS},
					Subject:      "alert " + fakeAWS,
				},
			},
		}

		redacted, err := r.RedactCase(c)
		require.NoError(t, err)

		// Verify no raw secrets survive anywhere in the redacted case.
		forbidden := []string{
			fakeAWS,
			fakeCustom,
			fakePEMMid,
			fakeEmail,
			fakeEmail2,
			fakeDBPass,
			fakeDotEnv,
			"myQuotedSecret",
			"raw-file-api-key-99",
			"rawErrBearer12345",
		}
		for _, secret := range forbidden {
			assert.NotContains(t, redacted.Input.Files[".env"], secret)
			assert.NotContains(t, redacted.Input.Files["config/.env.local"], secret)
			assert.NotContains(t, redacted.Input.Files["id_rsa"], secret)
			assert.NotContains(t, redacted.Input.Files["credentials.txt"], secret)
			assert.NotContains(t, redacted.Input.Files["payload.json"], secret)
			assert.NotContains(t, redacted.Input.Files["service.log"], secret)
			assert.NotContains(t, redacted.ExpectedOutput.ErrorMessage, secret)
		}

		rawBytes, err := json.Marshal(redacted)
		require.NoError(t, err)
		for _, secret := range forbidden {
			assert.NotContains(t, string(rawBytes), secret, "secret %q leaked after RedactCase", secret)
		}

		// Verify format-preserving details.
		assert.Contains(t, redacted.Input.Files[".env"], "AWS_ACCESS_KEY_ID=AKIA")
		assert.Contains(t, redacted.Input.Files[".env"], "# comment")
		assert.Contains(t, redacted.Input.Files[".env"], "EMPTY=")
		assert.Contains(t, redacted.Input.Files[".env"], `QUOTED="`)
		assert.Contains(t, redacted.Input.Files["id_rsa"], "-----BEGIN RSA PRIVATE KEY-----")
		assert.Contains(t, redacted.Input.Files["service.log"], "[WARN] AKIA")
		assert.Contains(t, redacted.Effects[0].Headers["Authorization"], "Custom ")
		assert.Equal(t, "[unreplayable]", redacted.Effects[0].Headers["X-Signature-256"])
		assert.Contains(t, redacted.Effects[0].EnvelopeFrom, "@example.com")
		assert.Contains(t, redacted.Effects[0].EnvelopeTo[0], "@example.com")
		assert.Contains(t, redacted.ExpectedOutput.Effects[0].Headers["Authorization"], "Custom ")
		assert.Equal(t, "[unreplayable]", redacted.ExpectedOutput.Effects[0].Headers["X-Hub-Signature-256"])
		assert.Contains(t, redacted.UnreplayableFields, "effects[0].headers.X-Signature-256")
		assert.Contains(t, redacted.UnreplayableFields, "expected_output.effects[0].headers.X-Hub-Signature-256")
		assert.Contains(t, redacted.UnreplayableFields, "input.files.payload.json.signature")
	})

	t.Run("corrupt_json_file_fails_closed", func(t *testing.T) {
		r := New()
		c := &adapterkit.Case{
			Input: adapterkit.CaseInput{
				Files: map[string]string{
					"config.json": `{"api_key":"` + fakeAWS + `"`,
				},
			},
		}
		_, err := r.RedactCase(c)
		require.ErrorIs(t, err, ErrUnparseablePayload)
	})
}

func TestRedactValue_AuditA08_TypedCollections(t *testing.T) {
	const (
		fakeAWS    = "AKIAIOSFODNN7EXAMPLE"
		fakePass   = "superSecretPass99"
		fakeBearer = "rawBearerTok12345"
	)

	r := New()

	t.Run("map_string_string", func(t *testing.T) {
		in := map[string]string{
			"password":  fakePass,
			"token":     "opaque-tok-value",
			"message":   "leak=" + fakeAWS,
			"warn":      "[WARN] " + fakeAWS,
			"signature": "hmac_sig_val",
			"plain":     "hello",
		}
		outVal, unrep, err := r.RedactValue(in, "meta")
		require.NoError(t, err)
		out, ok := outVal.(map[string]string)
		require.True(t, ok, "expected map[string]string, got %T", outVal)
		assert.NotContains(t, out["password"], fakePass)
		assert.NotContains(t, out["token"], "opaque-tok-value")
		assert.NotContains(t, out["message"], fakeAWS)
		assert.Contains(t, out["message"], "AKIA")
		assert.NotContains(t, out["warn"], fakeAWS)
		assert.Contains(t, out["warn"], "[WARN] AKIA")
		assert.Equal(t, "[unreplayable]", out["signature"])
		assert.Contains(t, unrep, "meta.signature")
		assert.Equal(t, "hello", out["plain"])
	})

	t.Run("map_string_string_secret_sibling", func(t *testing.T) {
		in := map[string]string{
			"path":   "$.api_key",
			"actual": "opaque-secret-xyz",
		}
		outVal, _, err := r.RedactValue(in, "mismatch")
		require.NoError(t, err)
		out := outVal.(map[string]string)
		assert.NotContains(t, out["actual"], "opaque-secret-xyz")
	})

	t.Run("slice_string", func(t *testing.T) {
		in := []string{"ok", fakeAWS, "Authorization: Bearer " + fakeBearer}
		outVal, _, err := r.RedactValue(in, "args")
		require.NoError(t, err)
		out, ok := outVal.([]string)
		require.True(t, ok, "expected []string, got %T", outVal)
		require.Len(t, out, 3)
		assert.Equal(t, "ok", out[0])
		assert.NotContains(t, out[1], fakeAWS)
		assert.Contains(t, out[1], "AKIA")
		assert.NotContains(t, out[2], fakeBearer)
		assert.Contains(t, out[2], "Bearer ")
	})

	t.Run("byte_slice_json_and_text", func(t *testing.T) {
		jsonIn := []byte(`{"api_key":"` + fakeAWS + `","normal":"keep"}`)
		outVal, _, err := r.RedactValue(jsonIn, "body")
		require.NoError(t, err)
		out, ok := outVal.([]byte)
		require.True(t, ok, "expected []byte, got %T", outVal)
		assert.True(t, json.Valid(out))
		assert.NotContains(t, string(out), fakeAWS)
		assert.Contains(t, string(out), "keep")

		textIn := []byte("prefix " + fakeAWS)
		outText, _, err := r.RedactValue(textIn, "raw")
		require.NoError(t, err)
		assert.NotContains(t, string(outText.([]byte)), fakeAWS)
		assert.Contains(t, string(outText.([]byte)), "AKIA")

		brokenIn := []byte(`{"api_key":"sk-live-1234567890abcdef1234567890"`)
		_, _, err = r.RedactValue(brokenIn, "broken")
		require.ErrorIs(t, err, ErrUnparseablePayload)
	})

	t.Run("json_raw_message", func(t *testing.T) {
		rawIn := json.RawMessage(`{"password":"` + fakePass + `","ok":true}`)
		outVal, _, err := r.RedactValue(rawIn, "raw")
		require.NoError(t, err)
		out, ok := outVal.(json.RawMessage)
		require.True(t, ok, "expected json.RawMessage, got %T", outVal)
		assert.True(t, json.Valid(out))
		assert.NotContains(t, string(out), fakePass)
		assert.Contains(t, string(out), "true")
	})

	t.Run("redact_case_byte_slice_body", func(t *testing.T) {
		c := &adapterkit.Case{
			Input: adapterkit.CaseInput{
				Body: []byte(`{"api_key":"` + fakeAWS + `"}`),
			},
			ExpectedOutput: adapterkit.CaseOutput{
				Body: []byte("plain output " + fakeAWS),
			},
			Metadata: map[string]any{
				"tags": []string{"ok", fakeAWS},
				"kv":   map[string]string{"password": fakePass},
			},
		}
		redacted, err := r.RedactCase(c)
		require.NoError(t, err)
		assert.NotContains(t, string(redacted.Input.Body.([]byte)), fakeAWS)
		assert.NotContains(t, string(redacted.ExpectedOutput.Body.([]byte)), fakeAWS)
		assert.NotContains(t, redacted.Metadata["tags"].([]string)[1], fakeAWS)
		assert.NotContains(t, redacted.Metadata["kv"].(map[string]string)["password"], fakePass)
	})

	t.Run("nil_and_empty_collections", func(t *testing.T) {
		var nilMap map[string]string
		v, _, err := r.RedactValue(nilMap, "m")
		require.NoError(t, err)
		assert.Nil(t, v.(map[string]string))

		var nilSlice []string
		v, _, err = r.RedactValue(nilSlice, "s")
		require.NoError(t, err)
		assert.Nil(t, v.([]string))

		var nilBytes []byte
		v, _, err = r.RedactValue(nilBytes, "b")
		require.NoError(t, err)
		assert.Nil(t, v.([]byte))

		emptyBytes, _, err := r.RedactValue([]byte{}, "b")
		require.NoError(t, err)
		assert.Empty(t, emptyBytes.([]byte))
	})
}

func TestSubstitutePEM_AuditA09_SingleLineEscaped(t *testing.T) {
	const secretBody = "MIIEpAIBAAKCAQEA0Y1234567890secretKeyMaterial"
	r := New()

	cases := []struct {
		name        string
		input       string
		wantContain string
	}{
		{
			name:        "json_escaped_lf_in_raw_json",
			input:       `{"key":"-----BEGIN RSA PRIVATE KEY-----\n` + secretBody + `\n-----END RSA PRIVATE KEY-----"}`,
			wantContain: `\n`,
		},
		{
			name:        "json_escaped_crlf_in_raw_json",
			input:       `{"key":"-----BEGIN EC PRIVATE KEY-----\r\n` + secretBody + `\r\n-----END EC PRIVATE KEY-----"}`,
			wantContain: `\r\n`,
		},
		{
			name:        "double_escaped_lf",
			input:       `-----BEGIN RSA PRIVATE KEY-----\\n` + secretBody + `\\n-----END RSA PRIVATE KEY-----`,
			wantContain: `-----BEGIN RSA PRIVATE KEY-----`,
		},
		{
			name:        "multiline_lf",
			input:       "-----BEGIN RSA PRIVATE KEY-----\n" + secretBody + "\n-----END RSA PRIVATE KEY-----",
			wantContain: "\n",
		},
		{
			name:        "multiline_crlf",
			input:       "-----BEGIN RSA PRIVATE KEY-----\r\n" + secretBody + "\r\n-----END RSA PRIVATE KEY-----",
			wantContain: "\r\n",
		},
		{
			name:        "no_newline_single_line",
			input:       "-----BEGIN RSA PRIVATE KEY-----" + secretBody + "-----END RSA PRIVATE KEY-----",
			wantContain: "-----END RSA PRIVATE KEY-----",
		},
		{
			name:        "body_glued_to_footer",
			input:       `-----BEGIN RSA PRIVATE KEY-----\n` + secretBody + `-----END RSA PRIVATE KEY-----`,
			wantContain: "-----END RSA PRIVATE KEY-----",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := r.RedactString(tc.input)
			require.NoError(t, err)
			assert.NotContains(t, got, secretBody, "PEM secret material leaked")
			assert.NotContains(t, got, "secretKeyMaterial", "PEM secret tail leaked")
			assert.Contains(t, got, tc.wantContain)
		})
	}

	t.Run("direct_truncated_pem_fails_closed", func(t *testing.T) {
		got := SubstitutePEM("-----BEGIN RSA PRIVATE KEY-----" + secretBody)
		assert.NotContains(t, got, secretBody)
		assert.Equal(t, "[REDACTED-PEM]", got)
	})
}

func TestRedactValue_BracketedLogTextVsMalformedJSON(t *testing.T) {
	const (
		fakeAWS    = "AKIAIOSFODNN7EXAMPLE"
		fakeStripe = "sk_" + "live_" + "fakekey123456789012345678"
		fakeAnth   = "sk-live-1234567890abcdef1234567890"
	)

	r := New()
	rUnsafe := New(Options{UnsafeAllowUnredacted: true})

	plainBracketed := []struct {
		name      string
		input     string
		forbidden []string
		wantSub   string
	}{
		{
			name:      "warn_prefix_aws_key",
			input:     "[WARN] " + fakeAWS,
			forbidden: []string{fakeAWS},
			wantSub:   "[WARN] AKIA",
		},
		{
			name:      "error_prefix_bearer",
			input:     "[ERROR] Authorization: Bearer mySecretToken99999 failed",
			forbidden: []string{"mySecretToken99999"},
			wantSub:   "[ERROR] Authorization: Bearer ",
		},
		{
			name:    "gograft_sandbox_warning",
			input:   "[gograft] warning: running in best-effort sandbox mode",
			wantSub: "[gograft] warning:",
		},
		{
			name:      "timestamp_prefix_aws_key",
			input:     "[2026-12-26 15:00:00Z] leaked " + fakeAWS,
			forbidden: []string{fakeAWS},
			wantSub:   "[2026-12-26 15:00:00Z] leaked AKIA",
		},
		{
			name:      "info_prefix_embedded_json_secret",
			input:     `[INFO] {"api_key":"` + fakeAnth + `"}`,
			forbidden: []string{fakeAnth},
			wantSub:   "[INFO] ",
		},
		{
			name:    "standalone_bracket_tag",
			input:   "[WARN]",
			wantSub: "[WARN]",
		},
	}

	for _, tc := range plainBracketed {
		t.Run("plain_"+tc.name, func(t *testing.T) {
			outAny, _, err := r.RedactValue(map[string]any{"actual": tc.input}, "diff")
			require.NoError(t, err)
			got := outAny.(map[string]any)["actual"].(string)
			for _, f := range tc.forbidden {
				assert.NotContains(t, got, f)
			}
			assert.Contains(t, got, tc.wantSub)

			outStr, _, err := r.RedactValue(map[string]string{"actual": tc.input}, "diff")
			require.NoError(t, err)
			gotStr := outStr.(map[string]string)["actual"]
			for _, f := range tc.forbidden {
				assert.NotContains(t, gotStr, f)
			}
			assert.Contains(t, gotStr, tc.wantSub)

			outBytes, _, err := r.RedactValue([]byte(tc.input), "body")
			require.NoError(t, err)
			gotBytes := string(outBytes.([]byte))
			for _, f := range tc.forbidden {
				assert.NotContains(t, gotBytes, f)
			}
			assert.Contains(t, gotBytes, tc.wantSub)
		})
	}

	malformedJSON := []struct {
		name      string
		input     string
		forbidden []string
	}{
		{
			name:      "truncated_object_with_sk_live_secret",
			input:     `{"api_key":"` + fakeAnth,
			forbidden: []string{fakeAnth},
		},
		{
			name:      "truncated_object_with_stripe_secret",
			input:     `{"api_key":"` + fakeStripe,
			forbidden: []string{fakeStripe},
		},
		{
			name:  "broken_object_with_bracket",
			input: `{"corrupt": [`,
		},
		{
			name:      "truncated_array_of_objects",
			input:     `[{"api_key":"` + fakeAWS,
			forbidden: []string{fakeAWS},
		},
		{
			name:  "unclosed_string_array",
			input: `["secret", "other"`,
		},
		{
			name:  "unclosed_numeric_array",
			input: `[1, 2`,
		},
		{
			name:  "comma_array_syntax",
			input: `[1, 2, bad]`,
		},
		{
			name:  "valid_array_with_trailing_data",
			input: `[1] trailing`,
		},
		{
			name:  "empty_array_with_trailing_data",
			input: `[] trailing`,
		},
		{
			name:  "bare_open_bracket",
			input: `[`,
		},
		{
			name:      "truncated_literal_array",
			input:     `[true] extra ` + fakeAWS,
			forbidden: []string{fakeAWS},
		},
		{
			name:      "brace_prefixed_non_json",
			input:     `{WARN} ` + fakeAWS,
			forbidden: []string{fakeAWS},
		},
	}

	for _, tc := range malformedJSON {
		t.Run("fail_closed_"+tc.name, func(t *testing.T) {
			_, _, err := r.RedactValue(map[string]any{"payload": tc.input}, "meta")
			require.ErrorIs(t, err, ErrUnparseablePayload)

			// Under UnsafeAllowUnredacted, RedactString must still run and scrub detectable secrets.
			outUnsafe, _, err := rUnsafe.RedactValue(map[string]any{"payload": tc.input}, "meta")
			require.NoError(t, err)
			got := outUnsafe.(map[string]any)["payload"].(string)
			for _, f := range tc.forbidden {
				assert.NotContains(t, got, f, "secret leaked even under UnsafeAllowUnredacted fallback")
			}
		})
	}
}

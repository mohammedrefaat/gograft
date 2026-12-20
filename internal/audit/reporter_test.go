package audit_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"github.com/santhosh-tekuri/jsonschema/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sampleReport() audit.Report {
	findings := []audit.Finding{
		{
			RuleID:     "GA-SQLI",
			Severity:   audit.SeverityHigh,
			Confidence: audit.ConfidenceHigh,
			File:       "db.go",
			Line:       12,
			Col:        9,
			Message:    "query built with fmt.Sprintf",
			FixHint:    "use parameterized queries with placeholders",
			CWE:        "CWE-89",
		},
	}
	suppressed := []audit.SuppressedFinding{
		{
			Finding: audit.Finding{
				RuleID:     "GA-SERVER",
				Severity:   audit.SeverityMedium,
				Confidence: audit.ConfidenceHigh,
				File:       "srv.go",
				Line:       20,
				Col:        5,
				Message:    "http.Server missing ReadHeaderTimeout",
			},
			Reason: "internal unix socket test server",
		},
	}
	return audit.Report{
		SchemaVersion: audit.SchemaVersion,
		ToolVersion:   "0.2.0",
		Findings:      findings,
		Suppressed:    suppressed,
		Summary:       audit.BuildSummary(findings, suppressed),
	}
}

func TestJSONReporter_ValidatesAgainstSchema(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, audit.JSONReporter{}.Report(&buf, sampleReport()))

	schemaPath := filepath.Join("..", "..", "schemas", "v2", "audit.report.schema.json")
	schemaBytes, err := os.ReadFile(schemaPath)
	require.NoError(t, err)

	compiler := jsonschema.NewCompiler()
	require.NoError(t, compiler.AddResource("audit.report.schema.json", bytes.NewReader(schemaBytes)))
	schema, err := compiler.Compile("audit.report.schema.json")
	require.NoError(t, err)

	var doc any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &doc))
	require.NoError(t, schema.Validate(doc))
}

func TestConsoleReporter(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, audit.ConsoleReporter{}.Report(&buf, sampleReport()))
	out := buf.String()
	assert.Contains(t, out, "db.go:12:9 [GA-SQLI] high (high/CWE-89)")
	assert.Contains(t, out, "suppressed:")
	assert.Contains(t, out, "summary: total=1 high=1 medium=0 low=0 info=0 suppressed=1")

	buf.Reset()
	require.NoError(t, audit.ConsoleReporter{}.Report(&buf, audit.Report{}))
	assert.Contains(t, buf.String(), "0 findings")
}

func TestSARIFReporter(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, audit.SARIFReporter{ToolVersion: "0.2.0"}.Report(&buf, sampleReport()))

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &parsed))
	assert.Equal(t, "2.1.0", parsed["version"])
	runs := parsed["runs"].([]any)
	require.Len(t, runs, 1)
	results := runs[0].(map[string]any)["results"].([]any)
	require.Len(t, results, 2)

	first := results[0].(map[string]any)
	assert.Equal(t, "GA-SQLI", first["ruleId"])
	assert.Equal(t, "error", first["level"])

	second := results[1].(map[string]any)
	assert.Equal(t, "GA-SERVER", second["ruleId"])
	assert.NotEmpty(t, second["suppressions"])
}

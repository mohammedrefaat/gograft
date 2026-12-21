package mcp_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func auditCodeResultText(t *testing.T, resp *mcp.JSONRPCResponse) (string, bool) {
	t.Helper()
	raw, err := json.Marshal(resp.Result)
	require.NoError(t, err)
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	require.NoError(t, json.Unmarshal(raw, &res))
	require.NotEmpty(t, res.Content)
	return res.Content[0].Text, res.IsError
}

func writeGoModuleFile(t *testing.T, dir, filename, content string) {
	t.Helper()
	path := filepath.Join(dir, filename)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0644))
}

func TestMCP_AuditCode_InvalidJSONArguments(t *testing.T) {
	root := t.TempDir()
	srv := mcp.NewServer()
	srv.WorkspaceRoot = root

	tests := []struct {
		name string
		args string
	}{
		{name: "string_instead_of_object", args: `"not-an-object"`},
		{name: "array_instead_of_object", args: `[]`},
		{name: "number_instead_of_object", args: `123`},
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := sendMCPRequest(t, srv, &mcp.JSONRPCRequest{
				JSONRPC: "2.0",
				ID:      i + 1,
				Method:  "tools/call",
				Params: mustMarshal(mcp.ToolCallParams{
					Name:      "audit_code",
					Arguments: json.RawMessage(tc.args),
				}),
			})
			require.Nil(t, resp.Error)
			assert.True(t, containsIsError(resp.Result), "invalid audit_code arguments must return an error result")

			text, isErr := auditCodeResultText(t, resp)
			assert.True(t, isErr)
			assert.Contains(t, text, "invalid arguments")
		})
	}
}

func TestMCP_AuditCode_CleanDirectorySanitizedReport(t *testing.T) {
	root := t.TempDir()
	writeGoModuleFile(t, root, "go.mod", "module example.com/mcpclean\n\ngo 1.27\n")
	src := `package mcpclean

import "database/sql"

func Good(db *sql.DB, id string) {
	_, _ = db.Query("SELECT * FROM users WHERE id = ?", id)
}
`
	writeGoModuleFile(t, root, "clean.go", src)

	srv := mcp.NewServer()
	srv.WorkspaceRoot = root

	resp := sendMCPRequest(t, srv, &mcp.JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "tools/call",
		Params: mustMarshal(mcp.ToolCallParams{
			Name:      "audit_code",
			Arguments: mustMarshal(map[string]any{"dir": root}),
		}),
	})
	require.Nil(t, resp.Error)
	assert.False(t, containsIsError(resp.Result))

	text, isErr := auditCodeResultText(t, resp)
	assert.False(t, isErr)
	assert.Contains(t, text, "<<<UNTRUSTED_RECORDED_DATA")
	assert.Contains(t, text, "<<<END_UNTRUSTED_RECORDED_DATA>>>")
	assert.Contains(t, text, `"schema_version": "v2"`)
	assert.Contains(t, text, `"total": 0`)
	assert.Contains(t, text, `"findings": []`)
	assert.NotContains(t, text, "GA-")
}

func TestMCP_AuditCode_UnitIDResolvesModernSubdir(t *testing.T) {
	root := t.TempDir()
	writeGoModuleFile(t, root, "go.mod", "module example.com/mcpworkspace\n\ngo 1.27\n")
	writeGoModuleFile(t, root, "root.go", "package mcpworkspace\n\nfunc Root() int { return 1 }\n")

	modernUnit := filepath.Join(root, "modern", "billing")
	writeGoModuleFile(t, modernUnit, "go.mod", "module example.com/billing\n\ngo 1.27\n")
	badSrc := `package billing

import (
	"database/sql"
	"fmt"
)

func Bad(db *sql.DB, id string) {
	_, _ = db.Query(fmt.Sprintf("SELECT * FROM invoices WHERE id=%s", id))
}
`
	writeGoModuleFile(t, modernUnit, "bad.go", badSrc)

	srv := mcp.NewServer()
	srv.WorkspaceRoot = root

	tests := []struct {
		name        string
		unitID      string
		wantFinding bool
	}{
		{name: "unit_id_resolves_modern_subdir", unitID: "billing", wantFinding: true},
		{name: "no_unit_id_audits_root", unitID: "", wantFinding: false},
		{name: "missing_unit_id_falls_back_to_root", unitID: "unknown", wantFinding: false},
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{"dir": root}
			if tc.unitID != "" {
				args["unit_id"] = tc.unitID
			}
			resp := sendMCPRequest(t, srv, &mcp.JSONRPCRequest{
				JSONRPC: "2.0",
				ID:      i + 1,
				Method:  "tools/call",
				Params: mustMarshal(mcp.ToolCallParams{
					Name:      "audit_code",
					Arguments: mustMarshal(args),
				}),
			})
			require.Nil(t, resp.Error)
			assert.False(t, containsIsError(resp.Result))

			text, isErr := auditCodeResultText(t, resp)
			assert.False(t, isErr)
			assert.Contains(t, text, "<<<UNTRUSTED_RECORDED_DATA")
			if tc.wantFinding {
				assert.Contains(t, text, "GA-SQLI")
				assert.Contains(t, text, `"total": 1`)
			} else {
				assert.NotContains(t, text, "GA-SQLI")
				assert.Contains(t, text, `"total": 0`)
			}
		})
	}
}

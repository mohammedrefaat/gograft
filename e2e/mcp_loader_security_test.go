package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/mcp"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mcpRPCResponse is a typed helper for decoding JSON-RPC 2.0 MCP responses.
type mcpRPCResponse struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      any               `json:"id"`
	Result  json.RawMessage   `json:"result,omitempty"`
	Error   *mcp.JSONRPCError `json:"error,omitempty"`
}

// sendMCPRequest sends a single raw JSON-RPC line to srv and returns the decoded response.
func sendMCPRequest(t *testing.T, srv *mcp.Server, rawLine string) mcpRPCResponse {
	t.Helper()
	var out bytes.Buffer
	err := srv.Serve(context.Background(), strings.NewReader(rawLine+"\n"), &out)
	require.NoError(t, err)
	require.NotEmpty(t, strings.TrimSpace(out.String()), "expected non-empty JSON-RPC response for %s", rawLine)

	var resp mcpRPCResponse
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp), "invalid JSON-RPC response: %s", out.String())
	return resp
}

// callMCPTool invokes tools/call on srv and returns the JSON-RPC response and optional ToolCallResult.
func callMCPTool(t *testing.T, srv *mcp.Server, id int, toolName string, args any) (mcpRPCResponse, *mcp.ToolCallResult) {
	t.Helper()
	argsBytes, err := json.Marshal(args)
	require.NoError(t, err)
	paramsBytes, err := json.Marshal(mcp.ToolCallParams{
		Name:      toolName,
		Arguments: argsBytes,
	})
	require.NoError(t, err)
	reqBytes, err := json.Marshal(mcp.JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  "tools/call",
		Params:  paramsBytes,
	})
	require.NoError(t, err)

	resp := sendMCPRequest(t, srv, string(reqBytes))
	if resp.Error != nil || len(resp.Result) == 0 {
		return resp, nil
	}
	var tcRes mcp.ToolCallResult
	require.NoError(t, json.Unmarshal(resp.Result, &tcRes))
	return resp, &tcRes
}

// assertMCPRejected asserts that an MCP tool call was rejected either via JSON-RPC error or ToolCallResult.IsError.
func assertMCPRejected(t *testing.T, resp mcpRPCResponse, tcRes *mcp.ToolCallResult, contextMsg string) string {
	t.Helper()
	if resp.Error != nil {
		return resp.Error.Message
	}
	require.NotNil(t, tcRes, "%s: expected error or ToolCallResult", contextMsg)
	assert.True(t, tcRes.IsError, "%s: expected IsError=true, got content=%+v", contextMsg, tcRes.Content)
	if len(tcRes.Content) > 0 {
		return tcRes.Content[0].Text
	}
	return ""
}

func TestE2E_Area3_MCPProtocolHandshakeAndHappyPathTools(t *testing.T) {
	wsDir, _ := newGitWorkspace(t)
	store, err := state.InitializeWorkspace(wsDir, "mcp-happy-e2e", "go")
	require.NoError(t, err)

	// Add a Ready unit so claim_unit and inspect_unit succeed
	unit := &adapterkit.Unit{
		SchemaVersion:   adapterkit.SchemaVersionV2,
		ID:              "pkg-math",
		Name:            "pkg-math",
		State:           adapterkit.StateReady,
		EvidenceProfile: adapterkit.ProfileReplay,
	}
	require.NoError(t, store.SaveUnit(unit))
	manifest, err := store.GetManifest()
	require.NoError(t, err)
	manifest.Units = []string{"pkg-math"}
	require.NoError(t, store.SaveManifest(manifest))

	srv := mcp.NewServer()
	srv.WorkspaceRoot = wsDir

	// 1. initialize
	initResp := sendMCPRequest(t, srv, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	require.Nil(t, initResp.Error)
	assert.Contains(t, string(initResp.Result), "protocolVersion")

	// 2. ping
	pingResp := sendMCPRequest(t, srv, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	require.Nil(t, pingResp.Error)

	// 3. tools/list — verify exact 15 standard tools
	listResp := sendMCPRequest(t, srv, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	require.Nil(t, listResp.Error)
	var listPayload struct {
		Tools []mcp.Tool `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(listResp.Result, &listPayload))
	assert.Len(t, listPayload.Tools, 15, "MCP server must expose exactly 15 agent tools")

	// 4. status
	resp, tcRes := callMCPTool(t, srv, 4, "status", map[string]any{"dir": wsDir})
	require.Nil(t, resp.Error)
	require.NotNil(t, tcRes)
	assert.False(t, tcRes.IsError)
	assert.Contains(t, tcRes.Content[0].Text, "pkg-math")

	// 5. claim_unit
	resp, tcRes = callMCPTool(t, srv, 5, "claim_unit", map[string]any{
		"unit_id": "pkg-math",
		"actor":   "e2e-agent",
		"dir":     wsDir,
	})
	require.Nil(t, resp.Error)
	require.NotNil(t, tcRes)
	assert.False(t, tcRes.IsError)

	updated, err := store.GetUnit("pkg-math")
	require.NoError(t, err)
	assert.Equal(t, adapterkit.StateInProgress, updated.State)

	// 6. inspect_unit
	resp, tcRes = callMCPTool(t, srv, 6, "inspect_unit", map[string]any{
		"unit_id": "pkg-math",
		"dir":     wsDir,
	})
	require.Nil(t, resp.Error)
	require.NotNil(t, tcRes)
	assert.False(t, tcRes.IsError)
	assert.Contains(t, tcRes.Content[0].Text, "pkg-math")

	// 7. handoff writes HANDOFF.md inside WorkspaceRoot
	resp, tcRes = callMCPTool(t, srv, 7, "handoff", map[string]any{
		"summary":    "Ported pkg-math",
		"next_steps": "Run gate and verify",
		"dir":        wsDir,
	})
	require.Nil(t, resp.Error)
	require.NotNil(t, tcRes)
	assert.False(t, tcRes.IsError)

	handoffBytes, err := os.ReadFile(filepath.Join(wsDir, "HANDOFF.md"))
	require.NoError(t, err)
	assert.Contains(t, string(handoffBytes), "Ported pkg-math")
}

func TestE2E_Area3_MCPProtocolValidationAndMalformedRequests(t *testing.T) {
	wsDir := t.TempDir()
	srv := mcp.NewServer()
	srv.WorkspaceRoot = wsDir

	tests := []struct {
		name         string
		rawRequest   string
		wantErrCode  int
		wantToolFail bool
	}{
		{
			name:        "malformed JSON returns ParseError -32700",
			rawRequest:  `{"jsonrpc":"2.0","id":1,"method":`,
			wantErrCode: mcp.CodeParseError,
		},
		{
			name:        "invalid jsonrpc version returns InvalidRequest -32600",
			rawRequest:  `{"jsonrpc":"1.0","id":2,"method":"ping"}`,
			wantErrCode: mcp.CodeInvalidRequest,
		},
		{
			name:        "unknown method returns MethodNotFound -32601",
			rawRequest:  `{"jsonrpc":"2.0","id":3,"method":"does/not/exist"}`,
			wantErrCode: mcp.CodeMethodNotFound,
		},
		{
			name:        "invalid tools/call params type returns InvalidParams -32602",
			rawRequest:  `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":"bad-params"}`,
			wantErrCode: mcp.CodeInvalidParams,
		},
		{
			name:        "unknown tool returns MethodNotFound -32601",
			rawRequest:  `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nonexistent_tool","arguments":{}}}`,
			wantErrCode: mcp.CodeMethodNotFound,
		},
		{
			name:         "missing required unit_id in claim_unit returns tool error",
			rawRequest:   `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"claim_unit","arguments":{}}}`,
			wantToolFail: true,
		},
		{
			name:         "missing required target in verify_diff returns tool error",
			rawRequest:   `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"verify_diff","arguments":{"unit_id":"u1"}}}`,
			wantToolFail: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := sendMCPRequest(t, srv, tc.rawRequest)
			if tc.wantErrCode != 0 {
				require.NotNil(t, resp.Error, "expected JSON-RPC error code %d", tc.wantErrCode)
				assert.Equal(t, tc.wantErrCode, resp.Error.Code)
				return
			}
			if tc.wantToolFail {
				if resp.Error != nil {
					return
				}
				var tcRes mcp.ToolCallResult
				require.NoError(t, json.Unmarshal(resp.Result, &tcRes))
				assert.True(t, tcRes.IsError, "expected IsError=true for invalid tool args")
			}
		})
	}
}

func TestE2E_Area3_Security_PathTraversalSymlinkEscapeSSRFAndInjection(t *testing.T) {
	t.Run("path traversal in handoff dir is rejected and never writes outside WorkspaceRoot", func(t *testing.T) {
		parentDir := t.TempDir()
		wsDir := filepath.Join(parentDir, "workspace")
		outsideDir := filepath.Join(parentDir, "outside")
		require.NoError(t, os.MkdirAll(wsDir, 0755))
		require.NoError(t, os.MkdirAll(outsideDir, 0755))
		_, err := state.InitializeWorkspace(wsDir, "traversal-e2e", "go")
		require.NoError(t, err)

		srv := mcp.NewServer()
		srv.WorkspaceRoot = wsDir

		traversalPaths := []string{
			filepath.Join(wsDir, "..", "outside"),
			outsideDir,
			"../outside",
		}
		for i, badDir := range traversalPaths {
			resp, tcRes := callMCPTool(t, srv, 100+i, "handoff", map[string]any{
				"summary":    "escape attempt",
				"next_steps": "none",
				"dir":        badDir,
			})
			assertMCPRejected(t, resp, tcRes, "handoff path traversal "+badDir)
		}

		// Explicitly assert HANDOFF.md was never written outside workspace
		_, statErr := os.Stat(filepath.Join(outsideDir, "HANDOFF.md"))
		assert.True(t, os.IsNotExist(statErr), "HANDOFF.md must never be created outside WorkspaceRoot")
		_, statErrParent := os.Stat(filepath.Join(parentDir, "HANDOFF.md"))
		assert.True(t, os.IsNotExist(statErrParent), "HANDOFF.md must never be created in parent directory")
	})

	t.Run("path traversal in unit_id is rejected across inspect_unit and claim_unit", func(t *testing.T) {
		wsDir := t.TempDir()
		_, err := state.InitializeWorkspace(wsDir, "unit-traversal-e2e", "go")
		require.NoError(t, err)

		srv := mcp.NewServer()
		srv.WorkspaceRoot = wsDir

		badUnitIDs := []string{
			"../../etc/passwd",
			`..\..\windows\system32`,
			"../manifest",
		}
		for i, badID := range badUnitIDs {
			resp, tcRes := callMCPTool(t, srv, 200+i, "inspect_unit", map[string]any{
				"unit_id": badID,
				"dir":     wsDir,
			})
			assertMCPRejected(t, resp, tcRes, "inspect_unit traversal "+badID)

			resp, tcRes = callMCPTool(t, srv, 250+i, "claim_unit", map[string]any{
				"unit_id": badID,
				"actor":   "attacker",
				"dir":     wsDir,
			})
			assertMCPRejected(t, resp, tcRes, "claim_unit traversal "+badID)
		}
	})

	t.Run("symlink escape outside WorkspaceRoot is rejected in handoff", func(t *testing.T) {
		parentDir := t.TempDir()
		wsDir := filepath.Join(parentDir, "workspace")
		outsideDir := filepath.Join(parentDir, "outside")
		require.NoError(t, os.MkdirAll(wsDir, 0755))
		require.NoError(t, os.MkdirAll(outsideDir, 0755))
		_, err := state.InitializeWorkspace(wsDir, "symlink-e2e", "go")
		require.NoError(t, err)

		// Attempt to create a symlink inside workspace pointing outside
		linkDir := filepath.Join(wsDir, "escape-link")
		if err := os.Symlink(outsideDir, linkDir); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("skipping symlink test on Windows without symlink privilege: %v", err)
			}
			require.NoError(t, err)
		}

		srv := mcp.NewServer()
		srv.WorkspaceRoot = wsDir

		resp, tcRes := callMCPTool(t, srv, 300, "handoff", map[string]any{
			"summary":    "symlink escape",
			"next_steps": "none",
			"dir":        linkDir,
		})
		assertMCPRejected(t, resp, tcRes, "handoff via symlinked dir escaping WorkspaceRoot")

		_, statErr := os.Stat(filepath.Join(outsideDir, "HANDOFF.md"))
		assert.True(t, os.IsNotExist(statErr), "symlink escape must never write HANDOFF.md outside WorkspaceRoot")
	})

	t.Run("SSRF private/loopback HTTP destination is blocked by default (AllowNetwork=false)", func(t *testing.T) {
		wsDir := t.TempDir()
		store, err := state.InitializeWorkspace(wsDir, "ssrf-e2e", "go")
		require.NoError(t, err)
		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			SchemaVersion:   adapterkit.SchemaVersionV2,
			ID:              "ssrf-unit",
			Name:            "ssrf-unit",
			State:           adapterkit.StateInProgress,
			EvidenceProfile: adapterkit.ProfileReplay,
		}))

		var internalHits atomic.Int32
		internalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			internalHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"secret":"internal-metadata"}`))
		}))
		defer internalSrv.Close()

		srv := mcp.NewServer()
		srv.WorkspaceRoot = wsDir
		srv.AllowNetwork = false // default fail-closed

		// 1. record_cases against loopback 127.0.0.1 must be blocked
		resp, tcRes := callMCPTool(t, srv, 400, "record_cases", map[string]any{
			"unit_id": "ssrf-unit",
			"url":     internalSrv.URL + "/latest/meta-data",
			"dir":     wsDir,
		})
		errText := assertMCPRejected(t, resp, tcRes, "record_cases SSRF to 127.0.0.1")
		assert.Contains(t, strings.ToLower(errText), "private", "expected private/local destination rejection, got: %s", errText)
		assert.Equal(t, int32(0), internalHits.Load(), "blocked SSRF target must receive zero HTTP requests")

		// 2. Non-HTTP scheme (file://) must also be rejected
		resp, tcRes = callMCPTool(t, srv, 401, "record_cases", map[string]any{
			"unit_id": "ssrf-unit",
			"url":     "file:///etc/passwd",
			"dir":     wsDir,
		})
		assertMCPRejected(t, resp, tcRes, "record_cases non-HTTP scheme file://")
	})

	t.Run("command and argument injection attempts are rejected without executing shell payloads", func(t *testing.T) {
		wsDir := t.TempDir()
		store, err := state.InitializeWorkspace(wsDir, "cmdi-e2e", "go")
		require.NoError(t, err)
		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			SchemaVersion:   adapterkit.SchemaVersionV2,
			ID:              "cmdi-unit",
			Name:            "cmdi-unit",
			State:           adapterkit.StateInProgress,
			EvidenceProfile: adapterkit.ProfileReplay,
		}))

		// 1. OriginalSpec.Validate must reject shell wrappers and env KEY=VALUE smuggling
		shellSpecs := []*adapterkit.OriginalSpec{
			{Transport: adapterkit.OriginalTransportCLI, Cmd: []string{"sh", "-c", "echo pwned"}},
			{Transport: adapterkit.OriginalTransportCLI, Cmd: []string{"bash", "-c", "id"}},
			{Transport: adapterkit.OriginalTransportCLI, Cmd: []string{"cmd.exe", "/c", "whoami"}},
			{Transport: adapterkit.OriginalTransportCLI, Cmd: []string{"app"}, Cwd: "../../outside"},
			{Transport: adapterkit.OriginalTransportCLI, Cmd: []string{"app"}, EnvAllowlist: []string{"SECRET=leaked"}},
		}
		for _, spec := range shellSpecs {
			require.Error(t, spec.Validate(), "OriginalSpec %+v must be rejected", spec)
		}

		// 2. MCP record_cases with shell metacharacter injection must not execute injected command
		pwnFile := filepath.Join(wsDir, "pwned.txt")
		srv := mcp.NewServer()
		srv.WorkspaceRoot = wsDir

		resp, tcRes := callMCPTool(t, srv, 500, "record_cases", map[string]any{
			"unit_id": "cmdi-unit",
			"command": "nonexistent_bin; echo pwned > " + pwnFile,
			"dir":     wsDir,
		})
		assertMCPRejected(t, resp, tcRes, "record_cases command injection")

		_, statErr := os.Stat(pwnFile)
		assert.True(t, os.IsNotExist(statErr), "injected shell payload must never create %s", pwnFile)
	})
}

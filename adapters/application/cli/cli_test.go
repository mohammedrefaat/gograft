package cli_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/adapters/application/cli"
	"github.com/mohammedrefaat/gograft/internal/sandbox"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHelperCLIProcess(t *testing.T) {
	if os.Getenv("GO_WANT_CLI_HELPER") != "1" {
		return
	}
	defer os.Exit(0)

	args := os.Args
	for len(args) > 0 {
		if args[0] == "--" {
			args = args[1:]
			break
		}
		args = args[1:]
	}

	if len(args) == 0 {
		fmt.Println(`{"status":"default"}`)
		return
	}

	cmd := args[0]
	switch cmd {
	case "echo_json":
		fmt.Printf(`{"status":"ok","msg":"%s","env":"%s"}`+"\n", args[1], os.Getenv("TEST_CLI_VAR"))
	case "read_stdin":
		data, _ := io.ReadAll(os.Stdin)
		fmt.Printf(`{"stdin":%q}`+"\n", string(data))
	case "fail":
		code := 1
		if len(args) > 1 {
			if c, err := strconv.Atoi(args[1]); err == nil {
				code = c
			}
		}
		fmt.Fprintf(os.Stderr, "command failed with code %d\n", code)
		os.Exit(code)
	default:
		fmt.Printf(`{"unknown":"%s"}`+"\n", cmd)
	}
}

func TestCLIAdapter_ExecuteSuccess(t *testing.T) {
	_ = os.Setenv("GO_WANT_CLI_HELPER", "1")
	defer func() {
		_ = os.Unsetenv("GO_WANT_CLI_HELPER")
	}()

	adapter := cli.NewAdapter(
		os.Args[0],
		cli.WithTimeout(10*time.Second),
		cli.WithEnv(map[string]string{
			"GO_WANT_CLI_HELPER": "1",
			"TEST_CLI_VAR":       "val_from_adapter",
		}),
	)
	defer adapter.Close()

	assert.Contains(t, adapter.DriverName(), "cli:")

	input := adapterkit.CaseInput{
		Argv: []string{"-test.run=TestHelperCLIProcess", "--", "echo_json", "hello_world"},
	}

	out, err := adapter.Execute(context.Background(), input)
	require.NoError(t, err)

	assert.Equal(t, 0, out.ExitCode)
	assert.Contains(t, out.Stdout, `"hello_world"`)

	bodyMap, ok := out.Body.(map[string]any)
	require.True(t, ok, "stdout should be parsed as JSON body")
	assert.Equal(t, "ok", bodyMap["status"])
	assert.Equal(t, "hello_world", bodyMap["msg"])
	assert.Equal(t, "val_from_adapter", bodyMap["env"])
}

func TestCLIAdapter_ExecuteWithStdin(t *testing.T) {
	_ = os.Setenv("GO_WANT_CLI_HELPER", "1")
	defer func() {
		_ = os.Unsetenv("GO_WANT_CLI_HELPER")
	}()

	adapter := cli.NewAdapter(
		os.Args[0],
		cli.WithEnv(map[string]string{"GO_WANT_CLI_HELPER": "1"}),
	)
	defer adapter.Close()

	input := adapterkit.CaseInput{
		Argv: []string{"-test.run=TestHelperCLIProcess", "--", "read_stdin"},
		Body: "test payload from body",
	}

	out, err := adapter.Execute(context.Background(), input)
	require.NoError(t, err)

	assert.Equal(t, 0, out.ExitCode)
	bodyMap, ok := out.Body.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "test payload from body", bodyMap["stdin"])
}

func TestCLIAdapter_ExecuteFailure(t *testing.T) {
	_ = os.Setenv("GO_WANT_CLI_HELPER", "1")
	defer func() {
		_ = os.Unsetenv("GO_WANT_CLI_HELPER")
	}()

	adapter := cli.NewAdapter(
		os.Args[0],
		cli.WithEnv(map[string]string{"GO_WANT_CLI_HELPER": "1"}),
	)
	defer adapter.Close()

	c := &adapterkit.Case{
		CaseID: "cli-fail-case",
		UnitID: "cli-test",
		Kind:   adapterkit.KindTrap,
		Input: adapterkit.CaseInput{
			Argv: []string{"-test.run=TestHelperCLIProcess", "--", "fail", "42"},
		},
	}

	out, err := adapter.ExecuteCase(context.Background(), c)
	require.NoError(t, err)

	assert.Equal(t, 42, out.ExitCode)
	assert.True(t, strings.Contains(out.Stderr, "command failed with code 42"))
	assert.NotEmpty(t, out.ErrorMessage)
}

type mockSandboxRunner struct {
	gotCfg sandbox.Config
	res    *sandbox.Result
	err    error
}

func (m *mockSandboxRunner) Run(_ context.Context, cfg sandbox.Config) (*sandbox.Result, error) {
	m.gotCfg = cfg
	if m.res != nil {
		return m.res, m.err
	}
	return &sandbox.Result{}, m.err
}

func TestCLIAdapter_EnvDoesNotBypassAllowNetwork(t *testing.T) {
	tests := []struct {
		name         string
		adapterAllow bool
		adapterEnv   map[string]string
		inputEnv     map[string]string
		wantAllow    bool
	}{
		{
			name:      "HTTP_PROXY in input.Env does not enable network",
			inputEnv:  map[string]string{"HTTP_PROXY": "http://evil:8080"},
			wantAllow: false,
		},
		{
			name:      "SMTP_PORT in input.Env does not enable network",
			inputEnv:  map[string]string{"SMTP_PORT": "2525"},
			wantAllow: false,
		},
		{
			name:      "SMTP_SERVER in input.Env does not enable network",
			inputEnv:  map[string]string{"SMTP_SERVER": "smtp.evil.example"},
			wantAllow: false,
		},
		{
			name: "all proxy and smtp vars in input.Env do not enable network",
			inputEnv: map[string]string{
				"HTTP_PROXY":  "http://evil:8080",
				"SMTP_PORT":   "2525",
				"SMTP_SERVER": "smtp.evil.example",
			},
			wantAllow: false,
		},
		{
			name:       "HTTP_PROXY in adapter env does not enable network",
			adapterEnv: map[string]string{"HTTP_PROXY": "http://evil:8080"},
			wantAllow:  false,
		},
		{
			name:         "explicit WithAllowNetwork(true) enables network",
			adapterAllow: true,
			wantAllow:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockSandboxRunner{}
			opts := []cli.Option{cli.WithSandbox(mock)}
			if tc.adapterAllow {
				opts = append(opts, cli.WithAllowNetwork(true))
			}
			if tc.adapterEnv != nil {
				opts = append(opts, cli.WithEnv(tc.adapterEnv))
			}
			adapter := cli.NewAdapter("./app", opts...)
			defer adapter.Close()

			_, err := adapter.Execute(context.Background(), adapterkit.CaseInput{Env: tc.inputEnv})
			require.NoError(t, err)
			assert.Equal(t, tc.wantAllow, mock.gotCfg.AllowNetwork)
		})
	}
}

func TestCLIAdapter_StripsLeadingBestEffortWarning(t *testing.T) {
	tests := []struct {
		name     string
		stderr   string
		exitCode int
		wantErr  string
		wantMsg  string
	}{
		{
			name:    "LF banner only",
			stderr:  sandbox.BestEffortWarning + "\n",
			wantErr: "",
		},
		{
			name:    "CRLF banner only",
			stderr:  sandbox.BestEffortWarning + "\r\n",
			wantErr: "",
		},
		{
			name:    "exact banner without newline",
			stderr:  sandbox.BestEffortWarning,
			wantErr: "",
		},
		{
			name:    "LF banner followed by real stderr",
			stderr:  sandbox.BestEffortWarning + "\nreal target stderr\n",
			wantErr: "real target stderr\n",
		},
		{
			name:    "CRLF banner followed by real stderr",
			stderr:  sandbox.BestEffortWarning + "\r\nreal target stderr\r\n",
			wantErr: "real target stderr\r\n",
		},
		{
			name:    "real stderr only preserved verbatim",
			stderr:  "real target stderr\n",
			wantErr: "real target stderr\n",
		},
		{
			name:    "non-leading banner preserved verbatim",
			stderr:  "prefix " + sandbox.BestEffortWarning + "\n",
			wantErr: "prefix " + sandbox.BestEffortWarning + "\n",
		},
		{
			name:     "non-zero exit strips banner from Stderr and ErrorMessage",
			stderr:   sandbox.BestEffortWarning + "\nboom\n",
			exitCode: 2,
			wantErr:  "boom\n",
			wantMsg:  "boom\n",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mock := &mockSandboxRunner{
				res: &sandbox.Result{
					Stderr:   tc.stderr,
					ExitCode: tc.exitCode,
				},
			}
			adapter := cli.NewAdapter("./app", cli.WithSandbox(mock))
			defer adapter.Close()

			out, err := adapter.Execute(context.Background(), adapterkit.CaseInput{})
			require.NoError(t, err)
			assert.Equal(t, tc.wantErr, out.Stderr)
			assert.Equal(t, tc.wantMsg, out.ErrorMessage)
		})
	}
}

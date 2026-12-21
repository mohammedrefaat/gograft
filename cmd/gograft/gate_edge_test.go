package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLI_Gate_InvalidSecurityMode(t *testing.T) {
	dir := t.TempDir()

	tests := []struct {
		name string
		mode string
	}{
		{name: "unknown_mode", mode: "invalid"},
		{name: "unsupported_mode", mode: "blocking"},
		{name: "misspelled_strict", mode: "stric"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := runCLI([]string{
				"gate",
				"--unit", "billing",
				"--dir", dir,
				"--security", tc.mode,
			}, &stdout, &stderr)
			require.Error(t, err)
			assert.Equal(t, ExitCodeUsage, GetExitCode(err))
			assert.Contains(t, err.Error(), "invalid --security mode")
			assert.Contains(t, err.Error(), tc.mode)
		})
	}
}

package audit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSuppressions_CommaBlockAndReasons(t *testing.T) {
	fset := token.NewFileSet()
	src := `package p

//ga:ignore GA-SQLI,GA-CMDI reviewed SQL builder
var a = 1

/*ga:ignore GA-TLS allowlisted local dev*/
var b = 2

//ga:ignore GA-SERVER
var c = 3

//ga:ignore GA-SERVER    
var d = 4

/*ga:ignore GA-TLS*/
var e = 5
`
	file, err := parser.ParseFile(fset, "sample.go", src, parser.ParseComments)
	require.NoError(t, err)

	result := ParseSuppressions(fset, []*ast.File{nil}, nil)
	assert.Empty(t, result)

	parsed := ParseSuppressions(fset, []*ast.File{file}, func(string) string {
		return "pkg/sample.go"
	})
	require.Contains(t, parsed, "pkg/sample.go")
	byLine := parsed["pkg/sample.go"]

	require.Len(t, byLine, 2)
	require.Len(t, byLine[3], 2)
	assert.Equal(t, Suppression{
		RuleID: "GA-SQLI",
		File:   "pkg/sample.go",
		Line:   3,
		Reason: "reviewed SQL builder",
	}, byLine[3][0])
	assert.Equal(t, Suppression{
		RuleID: "GA-CMDI",
		File:   "pkg/sample.go",
		Line:   3,
		Reason: "reviewed SQL builder",
	}, byLine[3][1])

	require.Len(t, byLine[6], 1)
	assert.Equal(t, Suppression{
		RuleID: "GA-TLS",
		File:   "pkg/sample.go",
		Line:   6,
		Reason: "allowlisted local dev",
	}, byLine[6][0])

	// Directives without a non-empty reason must be rejected.
	for line, sups := range byLine {
		for _, sup := range sups {
			assert.NotEqual(t, "GA-SERVER", sup.RuleID, "line %d must not parse a reasonless directive", line)
		}
	}
}

func TestParseSuppressions_NilAndEdgeInputs(t *testing.T) {
	assert.Empty(t, ParseSuppressions(nil, nil, nil))

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "clean.go", "package p\n\n// ordinary comment\nvar x = 1\n", parser.ParseComments)
	require.NoError(t, err)
	assert.Empty(t, ParseSuppressions(fset, []*ast.File{file, nil}, nil))
}

func TestMatchSuppression(t *testing.T) {
	suppressions := map[string]map[int][]Suppression{
		"a.go": {
			5: {{RuleID: "GA-SQLI", File: "a.go", Line: 5, Reason: "same line"}},
			8: {{RuleID: "GA-CMDI", File: "a.go", Line: 8, Reason: "previous line"}},
			12: {
				{RuleID: "GA-SQLI", File: "a.go", Line: 12, Reason: "same line wins"},
				{RuleID: "GA-TLS", File: "a.go", Line: 12, Reason: "same line tls"},
			},
		},
		"sub/b.go": {
			10: {{RuleID: "GA-TLS", File: "sub/b.go", Line: 10, Reason: "slash normalized"}},
		},
	}

	tests := []struct {
		name       string
		finding    Finding
		wantOK     bool
		wantReason string
	}{
		{
			name:       "same line match",
			finding:    Finding{File: "a.go", Line: 5, RuleID: "GA-SQLI"},
			wantOK:     true,
			wantReason: "same line",
		},
		{
			name:       "previous line match",
			finding:    Finding{File: "a.go", Line: 9, RuleID: "GA-CMDI"},
			wantOK:     true,
			wantReason: "previous line",
		},
		{
			name:    "two lines before does not match",
			finding: Finding{File: "a.go", Line: 10, RuleID: "GA-CMDI"},
			wantOK:  false,
		},
		{
			name:       "case insensitive rule id",
			finding:    Finding{File: "a.go", Line: 5, RuleID: "ga-sqli"},
			wantOK:     true,
			wantReason: "same line",
		},
		{
			name:    "different rule id does not match",
			finding: Finding{File: "a.go", Line: 5, RuleID: "GA-TLS"},
			wantOK:  false,
		},
		{
			name:       "windows path normalized",
			finding:    Finding{File: `sub\b.go`, Line: 10, RuleID: "GA-TLS"},
			wantOK:     true,
			wantReason: "slash normalized",
		},
		{
			name:    "unknown file does not match",
			finding: Finding{File: "missing.go", Line: 5, RuleID: "GA-SQLI"},
			wantOK:  false,
		},
		{
			name:       "same line preferred over previous line",
			finding:    Finding{File: "a.go", Line: 12, RuleID: "GA-TLS"},
			wantOK:     true,
			wantReason: "same line tls",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sup, ok := matchSuppression(suppressions, tc.finding)
			assert.Equal(t, tc.wantOK, ok)
			if tc.wantOK {
				assert.Equal(t, tc.wantReason, sup.Reason)
			}
		})
	}
}

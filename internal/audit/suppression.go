package audit

import (
	"go/ast"
	"go/token"
	"regexp"
	"strings"
)

var ignoreDirectiveRe = regexp.MustCompile(`^\s*ga:ignore\s+([A-Za-z0-9_,-]+)(?:\s+(.*))?$`)

// ParseSuppressions extracts valid //ga:ignore <RULE-ID> <reason> directives from files.
// Directives without a non-empty reason are rejected and do not suppress findings.
func ParseSuppressions(fset *token.FileSet, files []*ast.File, relPath func(string) string) map[string]map[int][]Suppression {
	result := make(map[string]map[int][]Suppression)
	if fset == nil {
		return result
	}

	for _, file := range files {
		if file == nil {
			continue
		}
		for _, cg := range file.Comments {
			if cg == nil {
				continue
			}
			for _, c := range cg.List {
				text := strings.TrimPrefix(c.Text, "//")
				text = strings.TrimPrefix(text, "/*")
				text = strings.TrimSuffix(text, "*/")

				matches := ignoreDirectiveRe.FindStringSubmatch(text)
				if len(matches) < 3 {
					continue
				}
				reason := strings.TrimSpace(matches[2])
				if reason == "" {
					// Suppression strictly requires a non-empty justification reason.
					continue
				}

				pos := fset.Position(c.Pos())
				filePath := pos.Filename
				if relPath != nil {
					filePath = relPath(filePath)
				}
				filePath = normalizeSlash(filePath)

				rawRules := strings.Split(matches[1], ",")
				for _, r := range rawRules {
					ruleID := strings.TrimSpace(r)
					if ruleID == "" {
						continue
					}
					if result[filePath] == nil {
						result[filePath] = make(map[int][]Suppression)
					}
					result[filePath][pos.Line] = append(result[filePath][pos.Line], Suppression{
						RuleID: ruleID,
						File:   filePath,
						Line:   pos.Line,
						Reason: reason,
					})
				}
			}
		}
	}

	return result
}

// matchSuppression returns the matching Suppression (and true) if a finding on f.Line
// is suppressed by a directive on the same line or the immediately preceding line.
func matchSuppression(suppressions map[string]map[int][]Suppression, f Finding) (Suppression, bool) {
	byLine := suppressions[normalizeSlash(f.File)]
	if len(byLine) == 0 {
		return Suppression{}, false
	}
	for _, line := range []int{f.Line, f.Line - 1} {
		for _, sup := range byLine[line] {
			if strings.EqualFold(sup.RuleID, f.RuleID) {
				return sup, true
			}
		}
	}
	return Suppression{}, false
}

func normalizeSlash(p string) string {
	return strings.ReplaceAll(p, "\\", "/")
}

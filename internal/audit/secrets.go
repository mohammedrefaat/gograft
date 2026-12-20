package audit

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mohammedrefaat/gograft/internal/redactor"
)

// SecretHit records the location and category of a detected secret without storing its value.
type SecretHit struct {
	File       string        `json:"file"`
	Line       int           `json:"line"`
	Kind       redactor.Kind `json:"kind"`
	Confidence string        `json:"confidence"`
}

// SecretScanReport aggregates secret hits found across a directory tree.
type SecretScanReport struct {
	Root         string      `json:"root"`
	FilesScanned int         `json:"files_scanned"`
	Hits         []SecretHit `json:"hits"`
}

const maxSecretFileSize = 2 * 1024 * 1024

var skippedDirs = map[string]bool{
	".git":         true,
	".gograft":     true,
	"node_modules": true,
	"vendor":       true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	"dist":         true,
	"build":        true,
}

// ScanSecrets walks root and scans text files using internal/redactor.Detect.
// It never returns or prints the raw secret value.
func ScanSecrets(root string) (SecretScanReport, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return SecretScanReport{}, fmt.Errorf("resolve secret scan root %q: %w", root, err)
	}

	report := SecretScanReport{
		Root: absRoot,
		Hits: []SecretHit{},
	}

	err = filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != absRoot && skippedDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		// Require a regular file (skip symlinks, FIFOs, sockets, devices) and bound size.
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxSecretFileSize {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}

		report.FilesScanned++
		rel, err := filepath.Rel(absRoot, path)
		if err != nil {
			rel = path
		}
		rel = normalizeSlash(rel)

		content := string(data)
		// Run multiline PEM detection on the full file content so private key blocks
		// spanning multiple lines are never missed.
		for _, f := range redactor.Detect(content) {
			if f.Kind != redactor.KindPEM {
				continue
			}
			lineNo := 1 + strings.Count(content[:f.Start], "\n")
			report.Hits = append(report.Hits, SecretHit{
				File:       rel,
				Line:       lineNo,
				Kind:       f.Kind,
				Confidence: f.Confidence,
			})
		}

		scanner := bufio.NewScanner(bytes.NewReader(data))
		scanner.Buffer(make([]byte, 0, 64*1024), maxSecretFileSize+1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			for _, f := range redactor.Detect(line) {
				// Email addresses are PII, not source credentials.
				// PEM blocks are already recorded by the full-file pass above.
				if f.Kind == redactor.KindEmail || f.Kind == redactor.KindPEM {
					continue
				}
				report.Hits = append(report.Hits, SecretHit{
					File:       rel,
					Line:       lineNo,
					Kind:       f.Kind,
					Confidence: f.Confidence,
				})
			}
		}
		if err := scanner.Err(); err != nil {
			return fmt.Errorf("scan lines in %s: %w", rel, err)
		}
		return nil
	})
	if err != nil {
		return SecretScanReport{}, fmt.Errorf("scan secrets in %s: %w", absRoot, err)
	}

	sort.SliceStable(report.Hits, func(i, j int) bool {
		a, b := report.Hits[i], report.Hits[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Kind < b.Kind
	})

	return report, nil
}

// WriteSecretWarnings prints concise file:line warnings without secret values.
func WriteSecretWarnings(w io.Writer, report SecretScanReport) {
	if len(report.Hits) == 0 {
		return
	}
	fmt.Fprintf(w, "[WARN] %d potential secret(s) detected in %s (an agent that reads these files sends their content to its LLM provider):\n",
		len(report.Hits), strings.TrimSpace(report.Root))
	for _, h := range report.Hits {
		fmt.Fprintf(w, "  - %s:%d [%s/%s]\n", h.File, h.Line, h.Kind, h.Confidence)
	}
}

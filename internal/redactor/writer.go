package redactor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// defaultRedactor is the package-level fail-closed Redactor shared by the
// output helpers below.
var defaultRedactor = New()

// RedactString redacts detected secrets in s using the default fail-closed Redactor.
func RedactString(s string) (string, error) {
	redacted, _, err := defaultRedactor.RedactString(s)
	return redacted, err
}

// RedactBytes redacts detected secrets in data using the default fail-closed Redactor.
// If trimmed data starts with '{' or '[', it is treated as a single JSON document and
// redacted structurally (failing closed on malformed JSON).
func RedactBytes(data []byte) ([]byte, error) {
	return defaultRedactor.RedactBytes(data)
}

// RedactJSONBytes redacts a single JSON document using the default fail-closed Redactor,
// formatting with indent (or compactly when indent is empty).
func RedactJSONBytes(data []byte, indent string) ([]byte, error) {
	return defaultRedactor.RedactJSONIndented(data, indent)
}

// WriteRedactedFile redacts data using the default fail-closed Redactor and writes
// the result atomically (temp file -> fsync -> rename) to path.
// If redaction fails, nothing is created or modified at path.
func WriteRedactedFile(path string, data []byte, perm os.FileMode) error {
	return defaultRedactor.WriteRedactedFile(path, data, perm)
}

// WriteRedactedJSONFile redacts a single JSON document (pretty-printed) using the
// default fail-closed Redactor and writes it atomically to path.
// If redaction fails, nothing is created or modified at path.
func WriteRedactedJSONFile(path string, data []byte, perm os.FileMode) error {
	return defaultRedactor.WriteRedactedJSONFile(path, data, perm)
}

// WriteRedactedString redacts s using the default fail-closed Redactor before
// writing it to w. If redaction fails, nothing is written to w.
func WriteRedactedString(w io.Writer, s string) error {
	return defaultRedactor.WriteRedactedString(w, s)
}

// WriteRedactedBytes redacts data using the default fail-closed Redactor before
// writing it to w. If redaction fails, nothing is written to w.
func WriteRedactedBytes(w io.Writer, data []byte) error {
	return defaultRedactor.WriteRedactedBytes(w, data)
}

// RedactBytes redacts detected secrets in data. If trimmed data begins with '{' or '[',
// it is treated as a single JSON document and redacted structurally via RedactJSONIndented.
func (r *Redactor) RedactBytes(data []byte) ([]byte, error) {
	if r == nil {
		return nil, errors.New("redactor: nil receiver")
	}
	if len(data) == 0 {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		return r.RedactJSONIndented(data, "  ")
	}
	redacted, _, err := r.RedactString(string(data))
	if err != nil {
		return nil, err
	}
	return []byte(redacted), nil
}

// RedactJSONIndented redacts a single JSON document structurally while preserving
// integer precision (json.Decoder.UseNumber) and rejecting trailing tokens.
// When indent is non-empty, the output is pretty-printed with that indent.
func (r *Redactor) RedactJSONIndented(data []byte, indent string) ([]byte, error) {
	if r == nil {
		return nil, errors.New("redactor: nil receiver")
	}

	var parsed, extra any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		if !r.opts.UnsafeAllowUnredacted {
			return nil, fmt.Errorf("%w: invalid JSON syntax: %v", ErrUnparseablePayload, err)
		}
		redactedStr, _, redErr := r.RedactString(string(data))
		if redErr != nil {
			return nil, redErr
		}
		return []byte(redactedStr), nil
	}
	if err := dec.Decode(&extra); err != io.EOF {
		if !r.opts.UnsafeAllowUnredacted {
			return nil, fmt.Errorf("%w: trailing data after JSON document", ErrUnparseablePayload)
		}
		redactedStr, _, redErr := r.RedactString(string(data))
		if redErr != nil {
			return nil, redErr
		}
		return []byte(redactedStr), nil
	}

	redactedVal, _, err := r.RedactValue(parsed, "")
	if err != nil {
		return nil, err
	}

	out, err := marshalJSONNoEscape(redactedVal, indent)
	if err != nil {
		return nil, fmt.Errorf("failed to re-encode redacted JSON: %w", err)
	}
	return out, nil
}

func marshalJSONNoEscape(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent != "" {
		enc.SetIndent("", indent)
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// WriteRedactedFile redacts data and writes it atomically to path.
// On redaction failure it returns an error without creating directories or modifying path.
func (r *Redactor) WriteRedactedFile(path string, data []byte, perm os.FileMode) error {
	redacted, err := r.RedactBytes(data)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, redacted, perm)
}

// WriteRedactedJSONFile redacts a single JSON document (pretty-printed) and writes it
// atomically to path. On redaction failure it returns an error without creating
// directories or modifying path.
func (r *Redactor) WriteRedactedJSONFile(path string, data []byte, perm os.FileMode) error {
	redacted, err := r.RedactJSONIndented(data, "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, redacted, perm)
}

// WriteRedactedString redacts s before writing it to w.
// On redaction failure nothing is written to w.
func (r *Redactor) WriteRedactedString(w io.Writer, s string) error {
	if r == nil {
		return errors.New("redactor: nil receiver")
	}
	redacted, _, err := r.RedactString(s)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, redacted)
	return err
}

// WriteRedactedBytes redacts data before writing it to w.
// On redaction failure nothing is written to w.
func (r *Redactor) WriteRedactedBytes(w io.Writer, data []byte) error {
	redacted, err := r.RedactBytes(data)
	if err != nil {
		return err
	}
	_, err = w.Write(redacted)
	return err
}

// RedactValueForDisplay redacts an arbitrary Go value (maps, slices, strings) for
// terminal or error-message display.
func (r *Redactor) RedactValueForDisplay(v any) (string, error) {
	if r == nil {
		return "", errors.New("redactor: nil receiver")
	}
	if v == nil {
		return "<nil>", nil
	}
	redacted, _, err := r.RedactValue(v, "")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%v", redacted), nil
}

// IsSecretFieldPath reports whether the leaf segment of a JSON/header diff path
// (for example "$.api_key", "$.user.password", or "headers.Authorization")
// names a secret or signature field.
func IsSecretFieldPath(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	trimmed = strings.TrimPrefix(trimmed, "$.")
	trimmed = strings.TrimPrefix(trimmed, "$")
	parts := strings.Split(trimmed, ".")
	leaf := strings.TrimSpace(parts[len(parts)-1])
	if idx := strings.Index(leaf, "["); idx != -1 {
		leaf = leaf[:idx]
	}
	if leaf == "" {
		return false
	}
	return IsSecretFieldName(leaf) || IsSignatureOrMACField(leaf)
}

func redactSecretScalar(val any) any {
	switch s := val.(type) {
	case nil:
		return nil
	case string:
		if s == "" || s == "<missing>" {
			return s
		}
		return SubstituteToken("sec_"+s, "sec_")[4:]
	default:
		return "[redacted]"
	}
}

// RedactLines redacts each string in lines using the default fail-closed Redactor.
func RedactLines(lines []string) ([]string, error) {
	if lines == nil {
		return nil, nil
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		redacted, err := RedactString(line)
		if err != nil {
			return nil, fmt.Errorf("redact line %d: %w", i, err)
		}
		out[i] = redacted
	}
	return out, nil
}

func writeFileAtomic(targetPath string, data []byte, perm os.FileMode) error {
	if strings.TrimSpace(targetPath) == "" {
		return errors.New("redactor: target path must not be empty")
	}
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("redactor: create parent directory %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(targetPath)+".*.tmp")
	if err != nil {
		return fmt.Errorf("redactor: create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("redactor: write temp file %s: %w", tmpPath, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("redactor: sync temp file %s: %w", tmpPath, err)
	}
	if perm != 0 {
		_ = tmp.Chmod(perm)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("redactor: close temp file %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("redactor: rename temp file to %s: %w", targetPath, err)
	}
	cleanup = false
	return nil
}

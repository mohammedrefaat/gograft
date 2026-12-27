// Package redactor enforces fail-closed in-memory secret detection and
// format-preserving synthetic substitution before data reaches disk.
package redactor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

var (
	// ErrUnparseablePayload is returned when a payload declared as structured (e.g. JSON)
	// cannot be parsed, triggering fail-closed protection.
	ErrUnparseablePayload = errors.New("redactor: unparseable payload fails closed")

	// ErrHighConfidenceSecret is returned when an unexpected high-confidence secret is detected
	// in an unredactable context under fail-closed security.
	ErrHighConfidenceSecret = errors.New("redactor: unexpected high-confidence secret detected")
)

// Options configures the Redactor behavior.
type Options struct {
	// UnsafeAllowUnredacted bypasses fail-closed dropping on unparseable payloads.
	// Default is false (fail-closed security per ADR / Execution Rule 3).
	UnsafeAllowUnredacted bool
}

// Redactor performs in-memory secret redaction, format-preserving substitution,
// and unreplayable field marking.
type Redactor struct {
	opts Options
}

// New returns a new Redactor configured with the provided options.
func New(opts ...Options) *Redactor {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	return &Redactor{opts: o}
}

// RedactString processes arbitrary text, identifying and substituting known secret patterns.
func (r *Redactor) RedactString(s string) (string, []string, error) {
	if s == "" {
		return "", nil, nil
	}

	findings := Detect(s)
	if len(findings) == 0 {
		return s, nil, nil
	}

	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, f := range findings {
		if f.Start < last {
			continue
		}
		b.WriteString(s[last:f.Start])
		b.WriteString(substituteFinding(f.Kind, s[f.Start:f.End]))
		last = f.End
	}
	b.WriteString(s[last:])

	return b.String(), nil, nil
}

func substituteFinding(kind Kind, raw string) string {
	switch kind {
	case KindPEM:
		return SubstitutePEM(raw)
	case KindJWT:
		return SubstituteJWT(raw)
	case KindGitHubToken:
		return SubstituteToken(raw, raw[:4])
	case KindAWSAccessKey:
		return SubstituteToken(raw, "AKIA")
	case KindAWSSecretKey:
		return SubstituteToken("aws_"+raw, "aws_")[4:]
	case KindGoogleAPIKey:
		return SubstituteToken(raw, "AIza")
	case KindSendGridKey:
		return SubstituteToken(raw, "SG.")
	case KindNPMToken:
		return SubstituteToken(raw, "npm_")
	case KindTwilioKey:
		return SubstituteToken(raw, "SK")
	case KindStripeKey:
		prefixEnd := strings.Index(raw, "_")
		if prefixEnd != -1 && prefixEnd+5 < len(raw) {
			return SubstituteToken(raw, raw[:prefixEnd+6])
		}
		return SubstituteToken(raw, "sk_")
	case KindAnthropicKey:
		return SubstituteToken(raw, "sk-")
	case KindSlackToken:
		prefixEnd := strings.Index(raw, "-")
		if prefixEnd != -1 {
			return SubstituteToken(raw, raw[:prefixEnd+1])
		}
		return SubstituteToken(raw, "xox-")
	case KindURLCredential:
		return SubstituteToken("pwd_"+raw, "pwd_")[4:]
	case KindBearerToken:
		return SubstituteToken("tok_"+raw, "tok_")[4:]
	case KindBasicAuth:
		return SubstituteToken("bas_"+raw, "bas_")[4:]
	case KindCreditCard:
		return SubstituteCreditCard(raw)
	case KindGenericAssignment:
		return SubstituteToken("sec_"+raw, "sec_")[4:]
	case KindEmail:
		return SubstituteEmail(raw)
	default:
		return SubstituteToken("sec_"+raw, "sec_")[4:]
	}
}

// RedactHeaders redacts HTTP headers, substituting credentials and marking signatures as unreplayable.
func (r *Redactor) RedactHeaders(headers map[string]string) (map[string]string, []string, error) {
	if headers == nil {
		return nil, nil, nil
	}

	result := make(map[string]string, len(headers))
	var unreplayable []string

	for k, v := range headers {
		if IsSignatureOrMACField(k) {
			unreplayable = append(unreplayable, k)
			result[k] = "[unreplayable]"
			continue
		}

		lower := strings.ToLower(k)
		switch lower {
		case "authorization", "proxy-authorization":
			result[k] = r.redactAuthHeader(v)

		case "cookie", "set-cookie":
			result[k] = SubstituteCookieHeader(v)

		default:
			if IsSecretFieldName(k) {
				result[k] = SubstituteToken("sec_"+v, "sec_")[4:]
			} else {
				redacted, unrep, _ := r.RedactString(v)
				result[k] = redacted
				unreplayable = append(unreplayable, unrep...)
			}
		}
	}

	return result, unreplayable, nil
}

// redactAuthHeader preserves an auth scheme prefix (when present) and always
// substitutes the credential payload regardless of scheme (Bearer, Basic, Token,
// ApiKey, Custom, etc.).
func (r *Redactor) redactAuthHeader(v string) string {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return v
	}
	if scheme, cred, ok := strings.Cut(trimmed, " "); ok {
		cred = strings.TrimSpace(cred)
		if cred != "" {
			redactedCred, _, _ := r.RedactString(cred)
			if redactedCred == cred {
				redactedCred = SubstituteToken("tok_"+cred, "tok_")[4:]
			}
			return scheme + " " + redactedCred
		}
	}
	redacted, _, _ := r.RedactString(v)
	if redacted == v {
		return SubstituteToken("sec_"+v, "sec_")[4:]
	}
	return redacted
}

// isBracketedLogPrefix reports whether a string starting with '[' looks like a
// plain-text log or warning prefix (e.g. "[WARN] ...", "[ERROR] ...",
// "[2026-12-26] ...", "[gograft] ...") rather than a malformed JSON array.
//
// Embedded JSON handling rule (used by RedactValue and redactTextPayload):
//   - Strings starting with '{' are always treated as structured JSON objects and
//     fail closed with ErrUnparseablePayload on parse errors or trailing tokens
//     (unless UnsafeAllowUnredacted is set, in which case RedactString still runs).
//   - Strings starting with '[' that decode as a valid JSON value followed by
//     trailing tokens (e.g. "[1] extra") always fail closed.
//   - Strings starting with '[' that do NOT decode as JSON are scanned as plain
//     text with RedactString only when they begin with a closed bracketed tag
//     "[<tag>]" containing no JSON structural characters ('{', '[', '"', '\”,
//     ',', '\r', '\n') and not matching a JSON literal (true, false, null).
//   - All other malformed '[' payloads (e.g. `[{"api_key":...`, `["a",`, `[1, 2`)
//     fail closed with ErrUnparseablePayload.
func isBracketedLogPrefix(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "[") {
		return false
	}
	closeIdx := strings.IndexByte(trimmed, ']')
	if closeIdx <= 1 {
		return false
	}
	tag := trimmed[1:closeIdx]
	if strings.TrimSpace(tag) == "" {
		return false
	}
	if strings.ContainsAny(tag, "{[\"',\r\n") {
		return false
	}
	switch strings.TrimSpace(tag) {
	case "true", "false", "null":
		return false
	}
	return true
}

func (r *Redactor) redactMapString(k, strVal, fieldPath string) (string, []string, error) {
	trimmed := strings.TrimSpace(strVal)
	startsJSON := strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")
	secret := IsSecretFieldName(k)
	if secret && startsJSON {
		return SubstituteToken("sec_"+strVal, "sec_")[4:], nil, nil
	}
	if startsJSON {
		var parsed, extra any
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		firstErr := dec.Decode(&parsed)
		var extraErr error
		if firstErr == nil {
			extraErr = dec.Decode(&extra)
		}
		if firstErr == nil && extraErr == io.EOF {
			redactedParsed, parsedUnrep, err := r.RedactValue(parsed, fieldPath)
			if err != nil {
				return "", nil, err
			}
			outBytes, err := json.Marshal(redactedParsed)
			if err != nil {
				return "", nil, err
			}
			return string(outBytes), parsedUnrep, nil
		}
		if firstErr == nil || !isBracketedLogPrefix(trimmed) {
			if !r.opts.UnsafeAllowUnredacted {
				return "", nil, fmt.Errorf("%w: malformed embedded JSON at %s", ErrUnparseablePayload, fieldPath)
			}
		}
	}

	redactedChild, childUnrep, err := r.RedactString(strVal)
	if err != nil {
		return "", nil, err
	}
	if redactedChild != strVal {
		return redactedChild, childUnrep, nil
	}
	if secret {
		return SubstituteToken("sec_"+strVal, "sec_")[4:], nil, nil
	}
	return redactedChild, childUnrep, nil
}

// RedactValue recursively walks maps, slices, byte slices, and primitive values, applying redaction.
func (r *Redactor) RedactValue(val any, path string) (any, []string, error) {
	var unreplayable []string

	switch v := val.(type) {
	case map[string]any:
		secretSibling := false
		if pathStr, ok := v["path"].(string); ok && IsSecretFieldPath(pathStr) {
			if _, hasExp := v["expected"]; hasExp {
				secretSibling = true
			} else if _, hasAct := v["actual"]; hasAct {
				secretSibling = true
			}
		}
		result := make(map[string]any, len(v))
		for k, item := range v {
			fieldPath := k
			if path != "" {
				fieldPath = path + "." + k
			}

			if secretSibling && (k == "expected" || k == "actual") {
				result[k] = redactSecretScalar(item)
				continue
			}

			if IsSignatureOrMACField(k) {
				unreplayable = append(unreplayable, fieldPath)
				result[k] = "[unreplayable]"
				continue
			}

			if strVal, ok := item.(string); ok {
				redactedChild, childUnrep, err := r.redactMapString(k, strVal, fieldPath)
				if err != nil {
					return nil, nil, err
				}
				result[k] = redactedChild
				unreplayable = append(unreplayable, childUnrep...)
				continue
			}

			// Recursively redact non-string fields (numbers, booleans, nested maps, arrays)
			redactedChild, childUnrep, err := r.RedactValue(item, fieldPath)
			if err != nil {
				return nil, nil, err
			}
			result[k] = redactedChild
			unreplayable = append(unreplayable, childUnrep...)
		}
		return result, unreplayable, nil

	case map[string]string:
		if v == nil {
			return map[string]string(nil), nil, nil
		}
		secretSibling := false
		if pathStr, ok := v["path"]; ok && IsSecretFieldPath(pathStr) {
			if _, hasExp := v["expected"]; hasExp {
				secretSibling = true
			} else if _, hasAct := v["actual"]; hasAct {
				secretSibling = true
			}
		}
		result := make(map[string]string, len(v))
		for k, strVal := range v {
			fieldPath := k
			if path != "" {
				fieldPath = path + "." + k
			}

			if secretSibling && (k == "expected" || k == "actual") {
				if s, ok := redactSecretScalar(strVal).(string); ok {
					result[k] = s
				} else {
					result[k] = strVal
				}
				continue
			}

			if IsSignatureOrMACField(k) {
				unreplayable = append(unreplayable, fieldPath)
				result[k] = "[unreplayable]"
				continue
			}

			redactedChild, childUnrep, err := r.redactMapString(k, strVal, fieldPath)
			if err != nil {
				return nil, nil, err
			}
			result[k] = redactedChild
			unreplayable = append(unreplayable, childUnrep...)
		}
		return result, unreplayable, nil

	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			elemPath := fmt.Sprintf("%s[%d]", path, i)
			redactedElem, elemUnrep, err := r.RedactValue(item, elemPath)
			if err != nil {
				return nil, nil, err
			}
			result[i] = redactedElem
			unreplayable = append(unreplayable, elemUnrep...)
		}
		return result, unreplayable, nil

	case []string:
		if v == nil {
			return []string(nil), nil, nil
		}
		result := make([]string, len(v))
		for i, item := range v {
			redactedElem, elemUnrep, err := r.RedactString(item)
			if err != nil {
				return nil, nil, err
			}
			result[i] = redactedElem
			unreplayable = append(unreplayable, elemUnrep...)
		}
		return result, unreplayable, nil

	case []byte:
		if v == nil {
			return []byte(nil), nil, nil
		}
		if len(v) == 0 {
			return []byte{}, nil, nil
		}
		redacted, strUnrep, err := r.redactTextPayload(string(v), path)
		if err != nil {
			return nil, nil, err
		}
		return []byte(redacted), strUnrep, nil

	case json.RawMessage:
		if v == nil {
			return json.RawMessage(nil), nil, nil
		}
		if len(v) == 0 {
			return json.RawMessage{}, nil, nil
		}
		redacted, strUnrep, err := r.redactTextPayload(string(v), path)
		if err != nil {
			return nil, nil, err
		}
		return json.RawMessage(redacted), strUnrep, nil

	case string:
		redactedStr, strUnrep, err := r.RedactString(v)
		if err != nil {
			return nil, nil, err
		}
		unreplayable = append(unreplayable, strUnrep...)
		return redactedStr, unreplayable, nil

	default:
		return val, nil, nil
	}
}

// RedactJSON redacts a raw JSON payload, failing closed if JSON is malformed unless UnsafeAllowUnredacted is set.
func (r *Redactor) RedactJSON(data []byte) ([]byte, []string, error) {
	var parsed any
	if err := json.Unmarshal(data, &parsed); err != nil {
		if !r.opts.UnsafeAllowUnredacted {
			return nil, nil, fmt.Errorf("%w: invalid JSON syntax: %v", ErrUnparseablePayload, err)
		}
		redactedStr, unrep, _ := r.RedactString(string(data))
		return []byte(redactedStr), unrep, nil
	}

	redactedVal, unreplayable, err := r.RedactValue(parsed, "")
	if err != nil {
		return nil, nil, err
	}

	out, err := json.Marshal(redactedVal)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to re-encode redacted JSON: %w", err)
	}

	return out, unreplayable, nil
}

// RedactCase redacts all input and expected output payloads in an adapterkit.Case,
// recording unreplayable signature/MAC fields in Case.UnreplayableFields.
func (r *Redactor) RedactCase(c *adapterkit.Case) (*adapterkit.Case, error) {
	if c == nil {
		return nil, nil
	}

	unreplayableSet := make(map[string]bool)
	for _, uf := range c.UnreplayableFields {
		unreplayableSet[uf] = true
	}

	// 1. Redact Input Headers
	if c.Input.Headers != nil {
		redactedHeaders, unrep, err := r.RedactHeaders(c.Input.Headers)
		if err != nil {
			return nil, err
		}
		c.Input.Headers = redactedHeaders
		for _, u := range unrep {
			unreplayableSet["input.headers."+u] = true
		}
	}

	// 2. Redact Input Body
	if c.Input.Body != nil {
		redactedBody, unrep, err := r.redactBody(c.Input.Body, "input.body")
		if err != nil {
			return nil, err
		}
		c.Input.Body = redactedBody
		for _, u := range unrep {
			unreplayableSet[u] = true
		}
	}

	// 3. Redact Input Env
	if c.Input.Env != nil {
		for k, v := range c.Input.Env {
			if IsSecretFieldName(k) {
				c.Input.Env[k] = SubstituteToken("sec_"+v, "sec_")[4:]
			} else {
				redacted, _, _ := r.RedactString(v)
				c.Input.Env[k] = redacted
			}
		}
	}

	// 4. Redact Expected Output Headers
	if c.ExpectedOutput.Headers != nil {
		redactedHeaders, unrep, err := r.RedactHeaders(c.ExpectedOutput.Headers)
		if err != nil {
			return nil, err
		}
		c.ExpectedOutput.Headers = redactedHeaders
		for _, u := range unrep {
			unreplayableSet["expected_output.headers."+u] = true
		}
	}

	// 5. Redact Expected Output Body
	if c.ExpectedOutput.Body != nil {
		redactedBody, unrep, err := r.redactBody(c.ExpectedOutput.Body, "expected_output.body")
		if err != nil {
			return nil, err
		}
		c.ExpectedOutput.Body = redactedBody
		for _, u := range unrep {
			unreplayableSet[u] = true
		}
	}

	// 6. Redact Output Stdout, Stderr & ErrorMessage
	if c.ExpectedOutput.Stdout != "" {
		redactedStdout, _, err := r.RedactString(c.ExpectedOutput.Stdout)
		if err != nil {
			return nil, err
		}
		c.ExpectedOutput.Stdout = redactedStdout
	}
	if c.ExpectedOutput.Stderr != "" {
		redactedStderr, _, err := r.RedactString(c.ExpectedOutput.Stderr)
		if err != nil {
			return nil, err
		}
		c.ExpectedOutput.Stderr = redactedStderr
	}
	if c.ExpectedOutput.ErrorMessage != "" {
		redactedErrMsg, _, err := r.RedactString(c.ExpectedOutput.ErrorMessage)
		if err != nil {
			return nil, err
		}
		c.ExpectedOutput.ErrorMessage = redactedErrMsg
	}

	// 7. Redact Input Path (e.g. secret tokens in query string or path)
	if c.Input.Path != "" {
		redactedPath, _, err := r.RedactString(c.Input.Path)
		if err != nil {
			return nil, err
		}
		c.Input.Path = redactedPath
	}

	// 8. Redact Input Argv
	if len(c.Input.Argv) > 0 {
		for i, arg := range c.Input.Argv {
			redactedArg, _, err := r.RedactString(arg)
			if err != nil {
				return nil, err
			}
			c.Input.Argv[i] = redactedArg
		}
	}

	// 9. Redact Input Files
	if c.Input.Files != nil {
		redactedFiles := make(map[string]string, len(c.Input.Files))
		for filename, content := range c.Input.Files {
			redactedContent, fileUnrep, err := r.redactFileContent(filename, content, "input.files."+filename)
			if err != nil {
				return nil, err
			}
			redactedFiles[filename] = redactedContent
			for _, u := range fileUnrep {
				unreplayableSet[u] = true
			}
		}
		c.Input.Files = redactedFiles
	}

	// 10. Redact Effects and ExpectedOutput.Effects
	if len(c.Effects) > 0 {
		redactedEffects, effUnrep, err := r.redactEffects(c.Effects, "effects")
		if err != nil {
			return nil, err
		}
		c.Effects = redactedEffects
		for _, u := range effUnrep {
			unreplayableSet[u] = true
		}
	}
	if len(c.ExpectedOutput.Effects) > 0 {
		redactedEffects, effUnrep, err := r.redactEffects(c.ExpectedOutput.Effects, "expected_output.effects")
		if err != nil {
			return nil, err
		}
		c.ExpectedOutput.Effects = redactedEffects
		for _, u := range effUnrep {
			unreplayableSet[u] = true
		}
	}

	// 11. Redact Metadata values
	if c.Metadata != nil {
		redactedMeta, unrep, err := r.RedactValue(c.Metadata, "metadata")
		if err != nil {
			return nil, err
		}
		c.Metadata = redactedMeta.(map[string]any)
		for _, u := range unrep {
			unreplayableSet[u] = true
		}
	}

	// Update Case.UnreplayableFields
	var unreplayableList []string
	for k := range unreplayableSet {
		unreplayableList = append(unreplayableList, k)
	}
	sort.Strings(unreplayableList)
	c.UnreplayableFields = unreplayableList

	return c, nil
}

func isDotEnvFilename(filename string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(filename, `\`, "/")))
	return base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env")
}

func isSecretFilename(filename string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(filename, `\`, "/")))
	if isDotEnvFilename(filename) {
		return true
	}
	switch base {
	case "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519",
		".netrc", ".npmrc", ".pypirc", "kubeconfig",
		"credentials", "credentials.json", "secrets.json", "secrets.yaml", "secrets.yml":
		return true
	}
	stem := strings.TrimSuffix(base, path.Ext(base))
	switch stem {
	case "credentials", "credential", "secrets", "secret":
		return true
	}
	if strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") || strings.HasSuffix(base, ".p12") || strings.HasSuffix(base, ".pfx") {
		return true
	}
	return IsSecretFieldName(base)
}

func (r *Redactor) redactFileContent(filename, content, fieldPath string) (string, []string, error) {
	if content == "" {
		return "", nil, nil
	}

	if isDotEnvFilename(filename) {
		lineSep := "\n"
		if strings.Contains(content, "\r\n") {
			lineSep = "\r\n"
		}
		lines := strings.Split(content, lineSep)
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			key, val, ok := strings.Cut(line, "=")
			if !ok {
				redacted, _, err := r.RedactString(line)
				if err != nil {
					return "", nil, err
				}
				if redacted == line {
					redacted = SubstituteToken("sec_"+trimmed, "sec_")[4:]
				}
				lines[i] = redacted
				continue
			}
			valTrimmed := strings.TrimSpace(val)
			if valTrimmed == "" {
				continue
			}
			// Preserve matching surrounding quotes while substituting the inner value.
			quote := ""
			inner := valTrimmed
			if len(valTrimmed) >= 2 && ((valTrimmed[0] == '"' && valTrimmed[len(valTrimmed)-1] == '"') ||
				(valTrimmed[0] == '\'' && valTrimmed[len(valTrimmed)-1] == '\'')) {
				quote = valTrimmed[:1]
				inner = valTrimmed[1 : len(valTrimmed)-1]
			}
			redactedVal, _, err := r.RedactString(inner)
			if err != nil {
				return "", nil, err
			}
			if redactedVal == inner && inner != "" {
				redactedVal = SubstituteToken("sec_"+inner, "sec_")[4:]
			}
			lines[i] = key + "=" + quote + redactedVal + quote
		}
		return strings.Join(lines, lineSep), nil, nil
	}

	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return r.redactTextPayload(content, fieldPath)
	}

	redacted, unrep, err := r.RedactString(content)
	if err != nil {
		return "", nil, err
	}
	if isSecretFilename(filename) && redacted == content {
		return SubstituteToken("sec_"+content, "sec_")[4:], unrep, nil
	}
	return redacted, unrep, nil
}

func (r *Redactor) redactEffects(effects []adapterkit.Effect, prefix string) ([]adapterkit.Effect, []string, error) {
	out := make([]adapterkit.Effect, len(effects))
	var unreplayable []string

	for i, eff := range effects {
		effPath := fmt.Sprintf("%s[%d]", prefix, i)
		redacted := eff

		if eff.Target != "" {
			s, _, err := r.RedactString(eff.Target)
			if err != nil {
				return nil, nil, err
			}
			redacted.Target = s
		}
		if eff.Method != "" {
			s, _, err := r.RedactString(eff.Method)
			if err != nil {
				return nil, nil, err
			}
			redacted.Method = s
		}
		if eff.Headers != nil {
			hdrs, hdrUnrep, err := r.RedactHeaders(eff.Headers)
			if err != nil {
				return nil, nil, err
			}
			redacted.Headers = hdrs
			for _, u := range hdrUnrep {
				unreplayable = append(unreplayable, effPath+".headers."+u)
			}
		}
		if eff.BodyHash != "" {
			s, _, err := r.RedactString(eff.BodyHash)
			if err != nil {
				return nil, nil, err
			}
			redacted.BodyHash = s
		}
		if eff.EnvelopeFrom != "" {
			s, _, err := r.RedactString(eff.EnvelopeFrom)
			if err != nil {
				return nil, nil, err
			}
			redacted.EnvelopeFrom = s
		}
		if eff.EnvelopeTo != nil {
			toList := make([]string, len(eff.EnvelopeTo))
			for j, to := range eff.EnvelopeTo {
				s, _, err := r.RedactString(to)
				if err != nil {
					return nil, nil, err
				}
				toList[j] = s
			}
			redacted.EnvelopeTo = toList
		}
		if eff.Subject != "" {
			s, _, err := r.RedactString(eff.Subject)
			if err != nil {
				return nil, nil, err
			}
			redacted.Subject = s
		}

		out[i] = redacted
	}

	return out, unreplayable, nil
}

func (r *Redactor) redactTextPayload(s, path string) (string, []string, error) {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var parsed, extra any
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		firstErr := dec.Decode(&parsed)
		var extraErr error
		if firstErr == nil {
			extraErr = dec.Decode(&extra)
		}
		if firstErr == nil && extraErr == io.EOF {
			redactedParsed, unrep, err := r.RedactValue(parsed, path)
			if err != nil {
				return "", nil, err
			}
			outBytes, err := json.Marshal(redactedParsed)
			if err != nil {
				return "", nil, err
			}
			return string(outBytes), unrep, nil
		}
		if firstErr == nil || !isBracketedLogPrefix(trimmed) {
			if !r.opts.UnsafeAllowUnredacted {
				return "", nil, fmt.Errorf("%w: failed to parse JSON body at %s", ErrUnparseablePayload, path)
			}
		}
	}
	return r.RedactString(s)
}

func (r *Redactor) redactBody(body any, path string) (any, []string, error) {
	switch b := body.(type) {
	case string:
		return r.redactTextPayload(b, path)
	default:
		return r.RedactValue(body, path)
	}
}

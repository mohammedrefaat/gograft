package rules

import (
	"github.com/mohammedrefaat/gograft/internal/audit"
	"golang.org/x/tools/go/analysis"
)

// Rule IDs for the built-in Go security rules (Task S2).
const (
	RuleSQLI      = "GA-SQLI"
	RuleCMDI      = "GA-CMDI"
	RuleWeakRand  = "GA-WEAKRAND"
	RuleBodyLimit = "GA-BODYLIMIT"
	RuleTLS       = "GA-TLS"
	RuleServer    = "GA-SERVER"
	RuleSecret    = "GA-SECRET"
	RuleWeakHash  = "GA-WEAKHASH"
)

// All returns all eight built-in Go security analyzers in deterministic order.
func All() []*analysis.Analyzer {
	return []*analysis.Analyzer{
		SQLIAnalyzer,
		CMDIAnalyzer,
		WeakRandAnalyzer,
		BodyLimitAnalyzer,
		TLSAnalyzer,
		ServerAnalyzer,
		SecretAnalyzer,
		WeakHashAnalyzer,
	}
}

// Metadata returns static RuleMeta keyed by rule ID for all built-in security rules.
func Metadata() map[string]audit.RuleMeta {
	return map[string]audit.RuleMeta{
		RuleSQLI: {
			ID:         RuleSQLI,
			Title:      "SQL query constructed from non-constant string",
			Severity:   audit.SeverityHigh,
			Confidence: audit.ConfidenceHigh,
			CWE:        "CWE-89",
			FixHint:    "use parameterized queries with placeholders instead of string concatenation or fmt.Sprintf",
			Enforce:    true,
		},
		RuleCMDI: {
			ID:         RuleCMDI,
			Title:      "Shell command constructed from non-constant string",
			Severity:   audit.SeverityHigh,
			Confidence: audit.ConfidenceHigh,
			CWE:        "CWE-78",
			FixHint:    "pass command arguments directly to exec.Command without invoking a shell with -c",
			Enforce:    true,
		},
		RuleWeakRand: {
			ID:         RuleWeakRand,
			Title:      "math/rand used in security-sensitive context",
			Severity:   audit.SeverityMedium,
			Confidence: audit.ConfidenceMedium,
			CWE:        "CWE-338",
			FixHint:    "use crypto/rand for tokens, secrets, passwords, nonces, salts, OTPs, or session IDs",
			Enforce:    false,
		},
		RuleBodyLimit: {
			ID:         RuleBodyLimit,
			Title:      "Unbounded HTTP request body read",
			Severity:   audit.SeverityMedium,
			Confidence: audit.ConfidenceMedium,
			CWE:        "CWE-770",
			FixHint:    "wrap r.Body with http.MaxBytesReader(w, r.Body, maxBytes) before reading or decoding",
			Enforce:    false,
		},
		RuleTLS: {
			ID:         RuleTLS,
			Title:      "Insecure TLS configuration",
			Severity:   audit.SeverityHigh,
			Confidence: audit.ConfidenceHigh,
			CWE:        "CWE-295",
			FixHint:    "set InsecureSkipVerify to false and MinVersion to at least tls.VersionTLS12",
			Enforce:    true,
		},
		RuleServer: {
			ID:         RuleServer,
			Title:      "HTTP server missing ReadHeaderTimeout",
			Severity:   audit.SeverityMedium,
			Confidence: audit.ConfidenceHigh,
			CWE:        "CWE-400",
			FixHint:    "use an http.Server struct with ReadHeaderTimeout configured instead of bare ListenAndServe",
			Enforce:    false,
		},
		RuleSecret: {
			ID:         RuleSecret,
			Title:      "Hardcoded secret literal",
			Severity:   audit.SeverityHigh,
			Confidence: audit.ConfidenceHigh,
			CWE:        "CWE-798",
			FixHint:    "load secrets from environment variables or a secret manager rather than hardcoding literals",
			Enforce:    true,
		},
		RuleWeakHash: {
			ID:         RuleWeakHash,
			Title:      "Weak hash algorithm (md5/sha1) used for credentials",
			Severity:   audit.SeverityHigh,
			Confidence: audit.ConfidenceMedium,
			CWE:        "CWE-328",
			FixHint:    "use bcrypt, scrypt, argon2id, or SHA-256/HMAC instead of md5 or sha1 for credentials",
			Enforce:    false,
		},
	}
}

// Provider returns the AnalyzerProvider bundling all built-in security rules and metadata.
func Provider() audit.AnalyzerProvider {
	return audit.AnalyzerProvider{
		Analyzers: All(),
		Metadata:  Metadata(),
	}
}

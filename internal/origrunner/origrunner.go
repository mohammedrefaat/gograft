// Package origrunner executes the original (legacy) implementation of a migration
// unit under fail-closed sandbox (CLI) and loopback-only (HTTP) constraints.
//
// Outputs are returned raw (unredacted) in memory per ADR-010; callers are
// responsible for routing every persisted artifact, report, and log line
// through internal/redactor before writing it out.
package origrunner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/mohammedrefaat/gograft/internal/recorder"
	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/internal/sandbox"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// DefaultTimeout is the per-invocation timeout when neither RunOptions.Timeout
// nor OriginalSpec.TimeoutMS specifies one.
const DefaultTimeout = 15 * time.Second

const maxHTTPRedirects = 10

// RunOptions configures a single invocation of the original unit.
type RunOptions struct {
	WorkspaceRoot string
	AllowNetwork  bool          // Explicit per-run opt-in; OR'd with spec.AllowNetwork
	Timeout       time.Duration // Overrides spec.TimeoutMS if > 0; defaults to DefaultTimeout (15s)
}

// RunResult captures the raw output and measured timing from running the original.
// Output is intentionally unredacted in memory per ADR-010.
type RunResult struct {
	Output        *adapterkit.CaseOutput
	Duration      time.Duration
	TimedOut      bool
	IsolationMode string // "namespaces", "bubblewrap", "best-effort", "http-loopback", or "http"
	IsolationWarn string // Set when running in best-effort sandbox mode
}

// Runner executes the original implementation of a migration unit.
type Runner interface {
	Run(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts RunOptions) (*RunResult, error)
}

// OverrideOptions carries explicit per-command overrides that take precedence
// over unit.Original without mutating the unit state file.
type OverrideOptions struct {
	Cmd          string   // Raw CLI command line (split via recorder.SplitTokens)
	URL          string   // Target URL (sanitized to scheme://host[:port][path] without userinfo/query/fragment)
	Cwd          string   // Optional working directory relative to workspace root
	EnvAllowlist []string // Optional host env var names allowed through sandbox
	AllowNetwork bool     // Explicit allow-network opt-in for this run
}

type lookupIPAddrFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

type defaultRunner struct {
	sb       sandbox.Runner
	lookupIP lookupIPAddrFunc
}

// New returns a Runner backed by the default sandbox.Runner.
func New() Runner {
	return &defaultRunner{
		sb:       sandbox.New(),
		lookupIP: net.DefaultResolver.LookupIPAddr,
	}
}

// NewWithSandbox returns a Runner backed by the provided sandbox.Runner.
func NewWithSandbox(sb sandbox.Runner) Runner {
	if sb == nil {
		sb = sandbox.New()
	}
	return &defaultRunner{
		sb:       sb,
		lookupIP: net.DefaultResolver.LookupIPAddr,
	}
}

// CheckNoSecrets fails closed if spec.Cmd or spec.BaseURL contains a detected secret literal.
// Email addresses (PII) are excluded, matching internal/audit/secrets.go.
func CheckNoSecrets(spec *adapterkit.OriginalSpec) error {
	if spec == nil {
		return errors.New("origrunner: original spec cannot be nil")
	}
	check := func(field, value string) error {
		if value == "" {
			return nil
		}
		for _, f := range redactor.Detect(value) {
			if f.Kind == redactor.KindEmail {
				continue
			}
			return fmt.Errorf("origrunner: secret literal (%s) detected in original %s; pass secrets via environment variable name in --env-allow instead", f.Kind, field)
		}
		return nil
	}
	for i, tok := range spec.Cmd {
		if err := check(fmt.Sprintf("cmd[%d]", i), tok); err != nil {
			return err
		}
	}
	if len(spec.Cmd) > 1 {
		if err := check("cmd", strings.Join(spec.Cmd, " ")); err != nil {
			return err
		}
	}
	return check("base_url", spec.BaseURL)
}

// SanitizeBaseURL parses rawURL, enforces http/https scheme, rejects embedded userinfo,
// and strips any query string and fragment. When keepPath is true, a non-root path is preserved.
func SanitizeBaseURL(rawURL string, keepPath bool) (string, error) {
	if strings.TrimSpace(rawURL) == "" {
		return "", errors.New("origrunner: base URL cannot be empty")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("origrunner: invalid URL %q: %w", rawURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("origrunner: URL scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("origrunner: URL %q must include a host", rawURL)
	}
	if u.User != nil {
		return "", errors.New("origrunner: URL must not contain embedded userinfo")
	}
	out := scheme + "://" + u.Host
	if keepPath && u.Path != "" && u.Path != "/" {
		out += strings.TrimRight(u.Path, "/")
	}
	return out, nil
}

// ResolveOriginalSpec resolves the effective OriginalSpec for a unit.
// Precedence: explicit override (Cmd or URL) > unit.Original.
// Fails closed with an actionable error message if neither is present or if
// validation or secret checks fail.
func ResolveOriginalSpec(unit *adapterkit.Unit, overrides OverrideOptions) (*adapterkit.OriginalSpec, error) {
	if overrides.Cmd != "" && overrides.URL != "" {
		return nil, errors.New("origrunner: cannot specify both --original-cmd and --original-url")
	}

	var spec *adapterkit.OriginalSpec

	switch {
	case overrides.Cmd != "":
		tokens, err := recorder.SplitTokens(overrides.Cmd)
		if err != nil {
			return nil, fmt.Errorf("origrunner: failed to parse --original-cmd: %w", err)
		}
		spec = &adapterkit.OriginalSpec{
			Transport:    adapterkit.OriginalTransportCLI,
			Cmd:          tokens,
			Cwd:          overrides.Cwd,
			EnvAllowlist: append([]string(nil), overrides.EnvAllowlist...),
			AllowNetwork: overrides.AllowNetwork,
		}

	case overrides.URL != "":
		baseURL, err := SanitizeBaseURL(overrides.URL, true)
		if err != nil {
			return nil, err
		}
		spec = &adapterkit.OriginalSpec{
			Transport:    adapterkit.OriginalTransportHTTP,
			BaseURL:      baseURL,
			Cwd:          overrides.Cwd,
			EnvAllowlist: append([]string(nil), overrides.EnvAllowlist...),
			AllowNetwork: overrides.AllowNetwork,
		}

	case unit != nil && unit.Original != nil:
		cp := *unit.Original
		if unit.Original.Cmd != nil {
			cp.Cmd = append([]string(nil), unit.Original.Cmd...)
		}
		if unit.Original.EnvAllowlist != nil {
			cp.EnvAllowlist = append([]string(nil), unit.Original.EnvAllowlist...)
		}
		if overrides.Cwd != "" {
			cp.Cwd = overrides.Cwd
		}
		if len(overrides.EnvAllowlist) > 0 {
			cp.EnvAllowlist = append([]string(nil), overrides.EnvAllowlist...)
		}
		if overrides.AllowNetwork {
			cp.AllowNetwork = true
		}
		spec = &cp

	default:
		unitID := "<id>"
		if unit != nil && unit.ID != "" {
			unitID = unit.ID
		}
		return nil, fmt.Errorf("unit %q has no recorded original command or URL; re-run 'gograft record --unit %s --cmd ...' (or '--url ...'), or pass --original-cmd / --original-url", unitID, unitID)
	}

	if err := spec.Validate(); err != nil {
		return nil, fmt.Errorf("origrunner: invalid original spec: %w", err)
	}
	if err := CheckNoSecrets(spec); err != nil {
		return nil, err
	}
	return spec, nil
}

// Run validates spec and executes the original unit using CLI (sandboxed) or HTTP (loopback-only default).
func (r *defaultRunner) Run(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts RunOptions) (*RunResult, error) {
	if err := spec.Validate(); err != nil {
		return nil, fmt.Errorf("origrunner: invalid original spec: %w", err)
	}
	if err := CheckNoSecrets(spec); err != nil {
		return nil, err
	}

	switch spec.Transport {
	case adapterkit.OriginalTransportCLI:
		return r.runCLI(ctx, spec, input, opts)
	case adapterkit.OriginalTransportHTTP:
		return r.runHTTP(ctx, spec, input, opts)
	default:
		return nil, fmt.Errorf("origrunner: unsupported transport %q", spec.Transport)
	}
}

func resolveTimeout(spec *adapterkit.OriginalSpec, opts RunOptions) time.Duration {
	if opts.Timeout > 0 {
		return opts.Timeout
	}
	if spec.TimeoutMS > 0 {
		return time.Duration(spec.TimeoutMS) * time.Millisecond
	}
	return DefaultTimeout
}

func (r *defaultRunner) runCLI(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts RunOptions) (*RunResult, error) {
	wsRoot := opts.WorkspaceRoot
	if wsRoot == "" {
		wsRoot = "."
	}
	workingDir := wsRoot
	if spec.Cwd != "" {
		workingDir = filepath.Join(wsRoot, filepath.FromSlash(spec.Cwd))
		absRoot, err1 := filepath.Abs(wsRoot)
		absWork, err2 := filepath.Abs(workingDir)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("origrunner: failed to resolve working directory %q", spec.Cwd)
		}
		rel, err := filepath.Rel(absRoot, absWork)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("origrunner: cwd %q escapes workspace root", spec.Cwd)
		}
		workingDir = absWork
	}

	cmdToRun := spec.Cmd[0]
	argsToRun := spec.Cmd[1:]
	if len(input.Argv) > 0 {
		if input.Argv[0] == spec.Cmd[0] {
			argsToRun = input.Argv[1:]
		} else {
			argsToRun = input.Argv
		}
	}

	var stdin io.Reader
	if input.Body != nil {
		switch b := input.Body.(type) {
		case string:
			if b != "" {
				stdin = strings.NewReader(b)
			}
		case []byte:
			if len(b) > 0 {
				stdin = bytes.NewReader(b)
			}
		}
	}

	cfg := sandbox.Config{
		Command:         cmdToRun,
		Args:            argsToRun,
		WorkingDir:      workingDir,
		AllowNetwork:    spec.AllowNetwork || opts.AllowNetwork,
		EnvAllowlist:    spec.EnvAllowlist,
		CustomEnv:       input.Env,
		TempWorkingCopy: true,
		Timeout:         resolveTimeout(spec, opts),
		Stdin:           stdin,
	}

	res, err := r.sb.Run(ctx, cfg)
	if err != nil && !errors.Is(err, sandbox.ErrTimeout) {
		return nil, err
	}
	if res == nil {
		return nil, errors.New("origrunner: sandbox returned nil result")
	}

	cleanedStderr, bannerWarn := stripBestEffortBanner(res.Stderr)
	isolationWarn := res.IsolationWarn
	if isolationWarn == "" {
		isolationWarn = bannerWarn
	}

	out := &adapterkit.CaseOutput{
		Stdout:   res.Stdout,
		Stderr:   cleanedStderr,
		ExitCode: res.ExitCode,
	}
	if res.TimedOut {
		out.ErrorMessage = "execution timed out"
	} else if res.ExitCode != 0 {
		out.ErrorMessage = cleanedStderr
	}

	var parsed any
	if json.Unmarshal([]byte(res.Stdout), &parsed) == nil {
		out.Body = parsed
	}

	return &RunResult{
		Output:        out,
		Duration:      res.Duration,
		TimedOut:      res.TimedOut,
		IsolationMode: res.IsolationMode,
		IsolationWarn: isolationWarn,
	}, nil
}

func stripBestEffortBanner(stderr string) (string, string) {
	if strings.HasPrefix(stderr, sandbox.BestEffortWarning+"\r\n") {
		return strings.TrimPrefix(stderr, sandbox.BestEffortWarning+"\r\n"), sandbox.BestEffortWarning
	}
	if strings.HasPrefix(stderr, sandbox.BestEffortWarning+"\n") {
		return strings.TrimPrefix(stderr, sandbox.BestEffortWarning+"\n"), sandbox.BestEffortWarning
	}
	if stderr == sandbox.BestEffortWarning {
		return "", sandbox.BestEffortWarning
	}
	return stderr, ""
}

func buildTargetURL(baseURL, inputPath string) (*url.URL, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("origrunner: invalid base_url %q: %w", baseURL, err)
	}
	if inputPath == "" {
		return base, nil
	}
	if strings.HasPrefix(inputPath, "http://") || strings.HasPrefix(inputPath, "https://") {
		full, err := url.Parse(inputPath)
		if err != nil {
			return nil, fmt.Errorf("origrunner: invalid input URL %q: %w", inputPath, err)
		}
		if full.User != nil {
			return nil, errors.New("origrunner: input URL must not contain embedded userinfo")
		}
		return full, nil
	}
	rel, err := url.Parse(inputPath)
	if err != nil {
		return nil, fmt.Errorf("origrunner: invalid input path %q: %w", inputPath, err)
	}
	if rel.Scheme != "" || rel.Host != "" {
		return nil, fmt.Errorf("origrunner: unsupported scheme/host in input path %q", inputPath)
	}

	target := *base
	if rel.Path != "" {
		relPath := rel.Path
		if !strings.HasPrefix(relPath, "/") {
			relPath = "/" + relPath
		}
		if base.Path == "" || base.Path == "/" {
			target.Path = relPath
		} else if strings.HasPrefix(relPath, strings.TrimRight(base.Path, "/")+"/") || relPath == strings.TrimRight(base.Path, "/") {
			target.Path = relPath
		} else {
			target.Path = strings.TrimRight(base.Path, "/") + relPath
		}
	}
	target.RawQuery = rel.RawQuery
	target.Fragment = ""
	return &target, nil
}

func isAllowedLoopbackHostLiteral(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func dialLoopbackOnly(ctx context.Context, network, addr string, lookup lookupIPAddrFunc, dialer *net.Dialer) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("origrunner: invalid address %q: %w", addr, err)
	}

	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsLoopback() {
			return nil, fmt.Errorf("origrunner: non-loopback HTTP target %q blocked (network disabled by default); pass --allow-network to opt in", host)
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}

	ips, err := lookup(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("origrunner: failed to resolve host %q: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("origrunner: host %q resolved to no addresses", host)
	}
	for _, ipAddr := range ips {
		if !ipAddr.IP.IsLoopback() {
			return nil, fmt.Errorf("origrunner: non-loopback address %s resolved for host %q blocked (network disabled by default); pass --allow-network to opt in", ipAddr.IP.String(), host)
		}
	}

	var lastErr error
	for _, ipAddr := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func (r *defaultRunner) runHTTP(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts RunOptions) (*RunResult, error) {
	allowNetwork := spec.AllowNetwork || opts.AllowNetwork
	timeout := resolveTimeout(spec, opts)

	targetURL, err := buildTargetURL(spec.BaseURL, input.Path)
	if err != nil {
		return nil, err
	}

	isolationMode := "http"
	transport := http.DefaultTransport.(*http.Transport).Clone()
	checkRedirect := func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxHTTPRedirects {
			return fmt.Errorf("origrunner: stopped after %d redirects", maxHTTPRedirects)
		}
		return nil
	}

	if !allowNetwork {
		isolationMode = "http-loopback"
		if !isAllowedLoopbackHostLiteral(targetURL.Hostname()) {
			return nil, fmt.Errorf("origrunner: non-loopback HTTP target %q blocked (network disabled by default); pass --allow-network to opt in", targetURL.Host)
		}
		transport.Proxy = nil
		dialer := &net.Dialer{Timeout: timeout}
		lookup := r.lookupIP
		if lookup == nil {
			lookup = net.DefaultResolver.LookupIPAddr
		}
		transport.DialContext = func(dialCtx context.Context, network, addr string) (net.Conn, error) {
			return dialLoopbackOnly(dialCtx, network, addr, lookup, dialer)
		}
		checkRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxHTTPRedirects {
				return fmt.Errorf("origrunner: stopped after %d redirects", maxHTTPRedirects)
			}
			if !isAllowedLoopbackHostLiteral(req.URL.Hostname()) {
				return fmt.Errorf("origrunner: redirect to non-loopback host %q blocked (network disabled by default); pass --allow-network to opt in", req.URL.Host)
			}
			return nil
		}
	}

	client := &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: checkRedirect,
	}

	method := input.Method
	if method == "" {
		method = http.MethodGet
	}

	var bodyReader io.Reader
	if input.Body != nil {
		switch b := input.Body.(type) {
		case string:
			bodyReader = strings.NewReader(b)
		case []byte:
			bodyReader = bytes.NewReader(b)
		default:
			data, err := json.Marshal(b)
			if err != nil {
				return nil, fmt.Errorf("origrunner: failed to marshal request body: %w", err)
			}
			bodyReader = bytes.NewReader(data)
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, method, targetURL.String(), bodyReader)
	if err != nil {
		return nil, err
	}
	for k, v := range input.Headers {
		req.Header.Set(k, v)
	}

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		elapsed := time.Since(start)
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return &RunResult{
				Output:        &adapterkit.CaseOutput{ErrorMessage: "execution timed out"},
				Duration:      elapsed,
				TimedOut:      true,
				IsolationMode: isolationMode,
			}, nil
		}
		return nil, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	elapsed := time.Since(start)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return &RunResult{
				Output:        &adapterkit.CaseOutput{ErrorMessage: "execution timed out"},
				Duration:      elapsed,
				TimedOut:      true,
				IsolationMode: isolationMode,
			}, nil
		}
		return nil, err
	}

	headers := make(map[string]string, len(resp.Header))
	for k, v := range resp.Header {
		if len(v) > 0 {
			headers[k] = v[0]
		}
	}

	return &RunResult{
		Output: &adapterkit.CaseOutput{
			StatusCode: resp.StatusCode,
			Headers:    headers,
			Body:       string(respBytes),
		},
		Duration:      elapsed,
		TimedOut:      false,
		IsolationMode: isolationMode,
	}, nil
}

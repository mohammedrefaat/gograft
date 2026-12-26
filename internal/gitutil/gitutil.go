package gitutil

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

// ZeroCommitSHA is the all-zero 40-hex Git SHA sentinel, which must never be
// accepted or recorded as verification evidence.
const ZeroCommitSHA = "0000000000000000000000000000000000000000"

var validCommitSHARegex = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// IsValidCommitSHA reports whether sha is a 40-hex commit SHA and not the
// all-zero placeholder.
func IsValidCommitSHA(sha string) bool {
	if !validCommitSHARegex.MatchString(sha) {
		return false
	}
	return sha != ZeroCommitSHA
}

// ResolveCommitSHA resolves HEAD^{commit} in dir and fails closed if dir is
// not in a git repository, has no commits, or yields an invalid/all-zero SHA.
func ResolveCommitSHA(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "HEAD^{commit}")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("resolve HEAD: %w", err)
	}
	sha := strings.TrimSpace(string(out))
	if !IsValidCommitSHA(sha) {
		return "", fmt.Errorf("invalid commit SHA %q", sha)
	}
	return sha, nil
}

// RequireCleanTree verifies that the git working tree in dir has no uncommitted
// modifications or untracked files outside .gograft/.
//
// Migration bookkeeping under .gograft/ is excluded because recording cases,
// writing reports/evidence, and transitioning units necessarily update it.
func RequireCleanTree(ctx context.Context, dir string) error {
	cmd := exec.CommandContext(ctx, "git", "status", "--porcelain", "--untracked-files=all", "--", ".", ":(exclude).gograft")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("check working tree: %w", err)
	}
	if len(bytes.TrimSpace(out)) != 0 {
		return fmt.Errorf("working tree must be clean before saving or accepting gate evidence; commit source changes first")
	}
	return nil
}

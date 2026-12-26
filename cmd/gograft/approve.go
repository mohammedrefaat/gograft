package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

func runApprove(global *GlobalFlags, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("approve", flag.ContinueOnError)
	fs.SetOutput(stderr)

	unitIDFlag := fs.String("unit", "", "Migration unit identifier to approve")
	fs.StringVar(unitIDFlag, "u", "", "Migration unit identifier (shorthand)")

	skipShadowFlag := fs.Bool("skip-shadow", false, "Explicitly skip shadow mode (required until shadow engine is enabled)")
	actorFlag := fs.String("actor", "human", "Approving human engineer or actor identity")
	dirFlag := fs.String("dir", ".", "Path to workspace repository root")

	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		return err
	}

	unitID := *unitIDFlag
	if unitID == "" && fs.NArg() > 0 {
		unitID = fs.Arg(0)
	}
	if unitID == "" {
		return fmt.Errorf("unit ID is required (e.g. 'gograft approve <unit>')")
	}

	absPath, err := filepath.Abs(*dirFlag)
	if err != nil {
		return fmt.Errorf("failed to resolve directory path: %w", err)
	}

	store := state.NewStore(absPath)
	unit, err := store.GetUnit(unitID)
	if err != nil {
		return fmt.Errorf("unit %q not found in workspace: %w", unitID, err)
	}

	actor := *actorFlag
	if actor == "" {
		actor = "human"
	}

	// Verify preconditions: unit must be Verified (or Shadow)
	if unit.State != adapterkit.StateVerified && unit.State != adapterkit.StateShadow {
		return fmt.Errorf("cannot approve unit %q: must be in 'Verified' or 'Shadow' state (currently %q)", unitID, unit.State)
	}

	// If unit is in Verified, skipping Shadow requires --skip-shadow
	if unit.State == adapterkit.StateVerified && !*skipShadowFlag {
		return fmt.Errorf("cannot approve unit %q from Verified state without shadow evidence: use --skip-shadow to bypass shadow mode", unitID)
	}

	// Guard: Validate current-profile evidence before approving (ADR-008, ADR-010).
	ev, err := store.GetLatestEvidenceForUnit(unitID)
	if err != nil {
		return fmt.Errorf("cannot approve unit %q: no valid evidence found (%w); re-run gate", unitID, err)
	}
	if err := state.ValidateEvidenceForUnit(unit, ev); err != nil {
		return fmt.Errorf("cannot approve unit %q: evidence does not satisfy current profile: %w", unitID, err)
	}
	if headSHA, ok := resolveGitHEAD(context.Background(), absPath); ok && !strings.EqualFold(ev.CommitSHA, headSHA) {
		return fmt.Errorf("cannot approve unit %q: evidence commit_sha %q does not match current HEAD %q; re-run gate", unitID, ev.CommitSHA, headSHA)
	}

	approvedUnit, err := store.Transition(unitID, adapterkit.StateApproved, state.TransitionOptions{
		Actor:      actor,
		Evidence:   ev,
		SkipShadow: *skipShadowFlag,
	})
	if err != nil {
		return fmt.Errorf("approval transition failed: %w", err)
	}

	// Record approval metadata only after evidence validation and transition succeed.
	if approvedUnit.Metadata == nil {
		approvedUnit.Metadata = make(map[string]any)
	}
	approvedUnit.Metadata["approved_by"] = actor
	approvedUnit.Metadata["approved_at"] = time.Now().UTC().Format(time.RFC3339)
	approvedUnit.Metadata["shadow_skipped"] = *skipShadowFlag
	if err := store.SaveUnit(approvedUnit); err != nil {
		return fmt.Errorf("failed to persist approval metadata: %w", err)
	}

	fmt.Fprintf(stdout, "Approved unit %q by %s.\n", unitID, actor)
	if *skipShadowFlag {
		fmt.Fprintf(stdout, "Shadow mode bypassed (--skip-shadow recorded in evidence).\n")
	}
	fmt.Fprintf(stdout, "State advanced: %s -> %s\n", unit.State, approvedUnit.State)
	return nil
}

func resolveGitHEAD(ctx context.Context, dir string) (string, bool) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	sha := strings.TrimSpace(out.String())
	if !validCommitSHARegex.MatchString(sha) {
		return "", false
	}
	return sha, true
}

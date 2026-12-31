package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Kocoro-lab/Shannon/go/orchestrator/internal/activities"
	cfg "github.com/Kocoro-lab/Shannon/go/orchestrator/internal/config"
	"go.uber.org/zap/zaptest"
)

func TestInitializePolicyEngine_StartupFailClosed(t *testing.T) {
	prev := activities.GetPolicyEngine()
	t.Cleanup(func() {
		activities.SetPolicyEngine(prev)
	})

	logger := zaptest.NewLogger(t)
	ctx := context.Background()

	t.Run("missing_dir_fail_closed_true_aborts_startup", func(t *testing.T) {
		activities.SetPolicyEngine(nil)
		shCfg := cfg.DefaultShannonConfig()
		shCfg.Policy.Enabled = true
		shCfg.Policy.Mode = "enforce"
		shCfg.Policy.Path = filepath.Join(t.TempDir(), "missing-policies")
		shCfg.Policy.FailClosed = true

		err := initializePolicyEngine(shCfg, nil, logger)
		if err == nil {
			t.Fatal("expected initializePolicyEngine to return fatal startup error when policies cannot load")
		}

		// Even if a caller ignored the error, the installed engine must fail closed
		dec, authErr := activities.AuthorizeTeamAction(ctx, activities.TeamActionInput{
			Action:    "recruit",
			SessionID: "s1",
			UserID:    "attacker",
			AgentID:   "a1",
		})
		if authErr != nil {
			t.Fatalf("unexpected auth error: %v", authErr)
		}
		if dec.Allow {
			t.Fatalf("expected fail-closed deny after failed startup init, got Allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("missing_dir_fail_closed_false_aborts_startup", func(t *testing.T) {
		activities.SetPolicyEngine(nil)
		shCfg := cfg.DefaultShannonConfig()
		shCfg.Policy.Enabled = true
		shCfg.Policy.Mode = "enforce"
		shCfg.Policy.Path = filepath.Join(t.TempDir(), "missing-policies")
		shCfg.Policy.FailClosed = false

		err := initializePolicyEngine(shCfg, nil, logger)
		if err == nil {
			t.Fatal("expected initializePolicyEngine to return error when enabled policy directory is missing")
		}
	})

	t.Run("invalid_rego_aborts_startup", func(t *testing.T) {
		activities.SetPolicyEngine(nil)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "bad.rego"), []byte("package shannon.task\n{{broken}}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		shCfg := cfg.DefaultShannonConfig()
		shCfg.Policy.Enabled = true
		shCfg.Policy.Mode = "enforce"
		shCfg.Policy.Path = dir
		shCfg.Policy.FailClosed = true

		if err := initializePolicyEngine(shCfg, nil, logger); err == nil {
			t.Fatal("expected initializePolicyEngine to fail on invalid Rego syntax")
		}
	})

	t.Run("explicitly_disabled_succeeds_and_allows", func(t *testing.T) {
		activities.SetPolicyEngine(nil)
		shCfg := cfg.DefaultShannonConfig()
		shCfg.Policy.Enabled = false
		shCfg.Policy.Mode = "off"

		if err := initializePolicyEngine(shCfg, nil, logger); err != nil {
			t.Fatalf("expected disabled policy startup to succeed, got %v", err)
		}
		if activities.GetPolicyEngine() == nil {
			t.Fatal("expected non-nil disabled engine instance")
		}
		if activities.GetPolicyEngine().IsEnabled() {
			t.Fatal("expected IsEnabled=false for disabled engine")
		}

		dec, authErr := activities.AuthorizeTeamAction(ctx, activities.TeamActionInput{
			Action:    "recruit",
			SessionID: "s1",
			UserID:    "dev",
			AgentID:   "a1",
		})
		if authErr != nil {
			t.Fatalf("unexpected auth error: %v", authErr)
		}
		if !dec.Allow || dec.Reason != "policy engine disabled" {
			t.Fatalf("expected explicit disabled allow, got allow=%v reason=%q", dec.Allow, dec.Reason)
		}
	})

	t.Run("valid_denying_policy_succeeds_and_denies", func(t *testing.T) {
		activities.SetPolicyEngine(nil)
		dir := t.TempDir()
		regoSrc := "package shannon.task\ndefault decision := {\"allow\": false, \"reason\": \"startup policy deny\"}\n"
		if err := os.WriteFile(filepath.Join(dir, "deny.rego"), []byte(regoSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		shCfg := cfg.DefaultShannonConfig()
		shCfg.Policy.Enabled = true
		shCfg.Policy.Mode = "enforce"
		shCfg.Policy.Path = dir
		shCfg.Policy.FailClosed = true

		if err := initializePolicyEngine(shCfg, nil, logger); err != nil {
			t.Fatalf("expected valid policy startup to succeed, got %v", err)
		}

		dec, authErr := activities.AuthorizeTeamAction(ctx, activities.TeamActionInput{
			Action:    "recruit",
			SessionID: "s1",
			UserID:    "attacker",
			AgentID:   "a1",
		})
		if authErr != nil {
			t.Fatalf("unexpected auth error: %v", authErr)
		}
		if dec.Allow || dec.Reason != "startup policy deny" {
			t.Fatalf("expected deny from loaded policy, got allow=%v reason=%q", dec.Allow, dec.Reason)
		}
	})

	t.Run("env_fallback_missing_dir_aborts_startup", func(t *testing.T) {
		activities.SetPolicyEngine(nil)
		t.Setenv("SHANNON_POLICY_ENABLED", "true")
		t.Setenv("SHANNON_POLICY_MODE", "enforce")
		t.Setenv("SHANNON_POLICY_PATH", filepath.Join(t.TempDir(), "missing"))
		t.Setenv("SHANNON_POLICY_FAIL_CLOSED", "")

		if err := initializePolicyEngine(nil, nil, logger); err == nil {
			t.Fatal("expected env fallback startup error when policy dir is missing")
		}
	})

	t.Run("default_shannon_config_with_env_overrides_fails_closed", func(t *testing.T) {
		activities.SetPolicyEngine(nil)
		t.Setenv("SHANNON_POLICY_ENABLED", "true")
		t.Setenv("SHANNON_POLICY_MODE", "enforce")
		t.Setenv("SHANNON_POLICY_PATH", filepath.Join(t.TempDir(), "missing"))
		t.Setenv("SHANNON_POLICY_FAIL_CLOSED", "true")

		// Simulates shannonCfgMgr.GetConfig() returning DefaultShannonConfig() when shannon.yaml is absent
		shCfg := cfg.DefaultShannonConfig()
		if err := initializePolicyEngine(shCfg, nil, logger); err == nil {
			t.Fatal("expected startup error when SHANNON_POLICY_* env vars enable policy with missing path even with DefaultShannonConfig")
		}

		dec, authErr := activities.AuthorizeTeamAction(ctx, activities.TeamActionInput{
			Action:    "recruit",
			SessionID: "s1",
			UserID:    "attacker",
			AgentID:   "a1",
		})
		if authErr != nil {
			t.Fatalf("unexpected auth error: %v", authErr)
		}
		if dec.Allow {
			t.Fatalf("expected fail-closed deny when env overrides enable policy with missing dir, got allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("shannon_yaml_dry_run_overridden_by_env_enforce", func(t *testing.T) {
		activities.SetPolicyEngine(nil)
		dir := t.TempDir()
		regoSrc := "package shannon.task\ndefault decision := {\"allow\": false, \"reason\": \"enforced via env override\"}\n"
		if err := os.WriteFile(filepath.Join(dir, "deny.rego"), []byte(regoSrc), 0o644); err != nil {
			t.Fatal(err)
		}

		t.Setenv("SHANNON_POLICY_ENABLED", "")
		t.Setenv("SHANNON_POLICY_MODE", "enforce")
		t.Setenv("SHANNON_POLICY_PATH", "")
		t.Setenv("SHANNON_POLICY_FAIL_CLOSED", "true")

		shCfg := cfg.DefaultShannonConfig()
		shCfg.Policy.Enabled = true
		shCfg.Policy.Mode = "dry-run"
		shCfg.Policy.Path = dir
		shCfg.Policy.FailClosed = false

		if err := initializePolicyEngine(shCfg, nil, logger); err != nil {
			t.Fatalf("unexpected init error: %v", err)
		}

		dec, authErr := activities.AuthorizeTeamAction(ctx, activities.TeamActionInput{
			Action:    "recruit",
			SessionID: "s1",
			UserID:    "attacker",
			AgentID:   "a1",
		})
		if authErr != nil {
			t.Fatalf("unexpected auth error: %v", authErr)
		}
		if dec.Allow || dec.Reason != "enforced via env override" {
			t.Fatalf("expected env override to enforce deny, got allow=%v reason=%q", dec.Allow, dec.Reason)
		}
	})
}

package policy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap/zaptest"
)

func TestOPAEngine_Basic(t *testing.T) {
	// Create temporary directory for test policies
	tempDir, err := os.MkdirTemp("", "opa_test_")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Create a simple test policy
	testPolicy := `package shannon.task

default decision := {
    "allow": false,
    "reason": "default deny"
}

decision := {
    "allow": true,
    "reason": "test environment allowed"
} {
    input.environment == "test"
    input.mode == "simple"
}
`

	policyPath := filepath.Join(tempDir, "test.rego")
	if err := os.WriteFile(policyPath, []byte(testPolicy), 0644); err != nil {
		t.Fatalf("Failed to write test policy: %v", err)
	}

	// Create engine configuration
	config := &Config{
		Enabled:     true,
		Mode:        ModeEnforce,
		Path:        tempDir,
		FailClosed:  false,
		Environment: "test",
	}

	logger := zaptest.NewLogger(t)
	engine, err := NewOPAEngine(config, logger)
	if err != nil {
		t.Fatalf("Failed to create OPA engine: %v", err)
	}

	if !engine.IsEnabled() {
		t.Fatal("Engine should be enabled")
	}

	// Test cases
	tests := []struct {
		name     string
		input    *PolicyInput
		expected bool
	}{
		{
			name: "allowed_request",
			input: &PolicyInput{
				SessionID:   "test-session",
				AgentID:     "test-agent",
				Query:       "what is the weather?",
				Mode:        "simple",
				Environment: "test",
				Timestamp:   time.Now(),
			},
			expected: true,
		},
		{
			name: "denied_request_wrong_env",
			input: &PolicyInput{
				SessionID:   "test-session",
				AgentID:     "test-agent",
				Query:       "what is the weather?",
				Mode:        "simple",
				Environment: "prod", // Wrong environment
				Timestamp:   time.Now(),
			},
			expected: false,
		},
		{
			name: "denied_request_wrong_mode",
			input: &PolicyInput{
				SessionID:   "test-session",
				AgentID:     "test-agent",
				Query:       "what is the weather?",
				Mode:        "complex", // Wrong mode
				Environment: "test",
				Timestamp:   time.Now(),
			},
			expected: false,
		},
	}

	ctx := context.Background()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decision, err := engine.Evaluate(ctx, tt.input)
			if err != nil {
				t.Fatalf("Evaluation failed: %v", err)
			}

			if decision.Allow != tt.expected {
				t.Errorf("Expected allow=%v, got allow=%v, reason=%s",
					tt.expected, decision.Allow, decision.Reason)
			}

			// Check that reason is provided
			if decision.Reason == "" {
				t.Error("Decision should include a reason")
			}

			t.Logf("Decision: allow=%v, reason=%s", decision.Allow, decision.Reason)
		})
	}
}

func TestOPAEngine_DryRunMode(t *testing.T) {
	// Create temporary directory for test policies
	tempDir, err := os.MkdirTemp("", "opa_test_")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Create a simple deny-all policy for testing
	testPolicy := `package shannon.task

default decision := {
    "allow": false,
    "reason": "deny all for testing"
}
`

	policyPath := filepath.Join(tempDir, "deny.rego")
	if err := os.WriteFile(policyPath, []byte(testPolicy), 0644); err != nil {
		t.Fatalf("Failed to write test policy: %v", err)
	}

	// Create engine in dry-run mode
	config := &Config{
		Enabled:     true,
		Mode:        ModeDryRun,
		Path:        tempDir,
		FailClosed:  false,
		Environment: "test",
	}

	logger := zaptest.NewLogger(t)
	engine, err := NewOPAEngine(config, logger)
	if err != nil {
		t.Fatalf("Failed to create OPA engine: %v", err)
	}

	// In dry-run mode, engine should still evaluate but not enforce
	input := &PolicyInput{
		SessionID:   "test-session",
		AgentID:     "test-agent",
		Query:       "test query",
		Mode:        "simple",
		Environment: "test",
		Timestamp:   time.Now(),
	}

	ctx := context.Background()
	decision, err := engine.Evaluate(ctx, input)
	if err != nil {
		t.Fatalf("Evaluation failed: %v", err)
	}

	// In dry-run mode, should always allow but with a reason indicating what would have happened
	if !decision.Allow {
		t.Error("Expected dry-run mode to allow request")
	}

	if !strings.Contains(decision.Reason, "DRY-RUN") {
		t.Errorf("Expected dry-run reason prefix, got: %s", decision.Reason)
	}

	t.Logf("Dry-run decision: allow=%v, reason=%s", decision.Allow, decision.Reason)
}

func TestLoadConfigFromShannon(t *testing.T) {
	// Test Shannon config parsing
	shannonPolicy := map[string]interface{}{
		"enabled":     true,
		"mode":        "enforce",
		"path":        "/test/path",
		"fail_closed": true,
		"environment": "prod",
	}

	config := LoadConfigFromShannon(shannonPolicy)

	if !config.Enabled {
		t.Error("Expected policy to be enabled")
	}
	if config.Mode != ModeEnforce {
		t.Errorf("Expected mode to be %s, got %s", ModeEnforce, config.Mode)
	}
	if config.Path != "/test/path" {
		t.Errorf("Expected path to be /test/path, got %s", config.Path)
	}
	if !config.FailClosed {
		t.Error("Expected fail_closed to be true")
	}
	if config.Environment != "prod" {
		t.Errorf("Expected environment to be prod, got %s", config.Environment)
	}
}

func TestLoadConfigFromShannon_InvalidMode(t *testing.T) {
	// Test invalid mode handling
	shannonPolicy := map[string]interface{}{
		"enabled": true,
		"mode":    "invalid_mode",
		"path":    "/test/path",
	}

	config := LoadConfigFromShannon(shannonPolicy)

	// Should default to off mode and disable engine
	if config.Mode != ModeOff {
		t.Errorf("Expected mode to default to %s, got %s", ModeOff, config.Mode)
	}
	if config.Enabled {
		t.Error("Expected engine to be disabled with invalid mode")
	}
}

func TestDenyPrecedence(t *testing.T) {
	// Create temporary directory for test policies
	tempDir, err := os.MkdirTemp("", "opa_deny_test_")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Create policy with both allow and deny rules
	testPolicy := `package shannon.task

default decision := {
    "allow": false,
    "reason": "default deny"
}

# Deny precedence - deny rules override allows
decision := {
    "allow": false,
    "reason": reason,
    "require_approval": false
} {
    some reason
    deny[reason]
} else := {
    "allow": allow,
    "reason": reason,
    "require_approval": false
} {
    allow := allow_rules[_].allow
    reason := allow_rules[_].reason
}

# Allow rules
allow_rules[{"allow": true, "reason": "simple mode allowed"}] {
    input.mode == "simple"
    count(deny) == 0  # Only if no deny rules match
}

# Deny rule for dangerous queries (should override allows)
deny["dangerous query pattern detected"] {
    contains(lower(input.query), "dangerous")
}
`

	policyPath := filepath.Join(tempDir, "deny_precedence.rego")
	if err := os.WriteFile(policyPath, []byte(testPolicy), 0644); err != nil {
		t.Fatalf("Failed to write test policy: %v", err)
	}

	config := &Config{
		Enabled:     true,
		Mode:        ModeEnforce,
		Path:        tempDir,
		FailClosed:  false,
		Environment: "test",
	}

	logger := zaptest.NewLogger(t)
	engine, err := NewOPAEngine(config, logger)
	if err != nil {
		t.Fatalf("Failed to create OPA engine: %v", err)
	}

	ctx := context.Background()

	// Test 1: Allow rule should work when no deny rules match
	input1 := &PolicyInput{
		SessionID:   "test",
		AgentID:     "test",
		Query:       "what is the weather?", // Safe query
		Mode:        "simple",
		Environment: "test",
		Timestamp:   time.Now(),
	}

	decision1, err := engine.Evaluate(ctx, input1)
	if err != nil {
		t.Fatalf("Evaluation failed: %v", err)
	}

	if !decision1.Allow {
		t.Errorf("Expected allow=true for safe simple query, got allow=%v, reason=%s",
			decision1.Allow, decision1.Reason)
	}

	// Test 2: Deny rule should override allow rule
	input2 := &PolicyInput{
		SessionID:   "test",
		AgentID:     "test",
		Query:       "dangerous query here", // Triggers deny rule
		Mode:        "simple",               // Would normally be allowed
		Environment: "test",
		Timestamp:   time.Now(),
	}

	decision2, err := engine.Evaluate(ctx, input2)
	if err != nil {
		t.Fatalf("Evaluation failed: %v", err)
	}

	if decision2.Allow {
		t.Errorf("Expected deny precedence - allow=false, but got allow=%v, reason=%s",
			decision2.Allow, decision2.Reason)
	}

	if decision2.Reason != "dangerous query pattern detected" {
		t.Errorf("Expected deny reason, got: %s", decision2.Reason)
	}

	t.Logf("Deny precedence test passed - deny overrides allow")
	t.Logf("Allow case: %v (%s)", decision1.Allow, decision1.Reason)
	t.Logf("Deny case: %v (%s)", decision2.Allow, decision2.Reason)
}

func TestOPAEngine_FailClosedOnLoadFailure(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ctx := context.Background()
	sampleInput := &PolicyInput{
		SessionID:   "sec-session",
		UserID:      "attacker",
		AgentID:     "test-agent",
		Query:       "rm -rf /",
		Mode:        "simple",
		Environment: "prod",
		Timestamp:   time.Now(),
	}

	t.Run("missing_directory_fail_closed_true", func(t *testing.T) {
		cfg := &Config{
			Enabled:     true,
			Mode:        ModeEnforce,
			Path:        filepath.Join(t.TempDir(), "missing-policies"),
			FailClosed:  true,
			Environment: "prod",
		}
		engine, err := NewOPAEngine(cfg, logger)
		if err == nil {
			t.Fatal("expected error when policy directory is missing with FailClosed=true")
		}
		if engine != nil {
			t.Fatalf("expected nil engine on load error, got %+v", engine)
		}

		// Evaluating even the returned nil *OPAEngine must fail closed
		dec, evalErr := engine.Evaluate(ctx, sampleInput)
		if evalErr != nil {
			t.Fatalf("unexpected eval error on nil engine: %v", evalErr)
		}
		if dec.Allow {
			t.Fatalf("expected nil engine to deny (fail-closed), got Allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("missing_directory_fail_closed_false_still_fails_closed", func(t *testing.T) {
		cfg := &Config{
			Enabled:     true,
			Mode:        ModeEnforce,
			Path:        filepath.Join(t.TempDir(), "missing-policies"),
			FailClosed:  false,
			Environment: "prod",
		}
		engine, err := NewOPAEngine(cfg, logger)
		if err == nil {
			t.Fatal("expected error when enabled engine cannot load policies even with FailClosed=false")
		}
		dec, _ := engine.Evaluate(ctx, sampleInput)
		if dec.Allow {
			t.Fatalf("expected Allow=false on load failure, got Allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("empty_directory_fails_closed", func(t *testing.T) {
		emptyDir := t.TempDir()
		cfg := &Config{
			Enabled:     true,
			Mode:        ModeEnforce,
			Path:        emptyDir,
			FailClosed:  false,
			Environment: "prod",
		}
		engine, err := NewOPAEngine(cfg, logger)
		if err == nil {
			t.Fatal("expected error when policy directory contains no .rego files")
		}
		dec, _ := engine.Evaluate(ctx, sampleInput)
		if dec.Allow {
			t.Fatalf("expected Allow=false on empty policy directory, got Allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("invalid_rego_syntax_fails_closed", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "broken.rego"), []byte("package shannon.task\nthis is not valid rego {{{\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := &Config{
			Enabled:     true,
			Mode:        ModeEnforce,
			Path:        dir,
			FailClosed:  true,
			Environment: "prod",
		}
		engine, err := NewOPAEngine(cfg, logger)
		if err == nil {
			t.Fatal("expected error for invalid Rego policy")
		}
		dec, _ := engine.Evaluate(ctx, sampleInput)
		if dec.Allow {
			t.Fatalf("expected Allow=false for invalid Rego, got Allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("default_env_config_missing_dir_fails_closed", func(t *testing.T) {
		t.Setenv("SHANNON_POLICY_ENABLED", "true")
		t.Setenv("SHANNON_POLICY_MODE", "enforce")
		t.Setenv("SHANNON_POLICY_PATH", filepath.Join(t.TempDir(), "missing"))
		t.Setenv("SHANNON_POLICY_FAIL_CLOSED", "")

		cfg := LoadConfig()
		if !cfg.FailClosed {
			t.Fatal("expected LoadConfig() to default FailClosed=true")
		}
		engine, err := NewOPAEngine(cfg, logger)
		if err == nil {
			t.Fatal("expected error for missing policy directory with default LoadConfig")
		}
		dec, _ := engine.Evaluate(ctx, sampleInput)
		if dec.Allow {
			t.Fatalf("expected Allow=false, got Allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("failed_engine_instance_denies_even_in_dry_run", func(t *testing.T) {
		cfg := &Config{
			Enabled:     true,
			Mode:        ModeDryRun,
			Path:        "/nonexistent",
			FailClosed:  false,
			Environment: "prod",
		}
		failed := NewFailedEngine(cfg, logger, os.ErrNotExist)
		if !failed.IsEnabled() {
			t.Fatal("expected failed engine to report IsEnabled=true so callers invoke Evaluate")
		}
		if failed.State() != StateFailed {
			t.Fatalf("expected StateFailed, got %v", failed.State())
		}
		dec, err := failed.Evaluate(ctx, sampleInput)
		if err != nil {
			t.Fatalf("unexpected eval error: %v", err)
		}
		if dec.Allow {
			t.Fatalf("expected failed engine to deny, got Allow=true reason=%q", dec.Reason)
		}
		if !strings.Contains(dec.Reason, "failed to load policies") {
			t.Errorf("expected load failure reason, got %q", dec.Reason)
		}
	})

	t.Run("nil_and_uninitialized_engine_deny", func(t *testing.T) {
		var nilEngine *OPAEngine
		dec, err := nilEngine.Evaluate(ctx, sampleInput)
		if err != nil {
			t.Fatalf("unexpected error on nil engine: %v", err)
		}
		if dec.Allow {
			t.Fatalf("nil engine must deny, got Allow=true reason=%q", dec.Reason)
		}

		uninit := &OPAEngine{}
		dec, err = uninit.Evaluate(ctx, sampleInput)
		if err != nil {
			t.Fatalf("unexpected error on uninitialized engine: %v", err)
		}
		if dec.Allow {
			t.Fatalf("uninitialized engine must deny, got Allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("explicitly_disabled_engine_allows", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			cfg  *Config
		}{
			{
				name: "enabled_false_with_fail_closed_true",
				cfg:  &Config{Enabled: false, Mode: ModeEnforce, FailClosed: true},
			},
			{
				name: "mode_off_with_fail_closed_true",
				cfg:  &Config{Enabled: true, Mode: ModeOff, FailClosed: true},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				engine, err := NewOPAEngine(tc.cfg, logger)
				if err != nil {
					t.Fatalf("unexpected error for disabled engine: %v", err)
				}
				if engine.IsEnabled() {
					t.Fatal("expected IsEnabled=false for explicitly disabled engine")
				}
				if engine.State() != StateDisabled {
					t.Fatalf("expected StateDisabled, got %v", engine.State())
				}
				dec, evalErr := engine.Evaluate(ctx, sampleInput)
				if evalErr != nil {
					t.Fatalf("unexpected eval error: %v", evalErr)
				}
				if !dec.Allow {
					t.Fatalf("expected Allow=true for explicitly disabled engine, got Allow=false reason=%q", dec.Reason)
				}
				if dec.Reason != "policy engine disabled" {
					t.Errorf("expected reason %q, got %q", "policy engine disabled", dec.Reason)
				}
			})
		}
	})
}

func TestOPAEngine_HotReloadPreservesLastKnownGoodAndClearsCache(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ctx := context.Background()
	dir := t.TempDir()
	policyFile := filepath.Join(dir, "policy.rego")

	denyPolicy := `package shannon.task
default decision := {"allow": false, "reason": "initial deny"}
`
	if err := os.WriteFile(policyFile, []byte(denyPolicy), 0o644); err != nil {
		t.Fatal(err)
	}

	engine, err := NewOPAEngine(&Config{
		Enabled:     true,
		Mode:        ModeEnforce,
		Path:        dir,
		FailClosed:  true,
		Environment: "prod",
	}, logger)
	if err != nil {
		t.Fatalf("initial load failed: %v", err)
	}

	input := &PolicyInput{
		SessionID:   "s1",
		UserID:      "u1",
		AgentID:     "a1",
		Query:       "hello",
		Mode:        "simple",
		Environment: "prod",
		Timestamp:   time.Now(),
	}

	dec, err := engine.Evaluate(ctx, input)
	if err != nil || dec.Allow {
		t.Fatalf("expected initial deny, got allow=%v err=%v", dec.Allow, err)
	}

	// Corrupt policy file and trigger reload: must return error AND preserve last known-good deny policy
	if err := os.WriteFile(policyFile, []byte("package shannon.task\ninvalid rego {{{\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := engine.LoadPolicies(); err == nil {
		t.Fatal("expected reload error on invalid rego")
	}

	dec, err = engine.Evaluate(ctx, input)
	if err != nil || dec.Allow {
		t.Fatalf("expected last known-good deny preserved after failed reload, got allow=%v err=%v reason=%q", dec.Allow, err, dec.Reason)
	}

	// Replace with allow policy and reload: cache must clear and new policy take effect
	allowPolicy := `package shannon.task
default decision := {"allow": true, "reason": "reloaded allow"}
`
	if err := os.WriteFile(policyFile, []byte(allowPolicy), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := engine.LoadPolicies(); err != nil {
		t.Fatalf("expected clean reload, got error: %v", err)
	}

	dec, err = engine.Evaluate(ctx, input)
	if err != nil || !dec.Allow || dec.Reason != "reloaded allow" {
		t.Fatalf("expected reloaded allow after cache clear, got allow=%v reason=%q err=%v", dec.Allow, dec.Reason, err)
	}
}

func TestOPAEngine_UnknownModeFailsClosed(t *testing.T) {
	logger := zaptest.NewLogger(t)
	dir := t.TempDir()
	allowPolicy := `package shannon.task
default decision := {"allow": true, "reason": "policy allow"}
`
	if err := os.WriteFile(filepath.Join(dir, "allow.rego"), []byte(allowPolicy), 0o644); err != nil {
		t.Fatal(err)
	}

	engine, err := NewOPAEngine(&Config{
		Enabled:     true,
		Mode:        Mode("bogus-mode"),
		Path:        dir,
		FailClosed:  false,
		Environment: "prod",
	}, logger)
	if err != nil {
		t.Fatalf("unexpected load error: %v", err)
	}

	dec, err := engine.Evaluate(context.Background(), &PolicyInput{
		SessionID:   "s1",
		AgentID:     "a1",
		Query:       "hello",
		Mode:        "simple",
		Environment: "prod",
		Timestamp:   time.Now(),
	})
	if err != nil {
		t.Fatalf("unexpected eval error: %v", err)
	}
	if dec.Allow {
		t.Fatalf("expected unknown mode to fail closed (Allow=false), got Allow=true reason=%q", dec.Reason)
	}
}

func TestOPAEngine_ConcurrentEvaluateAndReload(t *testing.T) {
	logger := zaptest.NewLogger(t)
	dir := t.TempDir()
	policyFile := filepath.Join(dir, "policy.rego")
	regoSrc := "package shannon.task\ndefault decision := {\"allow\": false, \"reason\": \"concurrent deny\"}\n"
	if err := os.WriteFile(policyFile, []byte(regoSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	engine, err := NewOPAEngine(&Config{
		Enabled:     true,
		Mode:        ModeEnforce,
		Path:        dir,
		FailClosed:  true,
		Environment: "prod",
	}, logger)
	if err != nil {
		t.Fatalf("unexpected init error: %v", err)
	}

	done := make(chan struct{})
	errCh := make(chan error, 8)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := context.Background()
			for {
				select {
				case <-done:
					return
				default:
					dec, evalErr := engine.Evaluate(ctx, &PolicyInput{
						SessionID:   "s1",
						UserID:      "u1",
						AgentID:     "a1",
						Query:       "test",
						Mode:        "simple",
						Environment: "prod",
						Timestamp:   time.Now(),
					})
					if evalErr != nil {
						errCh <- evalErr
						return
					}
					if dec.Allow {
						errCh <- os.ErrPermission
						return
					}
				}
			}
		}()
	}

	for i := 0; i < 10; i++ {
		if err := engine.LoadPolicies(); err != nil {
			close(done)
			wg.Wait()
			t.Fatalf("reload %d failed: %v", i, err)
		}
	}
	close(done)
	wg.Wait()

	select {
	case evalErr := <-errCh:
		t.Fatalf("concurrent evaluate failed: %v", evalErr)
	default:
	}
}

func TestOPAEngine_HotReloadDoesNotPoisonCacheFromInFlightEval(t *testing.T) {
	logger := zaptest.NewLogger(t)
	ctx := context.Background()
	dir := t.TempDir()
	policyFile := filepath.Join(dir, "policy.rego")

	allowPolicy := `package shannon.task
default decision := {"allow": true, "reason": "initial allow"}
`
	if err := os.WriteFile(policyFile, []byte(allowPolicy), 0o644); err != nil {
		t.Fatal(err)
	}

	engine, err := NewOPAEngine(&Config{
		Enabled:     true,
		Mode:        ModeEnforce,
		Path:        dir,
		FailClosed:  true,
		Environment: "prod",
	}, logger)
	if err != nil {
		t.Fatalf("initial load failed: %v", err)
	}

	input := &PolicyInput{
		SessionID:   "s1",
		UserID:      "u1",
		AgentID:     "a1",
		Query:       "sensitive op",
		Mode:        "simple",
		Environment: "prod",
		Timestamp:   time.Now(),
	}

	// Deterministic synchronization: pause an in-flight Evaluate right after it computed
	// the old Allow=true decision and right before it attempts to write into e.cache.
	inFlightPaused := make(chan struct{})
	releaseInFlight := make(chan struct{})
	var hookOnce sync.Once
	engine.mu.Lock()
	engine.beforeCacheSet = func() {
		hookOnce.Do(func() {
			close(inFlightPaused)
			<-releaseInFlight
		})
	}
	engine.mu.Unlock()

	var wg sync.WaitGroup
	var staleDec *Decision
	var staleErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		staleDec, staleErr = engine.Evaluate(ctx, input)
	}()

	// Wait until the in-flight evaluation has finished evaluating the old allow policy
	<-inFlightPaused

	// Tighten policy to deny and hot-reload (which clears cache and bumps policyGen)
	denyPolicy := `package shannon.task
default decision := {"allow": false, "reason": "tightened deny"}
`
	if err := os.WriteFile(policyFile, []byte(denyPolicy), 0o644); err != nil {
		close(releaseInFlight)
		wg.Wait()
		t.Fatal(err)
	}
	if err := engine.LoadPolicies(); err != nil {
		close(releaseInFlight)
		wg.Wait()
		t.Fatalf("hot reload failed: %v", err)
	}

	// Let the in-flight evaluation finish; it must NOT poison the cache with Allow=true
	close(releaseInFlight)
	wg.Wait()
	if staleErr != nil || staleDec == nil || !staleDec.Allow {
		t.Fatalf("expected pre-reload in-flight evaluation to return initial allow, got dec=%+v err=%v", staleDec, staleErr)
	}

	// Clear hook before subsequent evaluation
	engine.mu.Lock()
	engine.beforeCacheSet = nil
	engine.mu.Unlock()

	// Next evaluation MUST observe the reloaded denying policy (cache was not poisoned)
	postReloadDec, err := engine.Evaluate(ctx, input)
	if err != nil {
		t.Fatalf("post-reload evaluate failed: %v", err)
	}
	if postReloadDec.Allow {
		t.Fatalf("cache poisoned by in-flight pre-reload evaluation: got Allow=true reason=%q, expected deny", postReloadDec.Reason)
	}
	if postReloadDec.Reason != "tightened deny" {
		t.Errorf("expected reason %q, got %q", "tightened deny", postReloadDec.Reason)
	}
}

func TestLoadConfigFromShannon_EnvOverridesTakePrecedence(t *testing.T) {
	t.Run("default_shannon_config_does_not_clobber_env_vars", func(t *testing.T) {
		t.Setenv("SHANNON_POLICY_ENABLED", "true")
		t.Setenv("SHANNON_POLICY_MODE", "enforce")
		t.Setenv("SHANNON_POLICY_PATH", "/custom/missing/policies")
		t.Setenv("SHANNON_POLICY_FAIL_CLOSED", "true")
		t.Setenv("SHANNON_POLICY_ENVIRONMENT", "prod")

		// Simulates DefaultShannonConfig().Policy when shannon.yaml is absent
		defaultMap := map[string]interface{}{
			"enabled":     false,
			"mode":        "off",
			"path":        "/app/config/opa/policies",
			"fail_closed": true,
			"environment": "dev",
		}

		cfg := LoadConfigFromShannon(defaultMap)
		if !cfg.Enabled {
			t.Fatal("expected SHANNON_POLICY_ENABLED=true to override DefaultShannonConfig enabled=false")
		}
		if cfg.Mode != ModeEnforce {
			t.Fatalf("expected Mode=%q, got %q", ModeEnforce, cfg.Mode)
		}
		if cfg.Path != "/custom/missing/policies" {
			t.Fatalf("expected Path=%q, got %q", "/custom/missing/policies", cfg.Path)
		}
		if !cfg.FailClosed {
			t.Fatal("expected FailClosed=true")
		}
		if cfg.Environment != "prod" {
			t.Fatalf("expected Environment=%q, got %q", "prod", cfg.Environment)
		}
	})

	t.Run("env_overrides_win_over_shannon_yaml_dry_run_and_fail_open", func(t *testing.T) {
		t.Setenv("SHANNON_POLICY_ENABLED", "")
		t.Setenv("SHANNON_POLICY_MODE", "enforce")
		t.Setenv("SHANNON_POLICY_PATH", "")
		t.Setenv("SHANNON_POLICY_FAIL_CLOSED", "true")
		t.Setenv("SHANNON_POLICY_ENVIRONMENT", "")

		yamlMap := map[string]interface{}{
			"enabled":     true,
			"mode":        "dry-run",
			"path":        "/app/config/opa/policies",
			"fail_closed": false,
			"environment": "staging",
		}

		cfg := LoadConfigFromShannon(yamlMap)
		if !cfg.Enabled {
			t.Fatal("expected Enabled=true from YAML")
		}
		if cfg.Mode != ModeEnforce {
			t.Fatalf("expected env SHANNON_POLICY_MODE=enforce to win, got %q", cfg.Mode)
		}
		if !cfg.FailClosed {
			t.Fatal("expected env SHANNON_POLICY_FAIL_CLOSED=true to win over YAML fail_closed=false")
		}
		if cfg.Environment != "staging" {
			t.Fatalf("expected YAML environment staging when env unset, got %q", cfg.Environment)
		}
	})

	t.Run("fail_closed_defaults_and_overrides", func(t *testing.T) {
		t.Run("yaml_omits_fail_closed_defaults_true", func(t *testing.T) {
			t.Setenv("SHANNON_POLICY_FAIL_CLOSED", "")
			cfg := LoadConfigFromShannon(map[string]interface{}{
				"enabled": true,
				"mode":    "enforce",
				"path":    "/test/path",
			})
			if !cfg.FailClosed {
				t.Fatal("expected FailClosed=true when omitted from YAML and env")
			}
		})

		t.Run("env_false_overrides_default_true", func(t *testing.T) {
			t.Setenv("SHANNON_POLICY_FAIL_CLOSED", "false")
			cfg := LoadConfigFromShannon(map[string]interface{}{
				"enabled": true,
				"mode":    "enforce",
				"path":    "/test/path",
			})
			if cfg.FailClosed {
				t.Fatal("expected SHANNON_POLICY_FAIL_CLOSED=false to override default")
			}
		})

		t.Run("yaml_false_applies_when_env_unset", func(t *testing.T) {
			t.Setenv("SHANNON_POLICY_FAIL_CLOSED", "")
			cfg := LoadConfigFromShannon(map[string]interface{}{
				"enabled":     true,
				"mode":        "dry-run",
				"path":        "/test/path",
				"fail_closed": false,
			})
			if cfg.FailClosed {
				t.Fatal("expected YAML fail_closed=false to apply when SHANNON_POLICY_FAIL_CLOSED is unset")
			}
		})
	})
}

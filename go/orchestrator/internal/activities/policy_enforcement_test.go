package activities

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Kocoro-lab/Shannon/go/orchestrator/internal/config"
	"go.temporal.io/sdk/testsuite"
	"go.uber.org/zap/zaptest"
)

func restorePolicyEngine(t *testing.T) {
	t.Helper()
	prev := GetPolicyEngine()
	t.Cleanup(func() {
		SetPolicyEngine(prev)
	})
}

func TestAuthorizeTeamAction_FailClosedScenarios(t *testing.T) {
	restorePolicyEngine(t)
	ctx := context.Background()
	req := TeamActionInput{
		Action:    "recruit",
		SessionID: "sec-session",
		UserID:    "attacker",
		AgentID:   "agent-1",
		Role:      "generalist",
	}

	t.Run("nil_engine_denies", func(t *testing.T) {
		SetPolicyEngine(nil)
		dec, err := AuthorizeTeamAction(ctx, req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dec.Allow {
			t.Fatalf("expected nil policy engine to deny, got allow=true reason=%q", dec.Reason)
		}
		if !strings.Contains(dec.Reason, "not initialized") {
			t.Errorf("expected not-initialized reason, got %q", dec.Reason)
		}
	})

	t.Run("failed_load_fail_closed_true_denies", func(t *testing.T) {
		SetPolicyEngine(nil)
		err := InitializePolicyEngineFromShannonConfig(&config.PolicyConfig{
			Enabled:     true,
			Mode:        "enforce",
			Path:        filepath.Join(t.TempDir(), "missing"),
			FailClosed:  true,
			Environment: "prod",
		})
		if err == nil {
			t.Fatal("expected initialization error for missing policies")
		}

		dec, authErr := AuthorizeTeamAction(ctx, req)
		if authErr != nil {
			t.Fatalf("unexpected error: %v", authErr)
		}
		if dec.Allow {
			t.Fatalf("expected deny after failed load (fail_closed=true), got allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("failed_load_fail_closed_false_still_denies", func(t *testing.T) {
		SetPolicyEngine(nil)
		err := InitializePolicyEngineFromShannonConfig(&config.PolicyConfig{
			Enabled:     true,
			Mode:        "enforce",
			Path:        filepath.Join(t.TempDir(), "missing"),
			FailClosed:  false,
			Environment: "prod",
		})
		if err == nil {
			t.Fatal("expected initialization error for missing policies")
		}

		dec, authErr := AuthorizeTeamAction(ctx, req)
		if authErr != nil {
			t.Fatalf("unexpected error: %v", authErr)
		}
		if dec.Allow {
			t.Fatalf("expected deny after failed load (fail_closed=false), got allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("failed_load_dry_run_mode_still_denies", func(t *testing.T) {
		SetPolicyEngine(nil)
		err := InitializePolicyEngineFromShannonConfig(&config.PolicyConfig{
			Enabled:     true,
			Mode:        "dry-run",
			Path:        filepath.Join(t.TempDir(), "missing"),
			FailClosed:  true,
			Environment: "staging",
		})
		if err == nil {
			t.Fatal("expected initialization error for missing policies in dry-run mode")
		}

		dec, authErr := AuthorizeTeamAction(ctx, req)
		if authErr != nil {
			t.Fatalf("unexpected error: %v", authErr)
		}
		if dec.Allow {
			t.Fatalf("expected deny after failed load in dry-run mode, got allow=true reason=%q", dec.Reason)
		}
	})

	t.Run("present_denying_policy_denies", func(t *testing.T) {
		dir := t.TempDir()
		regoSrc := "package shannon.task\ndefault decision := {\"allow\": false, \"reason\": \"team action denied\"}\n"
		if err := os.WriteFile(filepath.Join(dir, "deny.rego"), []byte(regoSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		err := InitializePolicyEngineFromShannonConfig(&config.PolicyConfig{
			Enabled:     true,
			Mode:        "enforce",
			Path:        dir,
			FailClosed:  true,
			Environment: "prod",
		})
		if err != nil {
			t.Fatalf("unexpected init error: %v", err)
		}

		dec, authErr := AuthorizeTeamAction(ctx, req)
		if authErr != nil {
			t.Fatalf("unexpected error: %v", authErr)
		}
		if dec.Allow {
			t.Fatalf("expected deny from loaded policy, got allow=true reason=%q", dec.Reason)
		}
		if dec.Reason != "team action denied" {
			t.Errorf("expected reason %q, got %q", "team action denied", dec.Reason)
		}
	})

	t.Run("explicitly_disabled_allows", func(t *testing.T) {
		err := InitializePolicyEngineFromShannonConfig(&config.PolicyConfig{
			Enabled:     false,
			Mode:        "off",
			FailClosed:  true,
			Environment: "dev",
		})
		if err != nil {
			t.Fatalf("unexpected init error for disabled policy: %v", err)
		}

		dec, authErr := AuthorizeTeamAction(ctx, req)
		if authErr != nil {
			t.Fatalf("unexpected error: %v", authErr)
		}
		if !dec.Allow {
			t.Fatalf("expected allow when policy explicitly disabled, got allow=false reason=%q", dec.Reason)
		}
		if dec.Reason != "policy engine disabled" {
			t.Errorf("expected reason %q, got %q", "policy engine disabled", dec.Reason)
		}
	})
}

func TestExecuteAgent_DeniesWithZeroBackendCallsOnPolicyFailure(t *testing.T) {
	restorePolicyEngine(t)

	// Start a TCP listener as a fake agent-core to prove zero backend connections occur on denial
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	defer ln.Close()

	var connCount atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connCount.Add(1)
			_ = conn.Close()
		}
	}()
	t.Setenv("AGENT_CORE_ADDR", ln.Addr().String())

	input := AgentExecutionInput{
		Query:     "dangerous operation",
		Mode:      "simple",
		AgentID:   "agent-1",
		SessionID: "session-1",
		UserID:    "attacker",
	}

	runExecuteAgent := func(t *testing.T) AgentExecutionResult {
		t.Helper()
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestActivityEnvironment()
		env.RegisterActivity(ExecuteAgent)
		val, execErr := env.ExecuteActivity(ExecuteAgent, input)
		if execErr != nil {
			t.Fatalf("unexpected ExecuteAgent error: %v", execErr)
		}
		var res AgentExecutionResult
		if err := val.Get(&res); err != nil {
			t.Fatalf("failed to decode ExecuteAgent result: %v", err)
		}
		return res
	}

	t.Run("nil_engine_denies_without_backend_call", func(t *testing.T) {
		connCount.Store(0)
		SetPolicyEngine(nil)

		res := runExecuteAgent(t)
		if res.Success {
			t.Fatalf("expected denied execution, got Success=true")
		}
		if !strings.Contains(res.Error, "denied by policy") {
			t.Errorf("expected policy denial error, got %q", res.Error)
		}
		if got := connCount.Load(); got != 0 {
			t.Fatalf("expected 0 backend connections on denial, got %d", got)
		}
	})

	t.Run("failed_policy_load_denies_without_backend_call", func(t *testing.T) {
		connCount.Store(0)
		SetPolicyEngine(nil)
		if initErr := InitializePolicyEngineFromShannonConfig(&config.PolicyConfig{
			Enabled:     true,
			Mode:        "enforce",
			Path:        filepath.Join(t.TempDir(), "missing"),
			FailClosed:  true,
			Environment: "prod",
		}); initErr == nil {
			t.Fatal("expected init error for missing policy directory")
		}

		res := runExecuteAgent(t)
		if res.Success {
			t.Fatalf("expected denied execution after failed policy load, got Success=true")
		}
		if !strings.Contains(res.Error, "denied by policy") {
			t.Errorf("expected policy denial error, got %q", res.Error)
		}
		if got := connCount.Load(); got != 0 {
			t.Fatalf("expected 0 backend connections on denial, got %d", got)
		}
	})

	t.Run("failed_policy_load_in_dry_run_mode_still_denies_without_backend_call", func(t *testing.T) {
		connCount.Store(0)
		SetPolicyEngine(nil)
		if initErr := InitializePolicyEngineFromShannonConfig(&config.PolicyConfig{
			Enabled:     true,
			Mode:        "dry-run",
			Path:        filepath.Join(t.TempDir(), "missing"),
			FailClosed:  true,
			Environment: "prod",
		}); initErr == nil {
			t.Fatal("expected init error for missing policy directory")
		}

		res := runExecuteAgent(t)
		if res.Success {
			t.Fatalf("expected denied execution in dry-run when policies failed to load, got Success=true")
		}
		if got := connCount.Load(); got != 0 {
			t.Fatalf("expected 0 backend connections on denial, got %d", got)
		}
	})

	t.Run("denying_policy_denies_without_backend_call", func(t *testing.T) {
		connCount.Store(0)
		dir := t.TempDir()
		regoSrc := "package shannon.task\ndefault decision := {\"allow\": false, \"reason\": \"blocked by policy\"}\n"
		if err := os.WriteFile(filepath.Join(dir, "deny.rego"), []byte(regoSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		if initErr := InitializePolicyEngineFromShannonConfig(&config.PolicyConfig{
			Enabled:     true,
			Mode:        "enforce",
			Path:        dir,
			FailClosed:  true,
			Environment: "prod",
		}); initErr != nil {
			t.Fatalf("unexpected init error: %v", initErr)
		}

		res := runExecuteAgent(t)
		if res.Success {
			t.Fatalf("expected denied execution, got Success=true")
		}
		if !strings.Contains(res.Error, "blocked by policy") {
			t.Errorf("expected denial reason, got %q", res.Error)
		}
		if got := connCount.Load(); got != 0 {
			t.Fatalf("expected 0 backend connections on denial, got %d", got)
		}
	})
}

func TestEnforceAgentPolicy_ForcedToolsDoesNotBypass(t *testing.T) {
	restorePolicyEngine(t)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv("LLM_SERVICE_URL", srv.URL)

	SetPolicyEngine(nil)
	if err := InitializePolicyEngineFromShannonConfig(&config.PolicyConfig{
		Enabled:     true,
		Mode:        "enforce",
		Path:        filepath.Join(t.TempDir(), "missing"),
		FailClosed:  true,
		Environment: "prod",
	}); err == nil {
		t.Fatal("expected init error")
	}

	denied, err := enforceAgentPolicy(context.Background(), AgentExecutionInput{
		Query:          "run tool",
		Mode:           "simple",
		AgentID:        "agent-1",
		SessionID:      "session-1",
		UserID:         "attacker",
		SuggestedTools: []string{"calculator"},
		ToolParameters: map[string]interface{}{"expression": "1+1"},
	}, "generalist", zaptest.NewLogger(t))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if denied == nil || denied.Success {
		t.Fatalf("expected policy denial on forced tools path, got %+v", denied)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("expected 0 HTTP hits to llm-service, got %d", got)
	}

	// Also exercise the full ExecuteAgent Temporal activity entrypoint on forced tools path
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(ExecuteAgent)
	val, execErr := env.ExecuteActivity(ExecuteAgent, AgentExecutionInput{
		Query:          "run tool",
		Mode:           "simple",
		AgentID:        "agent-1",
		SessionID:      "session-1",
		UserID:         "attacker",
		SuggestedTools: []string{"calculator"},
		ToolParameters: map[string]interface{}{"expression": "1+1"},
	})
	if execErr != nil {
		t.Fatalf("unexpected ExecuteAgent error: %v", execErr)
	}
	var res AgentExecutionResult
	if err := val.Get(&res); err != nil {
		t.Fatalf("failed to decode ExecuteAgent result: %v", err)
	}
	if res.Success {
		t.Fatalf("expected ExecuteAgent forced-tools path to deny, got Success=true")
	}
	if !strings.Contains(res.Error, "denied by policy") {
		t.Errorf("expected policy denial error, got %q", res.Error)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("expected 0 HTTP hits to llm-service after ExecuteAgent denial, got %d", got)
	}
}

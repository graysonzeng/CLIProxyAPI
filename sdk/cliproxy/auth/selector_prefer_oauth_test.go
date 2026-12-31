package auth

import (
	"context"
	"testing"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func testClaudeOAuthAuth(id string, priority string) *Auth {
	attrs := map[string]string{}
	if priority != "" {
		attrs["priority"] = priority
	}
	return &Auth{
		ID:         id,
		Provider:   "claude",
		Attributes: attrs,
		Metadata:   map[string]any{"email": "graysonzeng123@example.com"},
	}
}

func testOpenAICompatAuth(id, compatName, priority string) *Auth {
	attrs := map[string]string{"compat_name": compatName}
	if priority != "" {
		attrs["priority"] = priority
	}
	return &Auth{
		ID:         id,
		Provider:   "openai-compatibility",
		Attributes: attrs,
	}
}

func idsOf(auths []*Auth) []string {
	ids := make([]string, 0, len(auths))
	for _, auth := range auths {
		if auth == nil {
			ids = append(ids, "<nil>")
			continue
		}
		ids = append(ids, auth.ID)
	}
	return ids
}

func TestGetSelectorAvailableAuthsPrefersOAuthOnNewPickPool(t *testing.T) {
	t.Parallel()
	oauth := testClaudeOAuthAuth("claude-oauth", "0")
	compat := testOpenAICompatAuth("openai-compatibility:opencode2:eb0afaffa008", "opencode2", "0")
	got, err := getSelectorAvailableAuths(context.Background(), []*Auth{compat, oauth}, "claude", "", time.Now())
	if err != nil {
		t.Fatalf("getSelectorAvailableAuths: %v", err)
	}
	if len(got) != 1 || got[0] == nil || got[0].ID != "claude-oauth" {
		t.Fatalf("getSelectorAvailableAuths = %#v, want only claude oauth for first-pick pool", idsOf(got))
	}
}

func TestWeightedRoundRobinNewSessionPrefersClaudeOAuthOverCompat(t *testing.T) {
	t.Parallel()
	oauth := testClaudeOAuthAuth("claude-oauth", "0")
	compat := testOpenAICompatAuth("openai-compatibility:opencode2:eb0afaffa008", "opencode2", "0")
	available, err := getSelectorAvailableAuths(context.Background(), []*Auth{compat, oauth}, "claude", "claude-haiku-5-5", time.Now())
	if err != nil {
		t.Fatalf("getSelectorAvailableAuths: %v", err)
	}
	selector := &WeightedRoundRobinSelector{}
	for i := 0; i < 16; i++ {
		selected, errPick := selector.Pick(context.Background(), "claude", "claude-haiku-5-5", cliproxyexecutor.Options{}, available)
		if errPick != nil {
			t.Fatalf("Pick #%d: %v", i, errPick)
		}
		if selected == nil || selected.ID != "claude-oauth" {
			t.Fatalf("Pick #%d selected %#v, want claude-oauth first bind", i, selected)
		}
	}
}

func TestGetSelectorAvailableAuthsKeepsCompatWhenNoOAuth(t *testing.T) {
	t.Parallel()
	compat := testOpenAICompatAuth("openai-compatibility:opencode2:eb0afaffa008", "opencode2", "0")
	got, err := getSelectorAvailableAuths(context.Background(), []*Auth{compat}, "claude", "", time.Now())
	if err != nil {
		t.Fatalf("getSelectorAvailableAuths: %v", err)
	}
	if len(got) != 1 || got[0].ID != compat.ID {
		t.Fatalf("getSelectorAvailableAuths = %#v, want compat fallback when no oauth remains", idsOf(got))
	}
}

func TestHighestPriorityAuthsHonorsExplicitHigherCompatPriority(t *testing.T) {
	t.Parallel()
	oauth := testClaudeOAuthAuth("claude-oauth", "0")
	compat := testOpenAICompatAuth("openai-compatibility:opencode2:eb0afaffa008", "opencode2", "10")
	got, err := getSelectorAvailableAuths(context.Background(), []*Auth{compat, oauth}, "claude", "", time.Now())
	if err != nil {
		t.Fatalf("getSelectorAvailableAuths: %v", err)
	}
	if len(got) != 1 || got[0].ID != compat.ID {
		t.Fatalf("getSelectorAvailableAuths = %#v, want higher explicit compat priority", idsOf(got))
	}
}

type testMissRestorer struct {
	lookups int
}

func (r *testMissRestorer) HasSessionBindingRestorer() bool { return true }
func (r *testMissRestorer) LookupSessionBindingRestore(context.Context, pluginapi.SessionBindingRestoreLookupRequest) (pluginapi.SessionBindingRestoreLookupResponse, bool, func(time.Time, time.Time, bool, func() bool), error) {
	r.lookups++
	return pluginapi.SessionBindingRestoreLookupResponse{}, false, nil, nil
}
func (r *testMissRestorer) ObserveSessionBindingCommitted(pluginapi.SessionBindingRestoreEvent, func() bool) {}
func (r *testMissRestorer) ReleaseSessionBindingRestore(context.Context, pluginapi.SessionBindingRestoreReleaseEvent) {}

func TestSessionAffinityPickBindingCandidatePrefersOAuthOnDelegateAndHonorsAdvisor(t *testing.T) {
	t.Parallel()
	oauth := testClaudeOAuthAuth("claude-oauth", "0")
	compat := testOpenAICompatAuth("openai-compatibility:opencode2:eb0afaffa008", "opencode2", "0")
	available := []*Auth{compat, oauth}
	fallbackAuths := highestPriorityPreferredAuths(available)
	selector := NewSessionAffinitySelectorWithConfig(SessionAffinityConfig{
		TTL:      time.Hour,
		Fallback: &FillFirstSelector{},
	})
	t.Cleanup(selector.Stop)

	t.Run("delegating advisor falls back to highestPriorityPreferredAuths", func(t *testing.T) {
		advisor := &testBindingAdvisorScheduler{
			advisorActive: true,
			advise: func(context.Context, pluginapi.SchedulerPickRequest) (pluginapi.SchedulerPickResponse, bool, error) {
				return pluginapi.SchedulerPickResponse{Handled: true, DelegateBuiltin: "default"}, true, nil
			},
		}
		ctx := withSessionBindingAdvisor(context.Background(), advisor)
		var reservation *weightedReservation
		picked, advice, err := selector.pickBindingCandidate(ctx, "claude", "claude-haiku-5-5", cliproxyexecutor.Options{}, available, fallbackAuths, &reservation, false)
		if err != nil {
			t.Fatalf("pickBindingCandidate: %v", err)
		}
		if !advice.Called {
			t.Fatalf("expected advisor to be called")
		}
		if picked == nil || picked.ID != oauth.ID {
			t.Fatalf("picked = %#v, want %s when advisor delegates", picked, oauth.ID)
		}
	})

	t.Run("advisor explicit choice across available is honored", func(t *testing.T) {
		advisor := &testBindingAdvisorScheduler{
			advisorActive: true,
			advise: func(context.Context, pluginapi.SchedulerPickRequest) (pluginapi.SchedulerPickResponse, bool, error) {
				return pluginapi.SchedulerPickResponse{Handled: true, AuthID: compat.ID}, true, nil
			},
		}
		ctx := withSessionBindingAdvisor(context.Background(), advisor)
		var reservation *weightedReservation
		picked, advice, err := selector.pickBindingCandidate(ctx, "claude", "claude-haiku-5-5", cliproxyexecutor.Options{}, available, fallbackAuths, &reservation, false)
		if err != nil {
			t.Fatalf("pickBindingCandidate: %v", err)
		}
		if !advice.Called {
			t.Fatalf("expected advisor to be called")
		}
		if picked == nil || picked.ID != compat.ID {
			t.Fatalf("picked = %#v, want %s when advisor explicitly selects compat", picked, compat.ID)
		}
	})

	t.Run("preserveBinding fallback still prefers first-party oauth over compat", func(t *testing.T) {
		var reservation *weightedReservation
		picked, advice, err := selector.pickBindingCandidate(context.Background(), "claude", "claude-haiku-5-5", cliproxyexecutor.Options{}, available, fallbackAuths, &reservation, true)
		if err != nil {
			t.Fatalf("pickBindingCandidate(preserveBinding=true): %v", err)
		}
		if advice.Called {
			t.Fatalf("expected advisor not to be called without advisor in ctx")
		}
		if picked == nil || picked.ID != oauth.ID {
			t.Fatalf("picked = %#v, want %s on preserveBinding fallback", picked, oauth.ID)
		}
	})

	t.Run("preserveBinding skips advisor and falls back to highestPriorityPreferredAuths", func(t *testing.T) {
		advisor := &testBindingAdvisorScheduler{
			advisorActive: true,
			advise: func(context.Context, pluginapi.SchedulerPickRequest) (pluginapi.SchedulerPickResponse, bool, error) {
				return pluginapi.SchedulerPickResponse{Handled: true, AuthID: compat.ID}, true, nil
			},
		}
		ctx := withSessionBindingAdvisor(context.Background(), advisor)
		var reservation *weightedReservation
		picked, advice, err := selector.pickBindingCandidate(ctx, "claude", "claude-haiku-5-5", cliproxyexecutor.Options{}, available, fallbackAuths, &reservation, true)
		if err != nil {
			t.Fatalf("pickBindingCandidate(preserveBinding=true, with advisor): %v", err)
		}
		if advice.Called {
			t.Fatalf("expected advisor to be skipped when preserveBinding=true")
		}
		if picked == nil || picked.ID != oauth.ID {
			t.Fatalf("picked = %#v, want %s when preserveBinding skips advisor", picked, oauth.ID)
		}
	})
}

func TestSessionAffinityRestoreMissRefreshPrefersOAuthOverCompat(t *testing.T) {
	t.Parallel()
	oauth := testClaudeOAuthAuth("claude-oauth", "0")
	compat := testOpenAICompatAuth("openai-compatibility:opencode2:eb0afaffa008", "opencode2", "0")
	now := time.Date(2026, 12, 24, 19, 30, 0, 0, time.UTC)

	selector := NewSessionAffinitySelectorWithConfig(SessionAffinityConfig{
		TTL:      time.Hour,
		Fallback: &FillFirstSelector{},
	})
	selector.setNowFuncForTest(func() time.Time { return now }, now.Add(-5*time.Minute))
	t.Cleanup(selector.Stop)

	restorer := &testMissRestorer{}
	refreshed := false
	eval := &sessionBindingRestoreLiveEvaluator{
		isSelectorCurrent: func() bool { return true },
		refreshCandidates: func(time.Time) ([]*Auth, []*Auth, map[string]struct{}, error) {
			refreshed = true
			fresh := []*Auth{compat, oauth}
			return fresh, fresh, nil, nil
		},
	}

	ctx := withSessionBindingRestorer(context.Background(), restorer)
	ctx = withSessionBindingRestoreLiveEvaluator(ctx, eval)
	opts := newExplicitSessionOpts("sess-restore-miss-oauth-pref")

	picked, err := selector.Pick(ctx, "claude", "claude-haiku-5-5", opts, []*Auth{compat, oauth})
	if err != nil {
		t.Fatalf("Pick: %v", err)
	}
	if restorer.lookups != 1 {
		t.Fatalf("restorer.lookups = %d, want 1", restorer.lookups)
	}
	if !refreshed {
		t.Fatalf("expected refreshCandidatesAfterLookup to run after restore miss")
	}
	if picked == nil || picked.ID != oauth.ID {
		t.Fatalf("picked = %#v, want %s after restore miss refresh", picked, oauth.ID)
	}
}

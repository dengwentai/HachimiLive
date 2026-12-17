package core

import (
	"testing"
)

func TestDecideCheckedClickHitSnapWrongAndUnlabelled(t *testing.T) {
	snap := AXSnapshot{
		Items: []AXItem{
			{Key: "1", Line: `button "Send" (1500,900)`},
			{Key: "2", Line: `button "Cancel" (1300,900)`},
			{Key: "3", Line: `input "Address and search bar" [val="lichess.org"] (715,63)`},
			{Key: "4", Line: `button "More" (400,200)`},
			{Key: "5", Line: `button "More" (1400,200)`},
		},
	}

	hit := DecideCheckedClick(715, 63, "Address and search bar", ElementInfo{
		Found: true, Role: "Edit", Title: "Address and search bar",
	}, snap, 1920)
	if hit.Outcome != ClickCheckHit {
		t.Fatalf("expected ClickCheckHit, got %v", hit)
	}

	nearSnap := DecideCheckedClick(1410, 880, "Send", ElementInfo{Found: false}, snap, 1920)
	if nearSnap.Outcome != ClickCheckMoved || nearSnap.SnapX != 1500 || nearSnap.SnapY != 900 || nearSnap.SnapLabel != "Send" {
		t.Fatalf("expected nearby snap to Send (1500,900), got %+v", nearSnap)
	}

	exactAnywhere := DecideCheckedClick(200, 200, "Send", ElementInfo{Found: false}, snap, 1920)
	if exactAnywhere.Outcome != ClickCheckMoved || exactAnywhere.SnapX != 1500 || exactAnywhere.SnapY != 900 {
		t.Fatalf("expected unique exact match snap anywhere to Send, got %+v", exactAnywhere)
	}

	ambiguousFar := DecideCheckedClick(900, 600, "More", ElementInfo{
		Found: true, Role: "Button", Title: "Cancel",
	}, snap, 1920)
	if ambiguousFar.Outcome != ClickCheckWrong || ambiguousFar.UnderLabel != "Cancel" {
		t.Fatalf("expected ClickCheckWrong for ambiguous far target over Cancel, got %+v", ambiguousFar)
	}

	unlabelled := DecideCheckedClick(1152, 577, "white rook g4", ElementInfo{
		Found: true, Role: "Group", Title: "",
	}, snap, 1920)
	if unlabelled.Outcome != ClickCheckUnknown {
		t.Fatalf("expected ClickCheckUnknown on unlabelled board Group, got %+v", unlabelled)
	}
}

func TestDecideCheckedClickMacOSAXRoles(t *testing.T) {
	snap := AXSnapshot{}

	for _, role := range []string{"AXButton", "AXTextField", "AXMenuItem", "AXLink"} {
		res := DecideCheckedClick(500, 500, "Submit", ElementInfo{
			Found: true,
			Role:  role,
			Title: "Cancel",
		}, snap, 1920)
		if res.Outcome != ClickCheckWrong || res.UnderLabel != "Cancel" || res.UnderRole != role {
			t.Fatalf("role %q: expected ClickCheckWrong over Cancel, got %+v", role, res)
		}
	}

	for _, role := range []string{"AXGroup", "AXStaticText"} {
		res := DecideCheckedClick(500, 500, "Submit", ElementInfo{
			Found: true,
			Role:  role,
			Title: "Canvas Container",
		}, snap, 1920)
		if res.Outcome != ClickCheckUnknown {
			t.Fatalf("role %q: expected ClickCheckUnknown for non-actionable role, got %+v", role, res)
		}
	}
}

func TestOrchestratorSemanticSnapAndAXDedup(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	drv.axSnap = AXSnapshot{
		Items: []AXItem{
			{Key: "1", Line: `button "Send" (1000,700)`},
			{Key: "2", Line: `button "Cancel" (600,700)`},
		},
	}

	orch := NewOrchestrator(dialer, drv, LiveConfig{Mode: LiveModeSilent}, nil)
	defer orch.Close()

	if err := orch.SubmitInstruction("Click Send"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "c-snap",
			Name: "click",
			Args: map[string]any{"x": 719, "y": 875, "target": "Send"},
		}},
	}
	sess.waitFor(t, "snap tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })
	drv.mu.Lock()
	if len(drv.chunks) != 1 || drv.chunks[0].Actions[0].X != 1000 || drv.chunks[0].Actions[0].Y != 700 {
		drv.mu.Unlock()
		t.Fatalf("expected snapped click at (1000,700), got %+v", drv.chunks)
	}
	drv.mu.Unlock()
	if sess.toolResps[0][0].Response["snapped_to"] != "Send" {
		t.Fatalf("expected snapped_to=Send, got %+v", sess.toolResps[0][0].Response)
	}
	if _, hasAX := sess.toolResps[0][0].Response["ax_snapshot"]; !hasAX {
		t.Fatalf("expected initial AX snapshot attached on first STATIC turn")
	}

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "c-dedup",
			Name: "click",
			Args: map[string]any{"x": 781, "y": 875},
		}},
	}
	sess.waitFor(t, "dedup tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 2 })
	if _, hasAX := sess.toolResps[1][0].Response["ax_snapshot"]; hasAX {
		t.Fatalf("expected identical AX snapshot deduplicated on second turn")
	}
}

package core

import (
	"strings"
	"time"
)

type continuationState uint8

const (
	contIdle continuationState = iota
	contAwaitingAction
	contNudgeSent
)

const (
	maxPinnedConstraints = 3
	maxPinnedGoalRunes   = 240
	maxMemoryEntries     = 6
	maxMemoryEntryRunes  = 120
	axCacheTTL           = 1000 * time.Millisecond
)

type taskGuard struct {
	goal        string
	constraints []string
	uncertain   bool
	cont        continuationState
}

func (g *taskGuard) Start(goal string) {
	g.goal = strings.TrimSpace(goal)
	g.constraints = nil
	g.uncertain = false
	g.cont = contAwaitingAction
}

func (g *taskGuard) AddConstraint(text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	if g.goal == "" {
		g.Start(trimmed)
		return
	}
	if trimmed != g.goal {
		dup := false
		for _, c := range g.constraints {
			if c == trimmed {
				dup = true
				break
			}
		}
		if !dup {
			g.constraints = append(g.constraints, trimmed)
			if len(g.constraints) > maxPinnedConstraints {
				g.constraints = append([]string(nil), g.constraints[len(g.constraints)-maxPinnedConstraints:]...)
			}
		}
	}
	g.uncertain = false
	g.cont = contAwaitingAction
}

func (g *taskGuard) OnToolDispatched() {
	g.cont = contIdle
}

func (g *taskGuard) ExpectNextAction() {
	if g.goal != "" {
		g.cont = contAwaitingAction
	}
}

func (g *taskGuard) OnStepOutcome(uncertain bool) {
	g.uncertain = uncertain
}

func (g *taskGuard) ConsumeDoneHold() bool {
	if g.uncertain {
		g.uncertain = false
		return true
	}
	return false
}

func (g *taskGuard) TakeContinuationNudge() (string, bool) {
	if g.goal != "" && g.cont == contAwaitingAction {
		g.cont = contNudgeSent
		return g.PinnedGoal(), true
	}
	return "", false
}

func (g *taskGuard) PinnedGoal() string {
	if g.goal == "" {
		return ""
	}
	s := g.goal
	if len(g.constraints) > 0 {
		s = g.goal + " | User constraints: " + strings.Join(g.constraints, "; ")
	}
	runes := []rune(s)
	if len(runes) > maxPinnedGoalRunes {
		return string(runes[:maxPinnedGoalRunes-3]) + "..."
	}
	return s
}

func (g *taskGuard) Goal() string {
	return g.goal
}

func (g *taskGuard) Reset() {
	*g = taskGuard{}
}

type axCache struct {
	snap  AXSnapshot
	at    time.Time
	valid bool
}

func (c *axCache) Get(now time.Time, ttl time.Duration) (AXSnapshot, bool) {
	if !c.valid || now.Sub(c.at) > ttl {
		return AXSnapshot{}, false
	}
	return c.snap, true
}

func (c *axCache) Set(snap AXSnapshot, now time.Time) {
	c.snap = snap
	c.at = now
	c.valid = true
}

func (c *axCache) Invalidate() {
	*c = axCache{}
}

type memoryTurn struct {
	Role string
	Text string
}

type sessionMemory struct {
	entries []memoryTurn
}

func (m *sessionMemory) Record(role, text string) {
	role = strings.TrimSpace(role)
	text = strings.Join(strings.Fields(text), " ")
	if role == "" || text == "" {
		return
	}
	runes := []rune(text)
	if len(runes) > maxMemoryEntryRunes {
		text = string(runes[:maxMemoryEntryRunes-3]) + "..."
	}
	if n := len(m.entries); n > 0 {
		last := m.entries[n-1]
		if last.Role == role && last.Text == text {
			return
		}
	}
	m.entries = append(m.entries, memoryTurn{Role: role, Text: text})
	if len(m.entries) > maxMemoryEntries {
		m.entries = append([]memoryTurn(nil), m.entries[len(m.entries)-maxMemoryEntries:]...)
	}
}

func (m *sessionMemory) Format() string {
	if len(m.entries) == 0 {
		return ""
	}
	parts := make([]string, len(m.entries))
	for i, e := range m.entries {
		parts[i] = e.Role + ": " + e.Text
	}
	return strings.Join(parts, " | ")
}

func (m *sessionMemory) Reset() {
	m.entries = nil
}

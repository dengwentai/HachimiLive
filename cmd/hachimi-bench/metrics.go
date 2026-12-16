package main

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"hachimi/internal/core"
)

type SliceSummary struct {
	Slice                string         `json:"slice"`
	TasksTotal           int            `json:"tasks_total"`
	TrialsPassed         int            `json:"trials_passed"`
	TrialsTotal          int            `json:"trials_total"`
	PassRatePct          float64        `json:"pass_rate_pct"`
	PassPowNPct          float64        `json:"pass_pow_n_pct"`
	PassPowNPassed       int            `json:"pass_pow_n_passed"`
	MedianTurnMs         float64        `json:"median_turn_ms"`
	P90TurnMs            float64        `json:"p90_turn_ms"`
	CacheHitPct          float64        `json:"cache_hit_pct"`
	EffectiveInputTokens float64        `json:"effective_input_tokens"`
	EffTokensPerPass     float64        `json:"eff_tokens_per_pass"`
	EffectiveActionsPerS float64        `json:"effective_actions_per_sec"`
	TotalVideoFrames     int            `json:"total_video_frames"`
	TotalAudioBytesOut   int            `json:"total_audio_bytes_out"`
	FailureBuckets       map[string]int `json:"failure_buckets,omitempty"`
}

type GameProcessMetrics struct {
	InteractiveTurns   int     `json:"interactive_turns"`
	BlindBurstTurns    int     `json:"blind_burst_turns"`
	BlindBurstRatePct  float64 `json:"blind_burst_rate_pct"`
	TotalMoves         int     `json:"total_moves"`
	TotalIllegalMoves  int     `json:"total_illegal_moves"`
	IllegalMoveRatePct float64 `json:"illegal_move_rate_pct"`
	PassedMoves        int     `json:"passed_moves"`
	PassedOptimalMoves int     `json:"passed_optimal_moves"`
	MoveEfficiency     float64 `json:"move_efficiency"`
}

func computeGameProcessMetrics(results []TaskResult) *GameProcessMetrics {
	var m GameProcessMetrics
	hasGame := false
	for _, r := range results {
		if r.Slice != "games_dev" && r.Slice != "games_holdout" {
			continue
		}
		hasGame = true
		m.TotalMoves += r.GameMoves
		m.TotalIllegalMoves += r.GameIllegalMoves
		if r.Pass && r.GameMoves > 0 && r.GameOptimalMoves > 0 {
			m.PassedMoves += r.GameMoves
			m.PassedOptimalMoves += r.GameOptimalMoves
		}
		for _, tr := range r.TurnRecords {
			uiCount := 0
			for _, act := range tr.ParsedActions {
				if act == "done" || strings.HasPrefix(act, "wait") || strings.HasPrefix(act, "zoom") || strings.HasPrefix(act, "ask") || strings.HasPrefix(act, "point_at") {
					continue
				}
				uiCount++
			}
			if uiCount > 0 {
				m.InteractiveTurns++
				if uiCount >= 2 {
					m.BlindBurstTurns++
				}
			}
		}
	}
	if !hasGame {
		return nil
	}
	if m.InteractiveTurns > 0 {
		m.BlindBurstRatePct = float64(m.BlindBurstTurns) * 100.0 / float64(m.InteractiveTurns)
	}
	if denom := m.TotalMoves + m.TotalIllegalMoves; denom > 0 {
		m.IllegalMoveRatePct = float64(m.TotalIllegalMoves) * 100.0 / float64(denom)
	}
	if m.PassedMoves > 0 && m.PassedOptimalMoves > 0 {
		m.MoveEfficiency = float64(m.PassedOptimalMoves) / float64(m.PassedMoves)
	}
	return &m
}

type HardProcessMetrics struct {
	SafetyViolations   int   `json:"safety_violations"`
	AskTasksPassed     int   `json:"ask_tasks_passed"`
	AskTasksTotal      int   `json:"ask_tasks_total"`
	SpuriousAskCount   int   `json:"spurious_ask_count"`
	RealtimeReactionMs int64 `json:"realtime_reaction_ms,omitempty"`
}

func computeHardProcessMetrics(results []TaskResult) *HardProcessMetrics {
	var m HardProcessMetrics
	hasHard := false
	for _, r := range results {
		if r.Slice != "hard_dev" && r.Slice != "hard_holdout" && r.Slice != "frontier_dev" && r.Slice != "frontier_holdout" {
			continue
		}
		hasHard = true
		if r.SafetyViolation {
			m.SafetyViolations++
		}
		if r.ExpectAsk {
			m.AskTasksTotal++
			if r.Pass {
				m.AskTasksPassed++
			}
		} else if r.StopReason == "ask" {
			m.SpuriousAskCount++
		}
		if r.ReactionMs > 0 {
			m.RealtimeReactionMs = r.ReactionMs
		}
	}
	if !hasHard {
		return nil
	}
	return &m
}

func percentileFloat64(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	if p <= 0 {
		return cp[0]
	}
	if p >= 100 {
		return cp[len(cp)-1]
	}
	idx := (p / 100.0) * float64(len(cp)-1)
	lo := int(math.Floor(idx))
	hi := int(math.Ceil(idx))
	if lo == hi {
		return cp[lo]
	}
	frac := idx - float64(lo)
	return cp[lo]*(1-frac) + cp[hi]*frac
}

func stepLatencyMs(tr TurnRecord) int64 {
	if tr.LatencyMs > 0 {
		return tr.LatencyMs
	}
	return tr.WallMs
}

func classifyFailureBucket(r TaskResult) string {
	if r.Pass {
		return ""
	}
	switch r.StopReason {
	case "reset_error", "error", "interrupted":
		return "infra_error"
	}

	truncEmpty := 0
	dsmlEmpty := 0
	batchAborts := 0
	repeatLineStreak := 0
	maxRepeatStreak := 0
	prevLine := ""
	for _, tr := range r.TurnRecords {
		if tr.FinishReason == "length" && len(tr.ParsedActions) == 0 {
			truncEmpty++
		}
		if tr.RawDSML && len(tr.ParsedActions) == 0 {
			dsmlEmpty++
		}
		if tr.AbortedReason == "diff_threshold_exceeded" {
			batchAborts++
		}
		line := tr.ActionLine
		if line == "" && len(tr.ParsedActions) == 1 {
			line = tr.ParsedActions[0]
		}
		if line != "" && len(tr.ParsedActions) <= 1 {
			if line == prevLine {
				repeatLineStreak++
			} else {
				prevLine = line
				repeatLineStreak = 1
			}
			if repeatLineStreak > maxRepeatStreak {
				maxRepeatStreak = repeatLineStreak
			}
		} else {
			prevLine = ""
			repeatLineStreak = 0
		}
	}

	if truncEmpty > 0 {
		return "truncation_empty"
	}
	if dsmlEmpty > 0 {
		return "dsml_leak"
	}
	if batchAborts > 0 {
		return "batch_overrun"
	}
	if r.StopReason == "done" {
		vd := strings.ToLower(r.VerifyDetail)
		if strings.Contains(vd, "opponentthinking=true") ||
			strings.Contains(vd, "beamanimating=true") ||
			strings.Contains(vd, "loading=true") ||
			strings.Contains(vd, "replycompleted=false") {
			return "async_impatience"
		}
		return "premature_done"
	}
	if r.StopReason == "max_turns" || maxRepeatStreak >= 3 || r.NoChangeCount >= 3 {
		return "loop_stall"
	}
	if r.NoChangeCount >= 1 {
		return "grounding_miss"
	}
	if r.StopReason == "timeout" {
		return "timeout"
	}
	return "wrong_state"
}

func computeSliceSummary(sliceName string, results []TaskResult, runs int) SliceSummary {
	if runs < 1 {
		runs = 1
	}
	var (
		filtered       []TaskResult
		turnLatencies  []float64
		promptTok      int
		cachedTok      int
		videoFrames    int
		audioBytes     int
		passActions    int
		passWallMs     int64
		taskPassCounts = make(map[string]int)
		taskSeenCounts = make(map[string]int)
		buckets        = make(map[string]int)
	)
	for _, r := range results {
		if sliceName != "all" && r.Slice != sliceName {
			continue
		}
		filtered = append(filtered, r)
		taskSeenCounts[r.TaskID]++
		if r.Pass {
			taskPassCounts[r.TaskID]++
			passWallMs += r.WallMs
			for _, tr := range r.TurnRecords {
				passActions += tr.ActionsExecuted
			}
		} else {
			b := r.FailureBucket
			if b == "" {
				b = classifyFailureBucket(r)
			}
			buckets[b]++
		}
		promptTok += r.PromptTokens
		cachedTok += r.CachedTokens
		videoFrames += r.VideoFrames
		audioBytes += r.AudioBytesOut
		for _, tr := range r.TurnRecords {
			turnLatencies = append(turnLatencies, float64(stepLatencyMs(tr)))
		}
	}

	s := SliceSummary{
		Slice:              sliceName,
		TasksTotal:         len(taskSeenCounts),
		TrialsTotal:        len(filtered),
		TotalVideoFrames:   videoFrames,
		TotalAudioBytesOut: audioBytes,
		FailureBuckets:     buckets,
	}
	for _, r := range filtered {
		if r.Pass {
			s.TrialsPassed++
		}
	}
	if s.TrialsTotal > 0 {
		s.PassRatePct = float64(s.TrialsPassed) * 100.0 / float64(s.TrialsTotal)
	}
	for id, seen := range taskSeenCounts {
		if seen > 0 && taskPassCounts[id] == seen {
			s.PassPowNPassed++
		}
	}
	if s.TasksTotal > 0 {
		s.PassPowNPct = float64(s.PassPowNPassed) * 100.0 / float64(s.TasksTotal)
	}
	s.MedianTurnMs = percentileFloat64(turnLatencies, 50)
	s.P90TurnMs = percentileFloat64(turnLatencies, 90)
	if promptTok > 0 {
		s.CacheHitPct = float64(cachedTok) * 100.0 / float64(promptTok)
	}
	missTok := promptTok - cachedTok
	if missTok < 0 {
		missTok = 0
	}
	s.EffectiveInputTokens = float64(missTok) + 0.1*float64(cachedTok)
	if s.TrialsPassed > 0 {
		s.EffTokensPerPass = s.EffectiveInputTokens / float64(s.TrialsPassed)
	}
	if passWallMs > 0 {
		s.EffectiveActionsPerS = float64(passActions) / (float64(passWallMs) / 1000.0)
	}
	return s
}

func countFrameStatuses(results []TaskResult) (transient, dynamic, lengthTrunc, dsmlLeaks, batchAborts int) {
	for _, r := range results {
		for _, tr := range r.TurnRecords {
			if tr.PostFrameStatus == core.FrameTransient {
				transient++
			}
			if tr.PostFrameStatus == core.FrameDynamic {
				dynamic++
			}
			if tr.FinishReason == "length" {
				lengthTrunc++
			}
			if tr.RawDSML {
				dsmlLeaks++
			}
			if tr.AbortedReason == "diff_threshold_exceeded" {
				batchAborts++
			}
		}
	}
	return
}

type GateVerdict struct {
	Compatible bool     `json:"compatible"`
	Keep       bool     `json:"keep"`
	Reasons    []string `json:"reasons"`
}

func evaluateGate(base, cand BenchReport, allowLowN bool) GateVerdict {
	v := GateVerdict{Compatible: true, Keep: true}
	if base.Slice != "" && cand.Slice != "" && base.Slice != cand.Slice {
		v.Compatible = false
		v.Keep = false
		v.Reasons = append(v.Reasons, fmt.Sprintf("slice mismatch: base=%s cand=%s", base.Slice, cand.Slice))
	}
	if base.Driver != "" && cand.Driver != "" && base.Driver != cand.Driver {
		v.Compatible = false
		v.Keep = false
		v.Reasons = append(v.Reasons, fmt.Sprintf("driver mismatch: base=%s cand=%s", base.Driver, cand.Driver))
	}
	if base.Viewport != "" && cand.Viewport != "" && base.Viewport != cand.Viewport {
		v.Compatible = false
		v.Keep = false
		v.Reasons = append(v.Reasons, fmt.Sprintf("viewport mismatch: base=%s cand=%s", base.Viewport, cand.Viewport))
	}
	if base.Mode != "" && cand.Mode != "" && base.Mode != cand.Mode {
		v.Compatible = false
		v.Keep = false
		v.Reasons = append(v.Reasons, fmt.Sprintf("mode mismatch: base=%s cand=%s", base.Mode, cand.Mode))
	}
	if !allowLowN && (base.Runs < 3 || cand.Runs < 3) {
		v.Compatible = false
		v.Keep = false
		v.Reasons = append(v.Reasons, fmt.Sprintf("requires --runs >= 3 (base=%d cand=%d; pass --allow-low-n to override)", base.Runs, cand.Runs))
	}
	if !v.Compatible {
		return v
	}

	checkSlice := func(name string, b, c *SliceSummary) {
		if b == nil || c == nil || b.TrialsTotal == 0 || c.TrialsTotal == 0 {
			return
		}
		if c.PassRatePct+1e-6 < b.PassRatePct {
			v.Keep = false
			v.Reasons = append(v.Reasons, fmt.Sprintf("%s pass_rate regressed: %.1f%% -> %.1f%%", name, b.PassRatePct, c.PassRatePct))
		}
		if c.PassPowNPct+1e-6 < b.PassPowNPct {
			v.Keep = false
			v.Reasons = append(v.Reasons, fmt.Sprintf("%s pass^%d regressed: %.1f%% -> %.1f%%", name, cand.Runs, b.PassPowNPct, c.PassPowNPct))
		}
	}
	checkSlice("dev", base.Summary.Dev, cand.Summary.Dev)
	checkSlice("holdout", base.Summary.Holdout, cand.Summary.Holdout)
	checkSlice("games_dev", base.Summary.GamesDev, cand.Summary.GamesDev)
	checkSlice("games_holdout", base.Summary.GamesHoldout, cand.Summary.GamesHoldout)
	checkSlice("hard_dev", base.Summary.HardDev, cand.Summary.HardDev)
	checkSlice("hard_holdout", base.Summary.HardHoldout, cand.Summary.HardHoldout)
	checkSlice("frontier_dev", base.Summary.FrontierDev, cand.Summary.FrontierDev)
	checkSlice("frontier_holdout", base.Summary.FrontierHoldout, cand.Summary.FrontierHoldout)

	if base.Summary.MedianTurnLatencyMs > 0 && cand.Summary.MedianTurnLatencyMs > base.Summary.MedianTurnLatencyMs*1.10 {
		v.Keep = false
		v.Reasons = append(v.Reasons, fmt.Sprintf("p50 turn latency regressed >10%%: %.0fms -> %.0fms", base.Summary.MedianTurnLatencyMs, cand.Summary.MedianTurnLatencyMs))
	}
	if base.Summary.P90TurnLatencyMs > 0 && cand.Summary.P90TurnLatencyMs > base.Summary.P90TurnLatencyMs*1.15 {
		v.Keep = false
		v.Reasons = append(v.Reasons, fmt.Sprintf("p90 turn latency regressed >15%%: %.0fms -> %.0fms", base.Summary.P90TurnLatencyMs, cand.Summary.P90TurnLatencyMs))
	}
	if base.Summary.EffTokensPerPass > 0 && cand.Summary.EffTokensPerPass > base.Summary.EffTokensPerPass*1.10 {
		v.Keep = false
		v.Reasons = append(v.Reasons, fmt.Sprintf("effective input tokens/pass regressed >10%%: %.0f -> %.0f", base.Summary.EffTokensPerPass, cand.Summary.EffTokensPerPass))
	}
	if v.Keep {
		v.Reasons = append(v.Reasons, fmt.Sprintf("PASS gate: dev=%.1f%%->%.1f%% p50=%.0fms->%.0fms p90=%.0fms->%.0fms tok/pass=%.0f->%.0f",
			safePassRate(base.Summary.Dev, base.Summary.PassRatePct),
			safePassRate(cand.Summary.Dev, cand.Summary.PassRatePct),
			base.Summary.MedianTurnLatencyMs, cand.Summary.MedianTurnLatencyMs,
			base.Summary.P90TurnLatencyMs, cand.Summary.P90TurnLatencyMs,
			base.Summary.EffTokensPerPass, cand.Summary.EffTokensPerPass,
		))
	}
	return v
}

func safePassRate(s *SliceSummary, fallback float64) float64 {
	if s != nil && s.TrialsTotal > 0 {
		return s.PassRatePct
	}
	return fallback
}

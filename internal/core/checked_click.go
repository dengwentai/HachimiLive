package core

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type ClickCheckOutcome int

const (
	ClickCheckUnknown ClickCheckOutcome = iota
	ClickCheckHit
	ClickCheckMoved
	ClickCheckWrong
)

type AXControl struct {
	Role  string
	Label string
	X     int
	Y     int
}

type ClickCheckResult struct {
	Outcome    ClickCheckOutcome
	SnapX      int
	SnapY      int
	SnapLabel  string
	SnapRole   string
	UnderLabel string
	UnderRole  string
}

var axControlLineRe = regexp.MustCompile(`^([a-zA-Z_]+)\s+"([^"]*)"(?:\s+\[[^\]]*\])*\s+\((\d+),(\d+)\)\s*$`)

const (
	clickSnapBasePx      = 160.0
	clickExactMatchScore = 10
	deadClickRadiusPx    = 24.0
	deadClickMaxStrikes  = 2
	wrongConfirmRadiusPx = 14.0
)

func ParseAXControl(line string) (AXControl, bool) {
	m := axControlLineRe.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return AXControl{}, false
	}
	x, errX := strconv.Atoi(m[3])
	y, errY := strconv.Atoi(m[4])
	if errX != nil || errY != nil {
		return AXControl{}, false
	}
	label := strings.TrimSpace(m[2])
	if label == "" {
		return AXControl{}, false
	}
	return AXControl{
		Role:  strings.ToLower(m[1]),
		Label: label,
		X:     x,
		Y:     y,
	}, true
}

func primaryControlName(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexAny(s, ",，"); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return strings.TrimSuffix(s, "…")
}

func tokenizeSemanticWords(raw string) []string {
	cleaned := primaryControlName(raw)
	if cleaned == "" {
		return nil
	}
	var out []string
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			out = append(out, buf.String())
			buf.Reset()
		}
	}
	for _, r := range strings.ToLower(cleaned) {
		switch {
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			flush()
			out = append(out, string(r))
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			buf.WriteRune(r)
		default:
			flush()
		}
	}
	flush()
	return out
}

func semanticLabelScore(label string, targetWords []string) int {
	if len(targetWords) == 0 {
		return 0
	}
	labelWords := tokenizeSemanticWords(label)
	if len(labelWords) == 0 {
		return 0
	}
	if len(labelWords) == len(targetWords) {
		same := true
		for i := range labelWords {
			if labelWords[i] != targetWords[i] {
				same = false
				break
			}
		}
		if same {
			return clickExactMatchScore
		}
	}

	labelSet := make(map[string]struct{}, len(labelWords))
	for _, w := range labelWords {
		labelSet[w] = struct{}{}
	}
	matched := 0
	for _, tw := range targetWords {
		if _, ok := labelSet[tw]; ok {
			matched++
		}
	}
	if matched == len(targetWords) {
		extra := len(labelWords) - len(targetWords)
		score := 8 - extra
		if score < 4 {
			score = 4
		}
		return score
	}

	targetJoined := strings.Join(targetWords, "")
	labelJoined := strings.Join(labelWords, "")
	if len([]rune(targetJoined)) >= 2 && strings.Contains(labelJoined, targetJoined) {
		return 6
	}
	if len([]rune(labelJoined)) >= 2 && strings.Contains(targetJoined, labelJoined) {
		return 5
	}
	if len(targetWords) >= 2 && matched*2 >= len(targetWords) && matched >= 2 {
		return 3
	}
	return 0
}

func isActionableElementRole(role string) bool {
	r := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(role)), "ax")
	switch r {
	case "button", "splitbutton", "menubutton", "popupbutton",
		"link", "hyperlink",
		"input", "edit", "textfield", "searchfield", "textarea",
		"combobox", "checkbox", "radio", "radiobutton",
		"tab", "tabitem", "menuitem", "switch", "slider", "spinner",
		"listitem", "treeitem", "disclosuretriangle", "row":
		return true
	default:
		return false
	}
}

func elementDisplayLabel(info ElementInfo) string {
	if s := strings.TrimSpace(info.Title); s != "" {
		return s
	}
	return strings.TrimSpace(info.Description)
}

func DecideCheckedClick(aimX, aimY int, target string, under ElementInfo, snapshot AXSnapshot, screenW int) ClickCheckResult {
	targetWords := tokenizeSemanticWords(target)
	if len(targetWords) == 0 {
		return ClickCheckResult{Outcome: ClickCheckUnknown}
	}

	underLabel := elementDisplayLabel(under)
	if under.Found && underLabel != "" && semanticLabelScore(underLabel, targetWords) > 0 {
		return ClickCheckResult{
			Outcome:    ClickCheckHit,
			UnderLabel: underLabel,
			UnderRole:  under.Role,
		}
	}

	snapRadius := clickSnapBasePx
	if screenW > DefaultScreenWidth {
		snapRadius = clickSnapBasePx * float64(screenW) / float64(DefaultScreenWidth)
	}

	type candidate struct {
		ctrl  AXControl
		score int
		dist  float64
	}
	var scored []candidate
	for _, item := range snapshot.Items {
		ctrl, ok := ParseAXControl(item.Line)
		if !ok || ctrl.X < 0 || ctrl.Y < 0 {
			continue
		}
		sc := semanticLabelScore(ctrl.Label, targetWords)
		if sc <= 0 {
			continue
		}
		d := math.Hypot(float64(ctrl.X-aimX), float64(ctrl.Y-aimY))
		scored = append(scored, candidate{ctrl: ctrl, score: sc, dist: d})
	}

	var bestNear *candidate
	for i := range scored {
		c := &scored[i]
		if c.dist > snapRadius {
			continue
		}
		if bestNear == nil || c.score > bestNear.score || (c.score == bestNear.score && c.dist < bestNear.dist) {
			bestNear = c
		}
	}
	if bestNear != nil {
		return ClickCheckResult{
			Outcome:    ClickCheckMoved,
			SnapX:      bestNear.ctrl.X,
			SnapY:      bestNear.ctrl.Y,
			SnapLabel:  bestNear.ctrl.Label,
			SnapRole:   bestNear.ctrl.Role,
			UnderLabel: underLabel,
			UnderRole:  under.Role,
		}
	}

	var exactMatch *candidate
	exactCount := 0
	for i := range scored {
		if scored[i].score == clickExactMatchScore {
			exactMatch = &scored[i]
			exactCount++
		}
	}
	if exactCount == 1 && exactMatch != nil {
		return ClickCheckResult{
			Outcome:    ClickCheckMoved,
			SnapX:      exactMatch.ctrl.X,
			SnapY:      exactMatch.ctrl.Y,
			SnapLabel:  exactMatch.ctrl.Label,
			SnapRole:   exactMatch.ctrl.Role,
			UnderLabel: underLabel,
			UnderRole:  under.Role,
		}
	}

	if under.Found && underLabel != "" && isActionableElementRole(under.Role) {
		return ClickCheckResult{
			Outcome:    ClickCheckWrong,
			UnderLabel: underLabel,
			UnderRole:  under.Role,
		}
	}

	return ClickCheckResult{Outcome: ClickCheckUnknown}
}

type deadClickTracker struct {
	hasLast bool
	lastX   int
	lastY   int
	strikes int
}

func (d *deadClickTracker) Reset() {
	d.hasLast = false
	d.strikes = 0
}

func (d *deadClickTracker) ShouldRefuse(x, y int) bool {
	if !d.hasLast || d.strikes < deadClickMaxStrikes {
		return false
	}
	return math.Hypot(float64(x-d.lastX), float64(y-d.lastY)) <= deadClickRadiusPx
}

func (d *deadClickTracker) RecordOutcome(x, y int, changed bool) {
	if changed {
		d.Reset()
		return
	}
	if d.hasLast && math.Hypot(float64(x-d.lastX), float64(y-d.lastY)) <= deadClickRadiusPx {
		d.strikes++
	} else {
		d.hasLast = true
		d.lastX = x
		d.lastY = y
		d.strikes = 1
	}
}

type wrongClickAllowance struct {
	active bool
	x      int
	y      int
}

func (w *wrongClickAllowance) Matches(x, y int) bool {
	if !w.active {
		return false
	}
	return math.Hypot(float64(x-w.x), float64(y-w.y)) <= wrongConfirmRadiusPx
}

func (w *wrongClickAllowance) Set(x, y int) {
	w.active = true
	w.x = x
	w.y = y
}

func (w *wrongClickAllowance) Clear() {
	w.active = false
}

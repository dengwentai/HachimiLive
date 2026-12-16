package core

import (
	"fmt"
	"strings"
)

const maxPixelCoord = 4096

type NormBox struct {
	X1 int `json:"x1"`
	Y1 int `json:"y1"`
	X2 int `json:"x2"`
	Y2 int `json:"y2"`
}

func (b NormBox) Valid() bool {
	return b.X1 >= 0 && b.Y1 >= 0 && b.X2 <= maxPixelCoord && b.Y2 <= maxPixelCoord && b.X1 < b.X2 && b.Y1 < b.Y2
}

type RiskLevel string

const (
	RiskLow  RiskLevel = "low"
	RiskHigh RiskLevel = "high"
)

type Action struct {
	A    string    `json:"a"`
	X    int       `json:"x"`
	Y    int       `json:"y"`
	X2   int       `json:"x2"`
	Y2   int       `json:"y2"`
	DY   int       `json:"dy"`
	DX   int       `json:"dx,omitempty"`
	MS   int       `json:"ms,omitempty"`
	T    string    `json:"t,omitempty"`
	K    string    `json:"k,omitempty"`
	Risk   RiskLevel `json:"risk,omitempty"`
	Box    *NormBox  `json:"box,omitempty"`
	Note   string    `json:"-"`
	Target string    `json:"-"`
}

func (a Action) IsHighRisk() bool {
	return a.Risk == RiskHigh
}

func (a Action) TargetPoint() (int, int, bool) {
	switch a.A {
	case "click", "dbl", "rclick", "hover", "drag", "scroll":
		return a.X, a.Y, true
	default:
		return 0, 0, false
	}
}

func (a Action) DSLLine() string {
	switch a.A {
	case "click":
		if a.IsHighRisk() {
			return fmt.Sprintf("click! %d %d", a.X, a.Y)
		}
		return fmt.Sprintf("click %d %d", a.X, a.Y)
	case "dbl":
		return fmt.Sprintf("dbl %d %d", a.X, a.Y)
	case "rclick":
		return fmt.Sprintf("rclick %d %d", a.X, a.Y)
	case "hover":
		return fmt.Sprintf("hover %d %d", a.X, a.Y)
	case "drag":
		return fmt.Sprintf("drag %d %d %d %d", a.X, a.Y, a.X2, a.Y2)
	case "scroll":
		if a.DY == 0 && a.DX != 0 {
			return fmt.Sprintf("hscroll %d %d %d", a.X, a.Y, a.DX)
		}
		if a.DX != 0 {
			return fmt.Sprintf("scroll %d %d %d %d", a.X, a.Y, a.DY, a.DX)
		}
		return fmt.Sprintf("scroll %d %d %d", a.X, a.Y, a.DY)
	case "type":
		return "type " + a.T
	case "key":
		return "key " + a.K
	case "open":
		return "open " + a.T
	case "wait":
		if a.MS <= 0 {
			return "wait"
		}
		return fmt.Sprintf("wait %d", a.MS)
	case "zoom":
		if a.Box != nil {
			return fmt.Sprintf("zoom %d %d %d %d", a.Box.X1, a.Box.Y1, a.Box.X2, a.Box.Y2)
		}
		return fmt.Sprintf("zoom %d %d %d %d", a.X, a.Y, a.X2, a.Y2)
	case "ask":
		if a.T == "" {
			return "ask"
		}
		return "ask " + a.T
	case "done":
		return "done"
	default:
		return a.A
	}
}

var modifierOrder = []string{"Cmd", "Ctrl", "Alt", "Shift"}

var modifierAliases = map[string]string{
	"cmd":     "Cmd",
	"command": "Cmd",
	"meta":    "Cmd",
	"super":   "Cmd",
	"ctrl":    "Ctrl",
	"control": "Ctrl",
	"alt":     "Alt",
	"option":  "Alt",
	"opt":     "Alt",
	"shift":   "Shift",
}

var namedKeys = map[string]string{
	"return":        "Return",
	"enter":         "Return",
	"escape":        "Escape",
	"esc":           "Escape",
	"tab":           "Tab",
	"backspace":     "Backspace",
	"bs":            "Backspace",
	"space":         "Space",
	"spacebar":      "Space",
	"up":            "Up",
	"arrowup":       "Up",
	"down":          "Down",
	"arrowdown":     "Down",
	"left":          "Left",
	"arrowleft":     "Left",
	"right":         "Right",
	"arrowright":    "Right",
	"delete":        "Delete",
	"del":           "Delete",
	"forwarddelete": "Delete",
	"home":          "Home",
	"end":           "End",
	"pageup":        "PageUp",
	"pgup":          "PageUp",
	"pagedown":      "PageDown",
	"pgdn":          "PageDown",
	"pgdown":        "PageDown",
	"f1":            "F1",
	"f2":            "F2",
	"f3":            "F3",
	"f4":            "F4",
	"f5":            "F5",
	"f6":            "F6",
	"f7":            "F7",
	"f8":            "F8",
	"f9":            "F9",
	"f10":           "F10",
	"f11":           "F11",
	"f12":           "F12",
}

func CanonicalizeKeyCombo(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}

	parts := strings.Split(trimmed, "+")
	seenMods := make(map[string]bool, len(parts))

	for i := 0; i < len(parts)-1; i++ {
		tok := strings.TrimSpace(parts[i])
		if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
			return "", false
		}
		mod, ok := modifierAliases[strings.ToLower(tok)]
		if !ok || seenMods[mod] {
			return "", false
		}
		seenMods[mod] = true
	}

	lastTok := strings.TrimSpace(parts[len(parts)-1])
	if lastTok == "" || strings.ContainsAny(lastTok, " \t\r\n") {
		return "", false
	}

	lowerLast := strings.ToLower(lastTok)
	if _, isMod := modifierAliases[lowerLast]; isMod {
		return "", false
	}

	var key string
	if canonical, ok := namedKeys[lowerLast]; ok {
		key = canonical
	} else if len(lowerLast) == 1 && isASCIIAlnum(lowerLast[0]) {
		key = lowerLast
	} else {
		return "", false
	}

	var out []string
	for _, mod := range modifierOrder {
		if seenMods[mod] {
			out = append(out, mod)
		}
	}
	out = append(out, key)
	return strings.Join(out, "+"), true
}

func isASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

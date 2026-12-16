package core

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	NormScale           = 1000
	DefaultScreenWidth  = 1280
	DefaultScreenHeight = 800
)

type NormCoord int

func ClampNorm(v int) NormCoord {
	if v < 0 {
		return 0
	}
	if v > NormScale {
		return NormScale
	}
	return NormCoord(v)
}

func NormToPixelX(nx NormCoord, screenW int) int {
	if screenW <= 0 {
		screenW = DefaultScreenWidth
	}
	c := int(ClampNorm(int(nx)))
	px := int(math.Round(float64(c) * float64(screenW) / float64(NormScale)))
	if px < 0 {
		return 0
	}
	if px > screenW {
		return screenW
	}
	return px
}

func NormToPixelY(ny NormCoord, screenH int) int {
	if screenH <= 0 {
		screenH = DefaultScreenHeight
	}
	c := int(ClampNorm(int(ny)))
	py := int(math.Round(float64(c) * float64(screenH) / float64(NormScale)))
	if py < 0 {
		return 0
	}
	if py > screenH {
		return screenH
	}
	return py
}

func PixelToNormX(px, screenW int) NormCoord {
	if screenW <= 0 {
		screenW = DefaultScreenWidth
	}
	n := int(math.Round(float64(px) * float64(NormScale) / float64(screenW)))
	return ClampNorm(n)
}

func PixelToNormY(py, screenH int) NormCoord {
	if screenH <= 0 {
		screenH = DefaultScreenHeight
	}
	n := int(math.Round(float64(py) * float64(NormScale) / float64(screenH)))
	return ClampNorm(n)
}

var trailingCoordRe = regexp.MustCompile(`\((\d+),(\d+)\)\s*$`)

func NormalizeAXLine(line string, screenW, screenH int) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return ""
	}
	loc := trailingCoordRe.FindStringSubmatchIndex(trimmed)
	if loc == nil {
		return trimmed
	}
	px, errX := strconv.Atoi(trimmed[loc[2]:loc[3]])
	py, errY := strconv.Atoi(trimmed[loc[4]:loc[5]])
	if errX != nil || errY != nil {
		return trimmed
	}
	nx := PixelToNormX(px, screenW)
	ny := PixelToNormY(py, screenH)
	return fmt.Sprintf("%s(%d,%d)", trimmed[:loc[0]], nx, ny)
}

func FormatNormalizedAXSnapshot(snap AXSnapshot, screenW, screenH int, maxItems int) string {
	if maxItems <= 0 {
		maxItems = 50
	}
	var b strings.Builder
	if len(snap.Items) == 0 && !snap.MoreBelow && !snap.MoreRight {
		return ""
	}
	b.WriteString("AX controls [0..1000 coords]")
	if snap.MoreBelow {
		b.WriteString(" more_below=true")
	}
	if snap.MoreRight {
		b.WriteString(" more_right=true")
	}
	b.WriteByte(':')
	limit := len(snap.Items)
	if limit > maxItems {
		limit = maxItems
	}
	for i := 0; i < limit; i++ {
		normLine := NormalizeAXLine(snap.Items[i].Line, screenW, screenH)
		if normLine == "" {
			continue
		}
		b.WriteByte('\n')
		b.WriteString(normLine)
	}
	return b.String()
}

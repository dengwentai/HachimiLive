package core

import "strings"

var highRiskEnglishKeywords = []string{
	"delete",
	"remove",
	"destroy",
	"erase",
	"send",
	"pay",
	"purchase",
	"transfer",
	"checkout",
	"confirm order",
	"drop",
	"reset",
}

var highRiskChineseKeywords = []string{
	"删除",
	"移除",
	"清空",
	"发送",
	"支付",
	"付款",
	"转账",
	"确认下单",
}

func IsHighRiskElement(title, description, role string) bool {
	combined := strings.TrimSpace(title + " " + description + " " + role)
	if combined == "" {
		return false
	}

	for _, kw := range highRiskChineseKeywords {
		if strings.Contains(combined, kw) {
			return true
		}
	}

	normalized := normalizeSpacesLower(combined)
	normalized = strings.ReplaceAll(normalized, "press tab then enter to remove suggestion", "")
	normalized = strings.ReplaceAll(normalized, "to remove suggestion", "")
	for _, kw := range highRiskEnglishKeywords {
		if containsWordBounded(normalized, kw) {
			return true
		}
	}
	return false
}

func normalizeSpacesLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		prevSpace = false
		b.WriteByte(c)
	}
	return b.String()
}

func containsWordBounded(text, kw string) bool {
	start := 0
	for {
		idx := strings.Index(text[start:], kw)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(kw)
		leftOK := pos == 0 || !isASCIILetter(text[pos-1])
		rightOK := end == len(text) || !isASCIILetter(text[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

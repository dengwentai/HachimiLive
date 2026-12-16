package core

import "testing"

func TestIsHighRiskElementIgnoresChromeRemoveSuggestionHint(t *testing.T) {
	if IsHighRiskElement(
		"lichess.org/training/daily search from history, press Tab then Enter to Remove Suggestion., 4 of 8",
		"",
		"ListItem",
	) {
		t.Fatal("expected Chrome omnibox Remove Suggestion hint to return false")
	}
	if !IsHighRiskElement("Remove item", "", "Button") {
		t.Fatal("expected Remove item Button to remain high-risk (true)")
	}
}

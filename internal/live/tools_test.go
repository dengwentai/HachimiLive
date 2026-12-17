package live

import (
	"runtime"
	"strings"
	"testing"
)

func TestOSShortcutExamplesAndToolDescriptions(t *testing.T) {
	if got := osShortcutExamples("darwin"); got != "Cmd+a, Cmd+c, Cmd+v, Cmd+Tab" {
		t.Fatalf("darwin shortcuts = %q", got)
	}
	for _, goos := range []string{"windows", "linux"} {
		if got := osShortcutExamples(goos); got != "Ctrl+a, Ctrl+c, Ctrl+v, Alt+Tab" {
			t.Fatalf("%s shortcuts = %q", goos, got)
		}
	}

	want := osShortcutExamples(runtime.GOOS)
	decls := CUAToolDeclarations(ToolBehaviorBlocking)
	var foundPressKey, foundBatchKey bool
	for _, d := range decls {
		if d.Name == "press_key" {
			foundPressKey = true
			if !strings.Contains(d.Description, want) {
				t.Fatalf("press_key description %q missing %q", d.Description, want)
			}
		}
		if d.Name == "batch" {
			keySchema := d.Parameters.Properties["steps"].Items.Properties["key"]
			foundBatchKey = true
			if !strings.Contains(keySchema.Description, want) {
				t.Fatalf("batch.steps.key description %q missing %q", keySchema.Description, want)
			}
		}
	}
	if !foundPressKey || !foundBatchKey {
		t.Fatalf("missing expected declarations: press_key=%v batch.steps.key=%v", foundPressKey, foundBatchKey)
	}
}

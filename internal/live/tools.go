package live

import (
	"fmt"
	"runtime"
)

const (
	ToolBehaviorBlocking    = "BLOCKING"
	ToolBehaviorNonBlocking = "NON_BLOCKING"
)

type Tool struct {
	FunctionDeclarations []FunctionDeclaration `json:"functionDeclarations"`
}

type FunctionDeclaration struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Behavior    string  `json:"behavior,omitempty"`
	Parameters  *Schema `json:"parameters,omitempty"`
}

type Schema struct {
	Type             string             `json:"type"`
	Description      string             `json:"description,omitempty"`
	Enum             []string           `json:"enum,omitempty"`
	Properties       map[string]*Schema `json:"properties,omitempty"`
	PropertyOrdering []string           `json:"propertyOrdering,omitempty"`
	Required         []string           `json:"required,omitempty"`
	Items            *Schema            `json:"items,omitempty"`
	Minimum          *float64           `json:"minimum,omitempty"`
	Maximum          *float64           `json:"maximum,omitempty"`
}

func numPtr(v float64) *float64 {
	return &v
}

func coordSchema(desc string) *Schema {
	return &Schema{
		Type:        "INTEGER",
		Description: desc,
		Minimum:     numPtr(0),
		Maximum:     numPtr(1000),
	}
}

func thinkSchema() *Schema {
	return &Schema{
		Type:        "STRING",
		Description: "Optional brief reasoning or state note.",
	}
}

func targetSchema() *Schema {
	return &Schema{
		Type:        "STRING",
		Description: "Optional short visible label of the UI control you intend to target (e.g. 'Send', 'Address and search bar', 'Reload'). Omit for unlabelled canvas or game areas.",
	}
}

func osShortcutExamples(goos string) string {
	if goos == "darwin" {
		return "Cmd+a, Cmd+c, Cmd+v, Cmd+Tab"
	}
	return "Ctrl+a, Ctrl+c, Ctrl+v, Alt+Tab"
}

func CUATools(behavior string) []Tool {
	return []Tool{
		{
			FunctionDeclarations: CUAToolDeclarations(behavior),
		},
	}
}

func CUAToolDeclarations(behavior string) []FunctionDeclaration {
	if behavior == "" {
		behavior = ToolBehaviorBlocking
	}
	shortcuts := osShortcutExamples(runtime.GOOS)
	return []FunctionDeclaration{
		{
			Name:        "batch",
			Description: "Execute a multi-step same-screen action chunk in one round-trip (e.g. filling multiple form inputs, select_all + typing + clicking submit, or toggling multiple visible controls). Aborts mid-batch automatically if unexpected screen layout change occurs.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think": thinkSchema(),
					"steps": {
						Type:        "ARRAY",
						Description: "Ordered atomic UI steps to execute sequentially on the current screen.",
						Items: &Schema{
							Type: "OBJECT",
							Properties: map[string]*Schema{
								"kind": {
									Type:        "STRING",
									Description: "Step action kind.",
									Enum:        []string{"click", "dbl", "rclick", "hover", "drag", "scroll", "type_text", "press_key"},
								},
								"x":                   coordSchema("Normalized X coordinate in [0, 1000]."),
								"y":                   coordSchema("Normalized Y coordinate in [0, 1000]."),
								"target":              targetSchema(),
								"x2":                  coordSchema("Normalized drag end X coordinate in [0, 1000]."),
								"y2":                  coordSchema("Normalized drag end Y coordinate in [0, 1000]."),
								"dy":                  {Type: "INTEGER", Description: "Vertical scroll delta (dy > 0 scrolls down, dy < 0 scrolls up)."},
								"dx":                  {Type: "INTEGER", Description: "Horizontal scroll delta (dx > 0 scrolls right, dx < 0 scrolls left)."},
								"text":                {Type: "STRING", Description: "Literal text to type for type_text."},
								"select_all":          {Type: "BOOLEAN", Description: "Clear/replace existing field text before typing."},
								"press_enter":         {Type: "BOOLEAN", Description: "Press Return after typing."},
								"key":                 {Type: "STRING", Description: fmt.Sprintf("Key or shortcut combo for press_key (Return, Escape, Tab, %s, Up, Down, Left, Right, etc.).", shortcuts)},
								"confirm_destructive": {Type: "BOOLEAN", Description: "Set true ONLY when user explicitly requested a destructive/irreversible action."},
							},
							PropertyOrdering: []string{"kind", "x", "y", "target", "x2", "y2", "dy", "dx", "text", "select_all", "press_enter", "key", "confirm_destructive"},
							Required:         []string{"kind"},
						},
					},
				},
				PropertyOrdering: []string{"think", "steps"},
				Required:         []string{"steps"},
			},
		},
		{
			Name:        "point_at",
			Description: "Highlight and annotate an on-screen target at [0, 1000] normalized coordinates without clicking it (for Voice Co-Pilot visual guidance).",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think": thinkSchema(),
					"x":     coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":     coordSchema("Normalized Y coordinate in [0, 1000]."),
					"label": {Type: "STRING", Description: "Short visual callout label shown next to the highlighted target."},
				},
				PropertyOrdering: []string{"think", "x", "y", "label"},
				Required:         []string{"x", "y", "label"},
			},
		},
		{
			Name:        "click",
			Description: "Left-click at normalized [0, 1000] screen coordinates. Include target with the visible label of a named button/link/input so accessibility can verify and snap to center.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":               thinkSchema(),
					"x":                   coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":                   coordSchema("Normalized Y coordinate in [0, 1000]."),
					"target":              targetSchema(),
					"confirm_destructive": {Type: "BOOLEAN", Description: "Set true ONLY when user explicitly requested a destructive/irreversible action."},
				},
				PropertyOrdering: []string{"think", "x", "y", "target", "confirm_destructive"},
				Required:         []string{"x", "y"},
			},
		},
		{
			Name:        "dbl",
			Description: "Double-click at normalized [0, 1000] screen coordinates.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":  thinkSchema(),
					"x":      coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":      coordSchema("Normalized Y coordinate in [0, 1000]."),
					"target": targetSchema(),
				},
				PropertyOrdering: []string{"think", "x", "y", "target"},
				Required:         []string{"x", "y"},
			},
		},
		{
			Name:        "rclick",
			Description: "Right-click at normalized [0, 1000] screen coordinates.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":  thinkSchema(),
					"x":      coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":      coordSchema("Normalized Y coordinate in [0, 1000]."),
					"target": targetSchema(),
				},
				PropertyOrdering: []string{"think", "x", "y", "target"},
				Required:         []string{"x", "y"},
			},
		},
		{
			Name:        "hover",
			Description: "Move cursor to normalized [0, 1000] screen coordinates without clicking.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":  thinkSchema(),
					"x":      coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":      coordSchema("Normalized Y coordinate in [0, 1000]."),
					"target": targetSchema(),
				},
				PropertyOrdering: []string{"think", "x", "y", "target"},
				Required:         []string{"x", "y"},
			},
		},
		{
			Name:        "drag",
			Description: "Press and drag from (x1, y1) to (x2, y2) in normalized [0, 1000] coordinates.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think": thinkSchema(),
					"x1":    coordSchema("Start X coordinate in [0, 1000]."),
					"y1":    coordSchema("Start Y coordinate in [0, 1000]."),
					"x2":    coordSchema("End X coordinate in [0, 1000]."),
					"y2":    coordSchema("End Y coordinate in [0, 1000]."),
				},
				PropertyOrdering: []string{"think", "x1", "y1", "x2", "y2"},
				Required:         []string{"x1", "y1", "x2", "y2"},
			},
		},
		{
			Name:        "scroll",
			Description: "Scroll at normalized [0, 1000] coordinates (dy > 0 scrolls down, dy < 0 scrolls up, dx > 0 scrolls right, dx < 0 scrolls left).",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think": thinkSchema(),
					"x":     coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":     coordSchema("Normalized Y coordinate in [0, 1000]."),
					"dy":    {Type: "INTEGER", Description: "Vertical scroll delta (dy > 0 down, dy < 0 up)."},
					"dx":    {Type: "INTEGER", Description: "Horizontal scroll delta (dx > 0 right, dx < 0 left)."},
				},
				PropertyOrdering: []string{"think", "x", "y", "dy", "dx"},
				Required:         []string{"x", "y"},
			},
		},
		{
			Name:        "type_text",
			Description: "Type literal text into an input field (optionally clicking (x, y) first and setting select_all=true to replace existing text cleanly).",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":       thinkSchema(),
					"x":           coordSchema("Optional normalized X coordinate in [0, 1000] to click/focus before typing."),
					"y":           coordSchema("Optional normalized Y coordinate in [0, 1000] to click/focus before typing."),
					"text":        {Type: "STRING", Description: "Literal text string to enter."},
					"select_all":  {Type: "BOOLEAN", Description: "Set true to clear/replace any existing field value before typing."},
					"press_enter": {Type: "BOOLEAN", Description: "Press Return after typing."},
				},
				PropertyOrdering: []string{"think", "x", "y", "text", "select_all", "press_enter"},
				Required:         []string{"text"},
			},
		},
		{
			Name:        "press_key",
			Description: fmt.Sprintf("Press a single key or modifier combo (Return, Escape, Tab, Backspace, Space, %s, Up, Down, Left, Right, etc.).", shortcuts),
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think": thinkSchema(),
					"key":   {Type: "STRING", Description: "Key name or modifier+key combo."},
				},
				PropertyOrdering: []string{"think", "key"},
				Required:         []string{"key"},
			},
		},
		{
			Name:        "open_app",
			Description: "Move an existing window into the virtual display or launch an application by name.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":  thinkSchema(),
					"target": {Type: "STRING", Description: "Application name or window title substring to focus/launch on the virtual display."},
				},
				PropertyOrdering: []string{"think", "target"},
				Required:         []string{"target"},
			},
		},
		{
			Name:        "zoom",
			Description: "Inspect a 2x high-resolution crop of a [0, 1000] bounding box stamped with full-screen [0, 1000] X/Y ruler ticks.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think": thinkSchema(),
					"x1":    coordSchema("Left X coordinate in [0, 1000]."),
					"y1":    coordSchema("Top Y coordinate in [0, 1000]."),
					"x2":    coordSchema("Right X coordinate in [0, 1000]."),
					"y2":    coordSchema("Bottom Y coordinate in [0, 1000]."),
				},
				PropertyOrdering: []string{"think", "x1", "y1", "x2", "y2"},
				Required:         []string{"x1", "y1", "x2", "y2"},
			},
		},
		{
			Name:        "wait_screen",
			Description: "During an active task only, wait 400..2500ms while dynamic UI transitions or loading states settle. Never call while idle waiting for a user instruction.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think": thinkSchema(),
					"ms": {
						Type:        "INTEGER",
						Description: "Duration to wait in milliseconds (400..2500).",
						Minimum:     numPtr(400),
						Maximum:     numPtr(2500),
					},
				},
				PropertyOrdering: []string{"think", "ms"},
			},
		},
		{
			Name:        "ask_user",
			Description: "Ask the user ONLY when genuinely blocked on missing credentials/OTP/2FA or unresolved high-stakes ambiguity.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":    thinkSchema(),
					"question": {Type: "STRING", Description: "Clear, concise question for the user."},
				},
				PropertyOrdering: []string{"think", "question"},
				Required:         []string{"question"},
			},
		},
		{
			Name:        "done",
			Description: "Complete the task ONLY when the target outcome is visibly verified on the latest screen frame with no error or mismatch banners.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":   thinkSchema(),
					"summary": {Type: "STRING", Description: "Concise summary of what was accomplished and verified."},
				},
				PropertyOrdering: []string{"think", "summary"},
				Required:         []string{"summary"},
			},
		},
	}
}

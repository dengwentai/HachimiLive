package live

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
		Description: "Concise 1-line reflex or 2-3 clause row/arithmetic audit emitted BEFORE coordinates.",
	}
}

func ledgerSchema() *Schema {
	return &Schema{
		Type:        "STRING",
		Description: "Compact persistent working-memory state summary (completed subgoals, values read, remaining targets) that survives sliding-window context compression.",
	}
}

func noteSchema() *Schema {
	return &Schema{
		Type:        "STRING",
		Description: "Optional brief action note for operator telemetry.",
	}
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
	return []FunctionDeclaration{
		{
			Name:        "batch",
			Description: "Execute a multi-step same-screen action chunk in one round-trip (e.g. click field + type_text + press_key Return, or toggling multiple visible controls). Aborts mid-batch automatically if unexpected screen layout change occurs.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":  thinkSchema(),
					"ledger": ledgerSchema(),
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
								"x2":                  coordSchema("Normalized drag end X coordinate in [0, 1000]."),
								"y2":                  coordSchema("Normalized drag end Y coordinate in [0, 1000]."),
								"dy":                  {Type: "INTEGER", Description: "Vertical scroll delta (dy > 0 scrolls down, dy < 0 scrolls up)."},
								"dx":                  {Type: "INTEGER", Description: "Horizontal scroll delta (dx > 0 scrolls right, dx < 0 scrolls left)."},
								"text":                {Type: "STRING", Description: "Literal text to type for type_text."},
								"select_all":          {Type: "BOOLEAN", Description: "Select all existing field text before typing."},
								"press_enter":         {Type: "BOOLEAN", Description: "Press Return after typing."},
								"key":                 {Type: "STRING", Description: "Key or shortcut combo for press_key (Return, Escape, Tab, Ctrl+a, Up, Down, Left, Right, etc.)."},
								"confirm_destructive": {Type: "BOOLEAN", Description: "Set true ONLY when user explicitly requested a destructive/irreversible action."},
							},
							PropertyOrdering: []string{"kind", "x", "y", "x2", "y2", "dy", "dx", "text", "select_all", "press_enter", "key", "confirm_destructive"},
							Required:         []string{"kind"},
						},
					},
				},
				PropertyOrdering: []string{"think", "ledger", "steps"},
				Required:         []string{"think", "steps"},
			},
		},
		{
			Name:        "point_at",
			Description: "Highlight and annotate an on-screen target at [0, 1000] normalized coordinates without clicking it (for Voice Co-Pilot visual guidance).",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":  thinkSchema(),
					"ledger": ledgerSchema(),
					"x":      coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":      coordSchema("Normalized Y coordinate in [0, 1000]."),
					"label":  {Type: "STRING", Description: "Short visual callout label shown next to the highlighted target."},
				},
				PropertyOrdering: []string{"think", "ledger", "x", "y", "label"},
				Required:         []string{"x", "y", "label"},
			},
		},
		{
			Name:        "click",
			Description: "Left-click at normalized [0, 1000] screen coordinates.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":               thinkSchema(),
					"ledger":              ledgerSchema(),
					"x":                   coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":                   coordSchema("Normalized Y coordinate in [0, 1000]."),
					"confirm_destructive": {Type: "BOOLEAN", Description: "Set true ONLY when user explicitly requested a destructive/irreversible action."},
					"note":                noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "x", "y", "confirm_destructive", "note"},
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
					"ledger": ledgerSchema(),
					"x":      coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":      coordSchema("Normalized Y coordinate in [0, 1000]."),
					"note":   noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "x", "y", "note"},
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
					"ledger": ledgerSchema(),
					"x":      coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":      coordSchema("Normalized Y coordinate in [0, 1000]."),
					"note":   noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "x", "y", "note"},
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
					"ledger": ledgerSchema(),
					"x":      coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":      coordSchema("Normalized Y coordinate in [0, 1000]."),
					"note":   noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "x", "y", "note"},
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
					"think":  thinkSchema(),
					"ledger": ledgerSchema(),
					"x1":     coordSchema("Start X coordinate in [0, 1000]."),
					"y1":     coordSchema("Start Y coordinate in [0, 1000]."),
					"x2":     coordSchema("End X coordinate in [0, 1000]."),
					"y2":     coordSchema("End Y coordinate in [0, 1000]."),
					"note":   noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "x1", "y1", "x2", "y2", "note"},
				Required:         []string{"x1", "y1", "x2", "y2"},
			},
		},
		{
			Name:        "scroll",
			Description: "Scroll at normalized [0, 1000] coordinates (dy > 0 scrolls down, dx > 0 scrolls right).",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":  thinkSchema(),
					"ledger": ledgerSchema(),
					"x":      coordSchema("Normalized X coordinate in [0, 1000]."),
					"y":      coordSchema("Normalized Y coordinate in [0, 1000]."),
					"dy":     {Type: "INTEGER", Description: "Vertical scroll delta (dy > 0 down, dy < 0 up)."},
					"dx":     {Type: "INTEGER", Description: "Horizontal scroll delta (dx > 0 right, dx < 0 left)."},
					"note":   noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "x", "y", "dy", "dx", "note"},
				Required:         []string{"x", "y"},
			},
		},
		{
			Name:        "type_text",
			Description: "Type literal text into the currently focused element.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":       thinkSchema(),
					"ledger":      ledgerSchema(),
					"text":        {Type: "STRING", Description: "Literal text string to enter."},
					"select_all":  {Type: "BOOLEAN", Description: "Select all existing field content before typing."},
					"press_enter": {Type: "BOOLEAN", Description: "Press Return after typing."},
					"note":        noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "text", "select_all", "press_enter", "note"},
				Required:         []string{"text"},
			},
		},
		{
			Name:        "press_key",
			Description: "Press a single key or modifier combo (Return, Escape, Tab, Backspace, Space, Ctrl+a, Ctrl+c, Ctrl+v, Alt+Tab, Up, Down, Left, Right, etc.).",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":  thinkSchema(),
					"ledger": ledgerSchema(),
					"key":    {Type: "STRING", Description: "Key name or modifier+key combo."},
					"note":   noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "key", "note"},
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
					"ledger": ledgerSchema(),
					"target": {Type: "STRING", Description: "Application name or window title substring to focus/launch on the virtual display."},
					"note":   noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "target", "note"},
				Required:         []string{"target"},
			},
		},
		{
			Name:        "zoom",
			Description: "Inspect a 2x high-resolution crop of a [0, 1000] bounding box before fine-grained precision clicks or reading tiny text.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":  thinkSchema(),
					"ledger": ledgerSchema(),
					"x1":     coordSchema("Left X coordinate in [0, 1000]."),
					"y1":     coordSchema("Top Y coordinate in [0, 1000]."),
					"x2":     coordSchema("Right X coordinate in [0, 1000]."),
					"y2":     coordSchema("Bottom Y coordinate in [0, 1000]."),
					"note":   noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "x1", "y1", "x2", "y2", "note"},
				Required:         []string{"x1", "y1", "x2", "y2"},
			},
		},
		{
			Name:        "wait_screen",
			Description: "Wait 400..2500ms while watching dynamic screen transitions or loading states settle.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":  thinkSchema(),
					"ledger": ledgerSchema(),
					"ms": {
						Type:        "INTEGER",
						Description: "Duration to wait in milliseconds (400..2500).",
						Minimum:     numPtr(400),
						Maximum:     numPtr(2500),
					},
					"note": noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "ms", "note"},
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
					"ledger":   ledgerSchema(),
					"question": {Type: "STRING", Description: "Clear, concise question for the user."},
					"note":     noteSchema(),
				},
				PropertyOrdering: []string{"think", "ledger", "question", "note"},
				Required:         []string{"question"},
			},
		},
		{
			Name:        "done",
			Description: "Complete the task ONLY when the target outcome is visibly verified on the latest screen frame.",
			Behavior:    behavior,
			Parameters: &Schema{
				Type: "OBJECT",
				Properties: map[string]*Schema{
					"think":   thinkSchema(),
					"ledger":  ledgerSchema(),
					"summary": {Type: "STRING", Description: "Concise summary of what was accomplished and verified."},
				},
				PropertyOrdering: []string{"think", "ledger", "summary"},
				Required:         []string{"summary"},
			},
		},
	}
}

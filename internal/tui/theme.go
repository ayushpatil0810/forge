package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/ayushpatil0810/forge/themes"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

type Theme struct {
	Name          string         `json:"name"`
	IsDark        bool           `json:"is_dark"`
	Background    lipgloss.Color `json:"background"`
	Surface       lipgloss.Color `json:"surface"`
	Raised        lipgloss.Color `json:"raised"`
	Foreground    lipgloss.Color `json:"foreground"`
	Primary       lipgloss.Color `json:"primary"`
	Secondary     lipgloss.Color `json:"secondary"`
	Accent        lipgloss.Color `json:"accent"`
	Muted         lipgloss.Color `json:"muted"`
	Error         lipgloss.Color `json:"error"`
	Success       lipgloss.Color `json:"success"`
	Warning       lipgloss.Color `json:"warning"`
	Border        lipgloss.Color `json:"border"`
	Checkpoint    lipgloss.Color `json:"checkpoint"`
	DiffAddedBG   lipgloss.Color `json:"diff_added_bg"`
	DiffRemovedBG lipgloss.Color `json:"diff_removed_bg"`
	GlamourStyle  string         `json:"glamour_style"`
}

func loadFromFS(filename string) (Theme, error) {
	data, err := themes.FS.ReadFile(filename)
	if err != nil {
		return Theme{}, err
	}
	var theme Theme
	if err := json.Unmarshal(data, &theme); err != nil {
		return Theme{}, fmt.Errorf("parsing theme %q: %w", filename, err)
	}
	return theme, nil
}

// LoadTheme loads a theme by name with automatic environment and fallback handling.
func LoadTheme(name string) (Theme, error) {
	// Respect NO_COLOR standard (https://no-color.org/) and TERM=dumb
	if isDumbTerminal() {
		return MonochromeTheme(), nil
	}

	norm := strings.ToLower(strings.TrimSpace(name))
	switch norm {
	case "", "auto":
		return AdaptiveTheme(), nil
	case "monochrome":
		return MonochromeTheme(), nil
	case "dark":
		return DarkTheme(), nil
	case "light":
		return LightTheme(), nil
	case "catppuccin-mocha", "mocha":
		return loadFromFS("catppuccin-mocha.json")
	case "tokyo-night", "tokyonight":
		return loadFromFS("tokyo-night.json")
	default:
		t, err := loadFromFS(norm + ".json")
		if err == nil {
			return t, nil
		}
		return forgeTheme(true), fmt.Errorf("unknown theme %q (available: forge-dark, forge-light, dark, light, catppuccin-mocha, tokyo-night, auto, monochrome)", name)
	}
}

func DarkTheme() Theme {
	t, err := loadFromFS("dark.json")
	if err == nil {
		return t
	}
	return Theme{
		Name:         "dark",
		IsDark:       true,
		Background:   lipgloss.Color("#1e1e2e"),
		Foreground:   lipgloss.Color("#cdd6f4"),
		Primary:      lipgloss.Color("#89b4fa"),
		Secondary:    lipgloss.Color("#cba6f7"),
		Accent:       lipgloss.Color("#f5c2e7"),
		Muted:        lipgloss.Color("#a6adc8"),
		Error:        lipgloss.Color("#f38ba8"),
		Success:      lipgloss.Color("#a6e3a1"),
		Warning:      lipgloss.Color("#f9e2af"),
		Border:       lipgloss.Color("#45475a"),
		GlamourStyle: "dark",
	}
}

func LightTheme() Theme {
	t, err := loadFromFS("light.json")
	if err == nil {
		return t
	}
	return Theme{
		Name:         "light",
		IsDark:       false,
		Background:   lipgloss.Color("#ffffff"),
		Foreground:   lipgloss.Color("#1a1a2e"),
		Primary:      lipgloss.Color("#0052cc"),
		Secondary:    lipgloss.Color("#5e35b1"),
		Accent:       lipgloss.Color("#d81b60"),
		Muted:        lipgloss.Color("#495057"),
		Error:        lipgloss.Color("#c92a2a"),
		Success:      lipgloss.Color("#247434"),
		Warning:      lipgloss.Color("#b03800"),
		Border:       lipgloss.Color("#ced4da"),
		GlamourStyle: "light",
	}
}

func MonochromeTheme() Theme {
	return Theme{
		Name:         "monochrome",
		IsDark:       true,
		Background:   lipgloss.Color(""),
		Foreground:   lipgloss.Color(""),
		Primary:      lipgloss.Color(""),
		Secondary:    lipgloss.Color(""),
		Accent:       lipgloss.Color(""),
		Muted:        lipgloss.Color(""),
		Error:        lipgloss.Color(""),
		Success:      lipgloss.Color(""),
		Warning:      lipgloss.Color(""),
		Border:       lipgloss.Color(""),
		GlamourStyle: "ascii",
	}
}

func AdaptiveTheme() Theme {
	return forgeTheme(termenv.HasDarkBackground())
}

func forgeTheme(dark bool) Theme {
	if dark {
		if t, err := loadFromFS("forge-dark.json"); err == nil {
			return t
		}
		return DarkTheme()
	}
	if t, err := loadFromFS("forge-light.json"); err == nil {
		return t
	}
	return LightTheme()
}

type Styles struct {
	UserPrompt      lipgloss.Style
	AssistantText   lipgloss.Style
	SystemInfo      lipgloss.Style
	ErrorText       lipgloss.Style
	StatusBar       lipgloss.Style
	HelpText        lipgloss.Style
	BorderBox       lipgloss.Style
	ActivityLabel   lipgloss.Style
	ToolCardSuccess lipgloss.Style
	ToolCardError   lipgloss.Style
	ToolCardRunning lipgloss.Style
	ToolCardOutput  lipgloss.Style
	Selected        lipgloss.Style
	Warning         lipgloss.Style
	Checkpoint      lipgloss.Style
	DiffAdded       lipgloss.Style
	DiffRemoved     lipgloss.Style
	PermissionBox   lipgloss.Style
}

func NewStyles(t Theme) Styles {
	base := lipgloss.NewStyle()
	profile := lipgloss.ColorProfile()
	if t.Name == "monochrome" || isDumbTerminal() {
		renderer := lipgloss.NewRenderer(os.Stdout)
		renderer.SetColorProfile(termenv.Ascii)
		base = renderer.NewStyle()
		profile = termenv.Ascii
	}
	if t.Surface != "" && profile <= termenv.ANSI256 {
		base = base.Foreground(t.Foreground).Background(t.Background)
	}
	s := Styles{
		UserPrompt: base.
			Bold(true).
			Foreground(t.Primary),
		AssistantText: base.
			Foreground(t.Foreground),
		SystemInfo: base.
			Italic(true).
			Foreground(t.Muted),
		ErrorText: base.
			Bold(true).
			Foreground(t.Error),
		StatusBar: base.
			Foreground(t.Muted),
		HelpText: base.
			Foreground(t.Muted),
		BorderBox: base.
			Border(lipgloss.RoundedBorder()).
			BorderForeground(t.Border),
		ActivityLabel: base.
			Bold(true).
			Foreground(t.Secondary),
		ToolCardSuccess: base.
			Bold(true).
			Foreground(t.Success),
		ToolCardError: base.
			Bold(true).
			Foreground(t.Error),
		ToolCardRunning: base.
			Bold(true).
			Foreground(t.Accent),
		ToolCardOutput: base.
			Foreground(t.Muted),
		Warning: base.Bold(true).Foreground(t.Warning),
	}
	s.Selected = s.UserPrompt
	s.Checkpoint = s.ActivityLabel
	s.DiffAdded, s.DiffRemoved = s.ToolCardSuccess, s.ToolCardError
	s.PermissionBox = s.BorderBox
	if t.Surface != "" {
		s.PermissionBox = s.BorderBox.BorderForeground(t.Warning)
		s.Checkpoint = s.Checkpoint.Foreground(t.Checkpoint)
		s.ToolCardOutput = s.AssistantText
		if profile <= termenv.ANSI256 {
			s.BorderBox = s.BorderBox.BorderBackground(t.Background)
			s.PermissionBox = s.PermissionBox.BorderBackground(t.Background)
			s.Selected = s.Selected.Background(t.Raised)
			s.DiffAdded = s.DiffAdded.Background(t.DiffAddedBG)
			s.DiffRemoved = s.DiffRemoved.Background(t.DiffRemovedBG)
			s.ToolCardOutput = s.ToolCardOutput.Background(t.Surface)
		}
	}
	return s
}

func fitPanel(style lipgloss.Style, width int) lipgloss.Style {
	if width < 12 {
		style = style.UnsetBorderStyle().UnsetPadding()
	}
	return style.Width(max(1, width-style.GetHorizontalBorderSize())).MaxWidth(width)
}

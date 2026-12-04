package tui

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	chromaStyles "github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// MarkdownRenderer wraps glamour with width awareness and unclosed code fence recovery.
type MarkdownRenderer struct {
	style string
	width int
	theme Theme
}

func newThemedMarkdownRenderer(theme Theme) *MarkdownRenderer {
	return &MarkdownRenderer{style: theme.GlamourStyle, width: 80, theme: theme}
}

func NewMarkdownRenderer(style string, width int) *MarkdownRenderer {
	if width <= 0 {
		width = 80
	}
	return &MarkdownRenderer{
		style: style,
		width: width,
	}
}

func (m *MarkdownRenderer) SetWidth(w int) {
	if w > 0 {
		m.width = w
	}
}

// Render renders markdown text to terminal escape sequences.
// Incomplete code fences are temporarily closed so partial blocks render properly.
func (m *MarkdownRenderer) Render(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}

	raw = agentText(raw)
	sanitized := closeIncompleteFences(raw)
	profile, style := lipgloss.ColorProfile(), m.style
	if isDumbTerminal() || m.theme.Name == "monochrome" || profile == termenv.Ascii {
		profile, style = termenv.Ascii, "ascii"
	}
	opts := []glamour.TermRendererOption{
		glamour.WithStandardStyle(style), glamour.WithWordWrap(m.width), glamour.WithColorProfile(profile),
	}
	if m.theme.Surface != "" && profile != termenv.Ascii {
		opts = append(opts, glamour.WithStyles(forgeMarkdownStyle(m.theme, profile)))
	} else if profile == termenv.ANSI {
		// Glamour v0.8 renders Chroma fences in 256 colors regardless of profile.
		cfg := styles.DarkStyleConfig
		if style == "light" {
			cfg = styles.LightStyleConfig
		}
		cfg.CodeBlock.Chroma, cfg.CodeBlock.Theme = nil, ""
		opts = append(opts, glamour.WithStyles(cfg))
	}
	r, err := glamour.NewTermRenderer(opts...)
	if err != nil {
		return raw, err
	}

	out, err := r.Render(sanitized)
	if err != nil {
		return raw, err
	}
	if profile == termenv.Ascii {
		out = StripANSI(out)
	}
	return strings.TrimSpace(out), nil
}

func forgeMarkdownStyle(theme Theme, profile termenv.Profile) ansi.StyleConfig {
	cfg := styles.ASCIIStyleConfig
	fg, bg, surface := string(theme.Foreground), string(theme.Background), string(theme.Surface)
	focus, info := string(theme.Primary), string(theme.Secondary)
	cfg.Document.Color = &fg
	cfg.Heading.Color = &focus
	cfg.Link.Color = &info
	cfg.LinkText.Color = &info
	cfg.Code.Color = &fg
	if profile <= termenv.ANSI256 {
		cfg.Document.BackgroundColor = &bg
		cfg.Code.BackgroundColor = &surface
		cfg.CodeBlock.BackgroundColor = &surface
		cfg.CodeBlock.Theme = theme.Name
	}
	return cfg
}

func init() {
	// Separate Chroma names avoid Glamour reusing the first loaded palette for both themes.
	for _, dark := range []bool{true, false} {
		t := forgeTheme(dark)
		if t.Surface == "" {
			continue
		}
		chromaStyles.Register(chroma.MustNewStyle(t.Name, chroma.StyleEntries{
			chroma.Background:    "bg:" + string(t.Surface),
			chroma.Text:          string(t.Foreground),
			chroma.Error:         string(t.Error),
			chroma.Comment:       string(t.Muted),
			chroma.Keyword:       string(t.Checkpoint),
			chroma.NameFunction:  string(t.Secondary),
			chroma.LiteralString: string(t.Success),
			chroma.LiteralNumber: string(t.Accent),
		}))
	}
}

func closeIncompleteFences(md string) string {
	count := 0
	lines := strings.Split(md, "\n")
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "```") {
			count++
		}
	}
	if count%2 != 0 {
		return md + "\n```"
	}
	return md
}

package tui

import (
	"strings"

	"github.com/ayushpatil0810/forge/internal/agent"
)

// These are the approved terminal wordmark exports from the Forge brand kit.
const fullBanner = `      \  |  /
       \ | /
        \|/
  __________________
  \                /    Forge
   \_____  >  ____/
         )   (
        /     \
       /_______\`
const compactBanner = `    \ | /
  _________
  \__ > __/   Forge
     ) (
    /___\`

func renderWelcomeBanner(width, height int, version, provider, model, mode, branch string, styles Styles) string {
	if width < len("Forge") {
		return ""
	}
	columns, rows := width, height
	box := styles.BorderBox.Padding(0, 1)
	framed := width >= 40 && height >= 8
	if framed {
		columns -= box.GetHorizontalFrameSize()
		rows -= box.GetVerticalFrameSize()
	}

	logo := "Forge"
	switch {
	case columns >= 30 && rows >= 12:
		logo = fullBanner
	case columns >= 19 && rows >= 6:
		logo = compactBanner
	}
	lines := strings.Split(logo, "\n")
	for i, line := range lines {
		mark, word, found := strings.Cut(line, "Forge")
		lines[i] = styles.UserPrompt.Render(mark)
		if found {
			lines[i] += styles.AssistantText.Bold(true).Render("Forge" + word)
		}
	}
	if version != "" && columns >= 40 {
		lines = append(lines, styles.SystemInfo.Render("v"+truncateVisual(version, columns-1)))
	}
	if columns >= 27 {
		if provider == "" {
			provider = "Not selected"
		}
		if model == "" {
			model = "Not selected"
		}
		lines = append(lines, "",
			styles.AssistantText.Render(truncateVisual("Provider: "+agent.RedactSecrets(provider), columns)),
			styles.AssistantText.Render(truncateVisual("Model:    "+agent.RedactSecrets(model), columns)),
			styles.AssistantText.Render(truncateVisual("Mode:     "+mode, columns)),
		)
		if width >= 70 && branch != "" {
			lines = append(lines, styles.AssistantText.Render(truncateVisual("Branch:   git:"+branch, columns)))
		}
	} else if columns >= 19 {
		lines = append(lines, styles.HelpText.Render(truncateVisual("Mode: "+mode, columns)))
	}
	body := strings.Join(lines, "\n")
	if framed {
		return box.Width(width - box.GetHorizontalBorderSize()).Render(body)
	}
	return body
}

package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

const fullBanner = `                   -==-
           =-      -=-
           ==      =-      -===
            .-     -      ==
                                           ==========.
                                           ===-......
   -==================================     ===.        .=======   ===-==. -========.  -======
    .=============.  ===============-      ========== -===   ===. ===-   ===-   ===. ===   .==-
       =============   .===========.       ===.       ===.   -==- ===    ===    ===..==========
          .-==========.  -===..            ===.       -===. -===  ===    -===--====. ===.  -==-
               =====   -====               ===.         -=====.   ===      -=== ===.   =====-
              .===- .========-                                           .===. -===
            -===================                                           .-===-
           -=====================`

const compactBanner = `   -==================================
    .=============.  ===============-
       =============   .===========.     Forge
               =====   -====
           -=====================`

func renderWelcomeBanner(width, height int, version, workspace string, setupRequired bool, styles Styles) string {
	if width < len("Forge") {
		return ""
	}
	columns, rows := width, height

	logo := "Forge"
	switch {
	case columns >= lipgloss.Width(fullBanner) && rows >= lipgloss.Height(fullBanner)+2:
		logo = fullBanner
	case columns >= lipgloss.Width(compactBanner) && rows >= lipgloss.Height(compactBanner)+2:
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
	if workspace != "" && columns >= 19 {
		lines = append(lines, styles.SystemInfo.Render(truncateVisual(agentText(workspace), columns)))
	}
	if rows > len(lines)+2 {
		hint := "Describe a task, or press Ctrl+K to explore commands."
		if setupRequired {
			hint = "Open /settings to connect a provider and choose a model."
		}
		lines = append(lines, "", styles.HelpText.Render(truncateVisual(hint, columns)))
	}
	return strings.Join(lines, "\n")
}

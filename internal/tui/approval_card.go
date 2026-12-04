package tui

import (
	"fmt"
	"strings"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// RenderApprovalCard renders an interactive approval prompt card for human review.
func RenderApprovalCard(app *agent.ApprovalRequestedPayload, mode string, showDiff bool, width int, styles Styles) string {
	if app == nil {
		return ""
	}

	box := fitPanel(styles.PermissionBox.Padding(0, 1), max(1, width))
	contentWidth := max(1, width-box.GetHorizontalFrameSize())

	var sb strings.Builder
	sb.WriteString(styles.Warning.Render("[!] Approval Required") + "\n")
	if app.ID != "" {
		fmt.Fprintf(&sb, "Request: %s\n", agentText(app.ID))
	}
	if app.IsDangerous {
		sb.WriteString(styles.Warning.Render("Dangerous command") + "\n")
	}
	if app.IsProtected {
		sb.WriteString(styles.Warning.Render("Protected path") + "\n")
	}
	if app.Path != "" {
		fmt.Fprintf(&sb, "Path: %s\n", agentText(app.Path))
	}

	if app.Command != "" {
		fmt.Fprintf(&sb, "%s: %s\n", styles.AssistantText.Bold(true).Render(agentText(app.Tool)), styles.ToolCardOutput.Render("$ "+agentText(app.Command)))
		if app.Cwd != "" {
			fmt.Fprintf(&sb, "  %s %s\n", styles.SystemInfo.Render("cwd:"), agentText(app.Cwd))
		}
		if app.TimeoutSeconds > 0 {
			fmt.Fprintf(&sb, "  %s %ds\n", styles.SystemInfo.Render("timeout:"), app.TimeoutSeconds)
		}
		if app.Description != "" {
			fmt.Fprintf(&sb, "  %s %s\n", styles.SystemInfo.Render("purpose:"), agentText(app.Description))
		}
	} else {
		toolInfo := fmt.Sprintf("%s: %s", styles.AssistantText.Bold(true).Render(agentText(app.Tool)), agentText(app.Description))
		sb.WriteString(toolInfo)
		sb.WriteString("\n")
	}

	if app.Diff != "" {
		if showDiff {
			sb.WriteString("\n")
			diffBox := renderColorizedDiff(agentText(app.Diff), contentWidth, styles)
			sb.WriteString(diffBox)
			sb.WriteString("\n")
		} else {
			sb.WriteString(styles.SystemInfo.Render("\n  [Diff available; press 'e' to preview]\n"))
		}
	}

	var actionItems []string
	actionItems = append(actionItems, styles.ToolCardSuccess.Bold(true).Render("[y] Allow once"))
	if !app.IsDangerous && !app.IsProtected {
		actionItems = append(actionItems, styles.ToolCardSuccess.Render("[a] Session allow"))
		actionItems = append(actionItems, styles.ToolCardSuccess.Render("[A] Always allow"))
	}
	actionItems = append(actionItems, styles.ToolCardError.Bold(true).Render("[n] Reject"))
	actionItems = append(actionItems, styles.ToolCardError.Render("[f] Feedback"))
	actionItems = append(actionItems, styles.SystemInfo.Render("[Esc] Cancel"))
	if app.Diff != "" {
		actionItems = append(actionItems, styles.SystemInfo.Render("[e] Diff"))
	}
	if mode != "" {
		actionItems = append(actionItems, styles.StatusBar.Render(fmt.Sprintf("Mode: %s", mode)))
	}

	sb.WriteByte('\n')
	lineWidth := 0
	for _, action := range actionItems {
		width := lipgloss.Width(action)
		if lineWidth > 0 {
			if lineWidth+2+width > contentWidth {
				sb.WriteByte('\n')
				lineWidth = 0
			} else {
				sb.WriteString("  ")
				lineWidth += 2
			}
		}
		sb.WriteString(action)
		lineWidth += width
	}

	return box.Render(sb.String())
}

// RenderAlwaysAllowPreviewCard renders the preview card for saving a rule to user policy.
func RenderAlwaysAllowPreviewCard(rule string, width int, styles Styles) string {
	var sb strings.Builder
	sb.WriteString(styles.ToolCardSuccess.Bold(true).Render("[A] Save Rule to User Policy?\n\n"))
	fmt.Fprintf(&sb, "Rule to persist: %s\n\n", styles.AssistantText.Bold(true).Render(agentText(rule)))
	sb.WriteString(styles.SystemInfo.Render("This rule will be saved to your user policy (~/.forge/policy.json)\nand will automatically allow matching actions in future sessions.\n\n"))
	sb.WriteString(styles.ToolCardSuccess.Bold(true).Render("[y] Confirm and Save") + "  " + styles.ToolCardError.Render("[n/Esc] Cancel"))

	boxStyle := fitPanel(styles.PermissionBox.Padding(0, 1), width)
	return boxStyle.Render(sb.String())
}

// RenderFeedbackCard renders the prompt card for entering rejection feedback.
func RenderFeedbackCard(currentText string, width int, styles Styles) string {
	var sb strings.Builder
	sb.WriteString(styles.ToolCardError.Bold(true).Render("[f] Deny With Feedback\n\n"))
	sb.WriteString("Feedback to send to model (max 500 chars):\n")
	fmt.Fprintf(&sb, "> %s\n\n", agentText(currentText))
	sb.WriteString(styles.ToolCardSuccess.Bold(true).Render("[Enter] Submit Denial") + "  " + styles.ToolCardError.Render("[Esc] Cancel"))

	boxStyle := fitPanel(styles.PermissionBox.Padding(0, 1), width)
	return boxStyle.Render(sb.String())
}

func renderColorizedDiff(diffText string, maxWidth int, styles Styles) string {
	lines := strings.Split(diffText, "\n")
	var b strings.Builder

	addStyle := styles.DiffAdded
	delStyle := styles.DiffRemoved
	hunkStyle := styles.UserPrompt
	dimStyle := styles.SystemInfo

	// shortcut: preview shows the first 25 diff lines, add a paged viewer when larger diffs need review.
	for _, line := range lines[:min(25, len(lines))] {
		line = ansi.Hardwrap(line, maxWidth, true)

		if strings.HasPrefix(line, "+") {
			b.WriteString(addStyle.Render(line))
		} else if strings.HasPrefix(line, "-") {
			b.WriteString(delStyle.Render(line))
		} else if strings.HasPrefix(line, "@@") {
			b.WriteString(hunkStyle.Render(line))
		} else {
			b.WriteString(dimStyle.Render(line))
		}
		b.WriteString("\n")
	}

	if len(lines) > 25 {
		b.WriteString(dimStyle.Render(fmt.Sprintf("... [%d more diff lines]", len(lines)-25)))
	}

	return strings.TrimRight(b.String(), "\n")
}

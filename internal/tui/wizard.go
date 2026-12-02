package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/credentials"
	tea "github.com/charmbracelet/bubbletea"
)

type wizardStep int

const (
	wizardStepProvider wizardStep = 1
	wizardStepKey      wizardStep = 2
	wizardStepModel    wizardStep = 3
	wizardStepDone     wizardStep = 4
)

type WizardState struct {
	Step               wizardStep
	ProviderIndex      int
	Providers          []string
	KeyInput           string
	ModelInput         string
	ContextWindowInput string
	PriceInInput       string
	PriceOutInput      string
	BaseURLInput       string
	ActiveField        int
	StatusMsg          string
	settings           bool
	initialProvider    string
	initialEndpoint    string
	removeKey          bool
}

func NewWizardState() *WizardState {
	w := &WizardState{
		Step:          wizardStepProvider,
		ProviderIndex: 0,
		Providers:     []string{"anthropic", "openai", "gemini", "ollama", "lmstudio"},
	}
	return w
}

func (w *WizardState) CurrentProvider() string {
	if w.ProviderIndex >= 0 && w.ProviderIndex < len(w.Providers) {
		return w.Providers[w.ProviderIndex]
	}
	return ""
}

func (w *WizardState) ProviderDisplayName(p string) string {
	switch p {
	case "anthropic":
		return "Anthropic"
	case "openai":
		return "OpenAI"
	case "gemini":
		return "Google Gemini"
	case "ollama":
		return "Ollama (local server on 127.0.0.1:11434)"
	case "lmstudio":
		return "LM Studio (local server on 127.0.0.1:1234)"
	default:
		return p
	}
}

func (w *WizardState) ProviderKeyConsole(p string) string {
	switch p {
	case "anthropic":
		return "https://console.anthropic.com/settings/keys"
	case "openai":
		return "https://platform.openai.com/api-keys"
	case "gemini":
		return "https://aistudio.google.com/app/apikey"
	default:
		return ""
	}
}

func (w *WizardState) Update(msg tea.Msg) (bool, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return false, nil
	}

	if keyMsg.String() == "esc" {
		// User aborted wizard
		return true, nil
	}

	// When typing API key in Step 2, capture all printable runes and control keys directly
	if w.Step == wizardStepKey {
		p := w.CurrentProvider()
		if keyMsg.Type != tea.KeyCtrlD {
			w.removeKey = false
		}
		switch keyMsg.String() {
		case "backspace":
			if len(w.KeyInput) > 0 {
				w.KeyInput = w.KeyInput[:len(w.KeyInput)-1]
			}
			return false, nil
		case "enter":
			if p != "ollama" && p != "lmstudio" {
				if strings.TrimSpace(w.KeyInput) == "" {
					if !w.providerHasKey(p) {
						w.StatusMsg = "Enter an API key to continue."
						return false, nil
					}
				} else {
					if _, err := credentials.NewManager(nil).Store(p, w.KeyInput, false); err != nil {
						w.StatusMsg = "Could not save the API key. Check the OS keychain and try again."
						return false, nil
					}
				}
				w.KeyInput = ""
			}
			w.StatusMsg = ""
			w.Step = wizardStepModel
			return false, nil
		case "ctrl+d":
			if !w.settings || p == "ollama" || p == "lmstudio" {
				return false, nil
			}
			if !w.removeKey {
				w.removeKey = true
				w.StatusMsg = "Press Ctrl+D again to remove stored credentials."
				return false, nil
			}
			w.removeKey = false
			if err := credentials.NewManager(nil).Delete(p); err != nil {
				w.StatusMsg = "Could not remove stored credentials. Check the OS keychain and try again."
			} else {
				w.KeyInput = ""
				w.StatusMsg = "Stored credentials removed. Running sessions and environment keys may still be active."
			}
			return false, nil
		default:
			if p != "ollama" && p != "lmstudio" {
				runes := keyMsg.Runes
				if len(runes) > 0 {
					w.KeyInput += string(runes)
				}
			}
			return false, nil
		}
	}

	if w.Step == wizardStepModel {
		fields := []*string{&w.ModelInput, &w.ContextWindowInput, &w.PriceInInput, &w.PriceOutInput, &w.BaseURLInput}
		switch keyMsg.String() {
		case "tab":
			w.ActiveField = (w.ActiveField + 1) % len(fields)
			return false, nil
		case "shift+tab":
			w.ActiveField = (w.ActiveField + len(fields) - 1) % len(fields)
			return false, nil
		case "backspace":
			field := fields[w.ActiveField]
			runes := []rune(*field)
			if len(runes) > 0 {
				*field = string(runes[:len(runes)-1])
			}
		case "enter":
			if w.SelectedModel() == "" {
				w.StatusMsg = "Enter the model ID you want to use."
				w.ActiveField = 0
				return false, nil
			}
			if cw := strings.TrimSpace(w.ContextWindowInput); cw != "" && w.ContextWindow() <= 0 {
				w.StatusMsg = "Enter a positive whole number for context window, or leave it blank."
				w.ActiveField = 1
				return false, nil
			}
			for i, input := range []string{w.PriceInInput, w.PriceOutInput} {
				if input = strings.TrimSpace(input); input != "" {
					if price, err := strconv.ParseFloat(input, 64); err != nil || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
						w.StatusMsg = "Enter a positive price or leave the field blank."
						w.ActiveField = i + 2
						return false, nil
					}
				}
			}
			w.Step = wizardStepDone
			return true, nil
		default:
			if len(keyMsg.Runes) > 0 {
				*fields[w.ActiveField] += string(keyMsg.Runes)
				w.StatusMsg = ""
			}
		}
		return false, nil
	}

	switch keyMsg.String() {
	case "up", "k":
		switch w.Step {
		case wizardStepProvider:
			if w.ProviderIndex > 0 {
				w.ProviderIndex--
			}
		}

	case "down", "j":
		switch w.Step {
		case wizardStepProvider:
			if w.ProviderIndex < len(w.Providers)-1 {
				w.ProviderIndex++
			}
		}

	case "1", "2", "3", "4", "5":
		if w.Step == wizardStepProvider {
			idx := int(keyMsg.String()[0] - '1')
			if idx >= 0 && idx < len(w.Providers) {
				w.ProviderIndex = idx
			}
		}

	case "enter":
		switch w.Step {
		case wizardStepProvider:
			p := w.CurrentProvider()
			if p == w.initialProvider {
				w.BaseURLInput = w.initialEndpoint
			}
			w.Step = wizardStepKey
		}
	}

	return false, nil
}

func (w *WizardState) providerHasKey(p string) bool {
	if p == "ollama" || p == "lmstudio" {
		return true
	}
	cred := credentials.NewManager(nil).Resolve(p)
	return cred.Source != credentials.SourceNone && strings.TrimSpace(cred.Key) != ""
}

func (w *WizardState) SelectedModel() string {
	return strings.TrimSpace(w.ModelInput)
}

func (w *WizardState) ContextWindow() int {
	cw, _ := strconv.Atoi(strings.TrimSpace(w.ContextWindowInput))
	return cw
}

func (w *WizardState) PriceIn() float64 {
	pi, _ := strconv.ParseFloat(strings.TrimSpace(w.PriceInInput), 64)
	return pi
}

func (w *WizardState) PriceOut() float64 {
	po, _ := strconv.ParseFloat(strings.TrimSpace(w.PriceOutInput), 64)
	return po
}

func (w *WizardState) Render(width int, styles Styles) string {
	width = min(width, 80)
	box := fitPanel(styles.BorderBox.Padding(1, 2), width)
	columns := max(1, width-box.GetHorizontalFrameSize())

	var sb strings.Builder
	heading := "Welcome to Forge"
	if w.settings {
		heading = "Model settings"
	}
	step := int(w.Step)
	if step > 3 {
		step = 3
	}
	title := styles.UserPrompt.Render(fmt.Sprintf("%s (Step %d/3)", heading, step))
	sb.WriteString(title + "\n\n")

	switch w.Step {
	case wizardStepProvider:
		sb.WriteString("Select your primary LLM provider (use ↑/↓ or 1-5, Enter to continue):\n\n")
		for i, p := range w.Providers {
			prefix := "  "
			if i == w.ProviderIndex {
				prefix = "❯ "
			}
			line := fmt.Sprintf("%s%d. %s", prefix, i+1, w.ProviderDisplayName(p))
			if i == w.ProviderIndex {
				sb.WriteString(styles.Selected.Render(line) + "\n")
			} else {
				sb.WriteString(styles.AssistantText.Render(line) + "\n")
			}
		}
		sb.WriteString("\n" + styles.SystemInfo.Render("No environment variable is required. The key is saved in your OS keychain."))
		sb.WriteString("\n" + styles.SystemInfo.Render("[Esc: Skip and enter the terminal]"))

	case wizardStepKey:
		p := w.CurrentProvider()
		if p == "ollama" || p == "lmstudio" {
			fmt.Fprintf(&sb, "Local Provider: %s\n\n", strings.ToUpper(p))
			sb.WriteString("No API key required for local models.\n")
			sb.WriteString(styles.UserPrompt.Render("Press Enter to continue.") + "\n\n")
		} else {
			fmt.Fprintf(&sb, "Enter API Key for %s:\n\n", strings.ToUpper(p))
			mask := "•"
			if isDumbTerminal() {
				mask = "*"
			}
			masked := strings.Repeat(mask, min(len(w.KeyInput), max(1, columns-5)))
			if masked == "" {
				masked = "(paste key here)"
			}
			sb.WriteString(styles.Selected.Render("Key: "+masked) + "\n\n")
			console := w.ProviderKeyConsole(p)
			if console != "" {
				sb.WriteString(styles.SystemInfo.Render("Get your API key at: "+console) + "\n")
			}
			sb.WriteString(styles.SystemInfo.Render("Keys are stored securely in your OS Keychain and never logged.") + "\n\n")
			if w.StatusMsg != "" {
				sb.WriteString(styles.ErrorText.Render(w.StatusMsg) + "\n\n")
			}
			sb.WriteString("If a credential is already configured, leave the field blank.\n")
			sb.WriteString(styles.UserPrompt.Render("Enter: continue · Esc: cancel"))
			if w.settings {
				sb.WriteString(" · Ctrl+D: remove stored key")
			}
		}

	case wizardStepModel:
		p := w.CurrentProvider()
		fmt.Fprintf(&sb, "Enter model configuration for %s:\n\n", strings.ToUpper(p))

		mShown := agent.RedactSecrets(w.ModelInput)
		if mShown == "" {
			mShown = "(type model ID)"
		}
		cwShown := w.ContextWindowInput
		if cwShown == "" {
			cwShown = "(optional, e.g. 128000)"
		}
		piShown := w.PriceInInput
		if piShown == "" {
			piShown = "(optional, e.g. 2.50)"
		}
		poShown := w.PriceOutInput
		if poShown == "" {
			poShown = "(optional, e.g. 10.00)"
		}

		endpoint := agent.RedactSecrets(w.BaseURLInput)
		if endpoint == "" {
			endpoint = "(provider endpoint)"
		}
		for i, row := range []string{"Model ID: " + mShown, "Context window: " + cwShown, "Input price ($/M): " + piShown, "Output price ($/M): " + poShown, "Endpoint: " + endpoint} {
			prefix := "  "
			if w.ActiveField == i {
				prefix = "❯ "
			}
			row = truncateVisual(prefix+row, columns)
			if w.ActiveField == i {
				row = styles.Selected.Render(row)
			}
			sb.WriteString(row + "\n")
		}
		sb.WriteString("\n")

		if w.StatusMsg != "" {
			sb.WriteString(styles.ErrorText.Render(w.StatusMsg) + "\n\n")
		}
		sb.WriteString(styles.UserPrompt.Render("Enter: save and use · Tab: next field · Esc: cancel"))

	}

	return box.Render(sb.String())
}

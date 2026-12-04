package tui

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/ayushpatil0810/forge/internal/credentials"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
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
	advanced           bool
	keyAvailable       bool
	initialProvider    string
	removeKey          bool
	discoveryCancel    context.CancelFunc
	discoveryRequest   int
	discovered         []string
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

	if keyMsg.Type == tea.KeyCtrlC {
		return true, nil
	}
	if keyMsg.Type == tea.KeyEsc {
		w.cancelDiscovery()
		w.StatusMsg = ""
		switch w.Step {
		case wizardStepModel:
			w.Step = wizardStepProvider
			if !isLocalProvider(w.CurrentProvider()) {
				w.Step = wizardStepKey
			}
		case wizardStepKey:
			w.KeyInput = ""
			w.Step = wizardStepProvider
		default:
			return true, nil
		}
		return false, nil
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
				runes := []rune(w.KeyInput)
				w.KeyInput = string(runes[:len(runes)-1])
			}
			return false, nil
		case "enter":
			if p != "ollama" && p != "lmstudio" {
				if strings.TrimSpace(w.KeyInput) == "" {
					if !w.providerHasKey(p) && p != "openai" {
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
				w.keyAvailable = w.providerHasKey(p)
				w.StatusMsg = "Stored credentials removed. Running sessions and environment keys may still be active."
			}
			return false, nil
		default:
			if p != "ollama" && p != "lmstudio" {
				value := w.KeyInput + strings.TrimSpace(StripANSI(string(keyMsg.Runes)))
				if len(value) <= 8192 {
					w.KeyInput = value
				}
			}
			return false, nil
		}
	}

	if w.Step == wizardStepModel {
		fields := []*string{&w.ModelInput, &w.ContextWindowInput, &w.PriceInInput, &w.PriceOutInput, &w.BaseURLInput}
		if w.ActiveField == 4 && (keyMsg.Type == tea.KeyBackspace || len(keyMsg.Runes) > 0) {
			w.cancelDiscovery()
			w.discovered = nil
		}
		switch keyMsg.String() {
		case "ctrl+l":
			return false, w.discoverModels()
		case "up", "down":
			if w.ActiveField == 0 && len(w.discovered) > 0 {
				index := slices.Index(w.discovered, w.ModelInput)
				if keyMsg.Type == tea.KeyUp {
					index = max(0, index-1)
				} else {
					index = min(index+1, len(w.discovered)-1)
				}
				w.ModelInput = w.discovered[index]
			}
		case "ctrl+u":
			if w.ActiveField == 4 {
				w.cancelDiscovery()
				w.discovered = nil
			}
			*fields[w.ActiveField] = ""
			w.StatusMsg = ""
		case "ctrl+a":
			w.advanced = !w.advanced
			if !w.advanced && w.ActiveField != 4 {
				w.ActiveField = 0
			}
		case "tab", "shift+tab":
			if !w.advanced {
				w.ActiveField = 4 - w.ActiveField
			} else if keyMsg.Type == tea.KeyTab {
				w.ActiveField = (w.ActiveField + 1) % len(fields)
			} else {
				w.ActiveField = (w.ActiveField + len(fields) - 1) % len(fields)
			}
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
				w.advanced, w.ActiveField = true, 1
				return false, nil
			}
			for i, input := range []string{w.PriceInInput, w.PriceOutInput} {
				if input = strings.TrimSpace(input); input != "" {
					if price, err := strconv.ParseFloat(input, 64); err != nil || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
						w.StatusMsg = "Enter a positive price or leave the field blank."
						w.advanced, w.ActiveField = true, i+2
						return false, nil
					}
				}
			}
			w.Step = wizardStepDone
			return true, nil
		default:
			if len(keyMsg.Runes) > 0 {
				field := fields[w.ActiveField]
				value := *field + strings.TrimSpace(StripANSI(string(keyMsg.Runes)))
				if len(value) <= 4096 {
					*field = value
				}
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
			if p != w.initialProvider {
				w.ModelInput, w.BaseURLInput = "", ""
				w.ContextWindowInput, w.PriceInInput, w.PriceOutInput = "", "", ""
				w.discovered = nil
				w.initialProvider = p
			}
			w.Step = wizardStepKey
			if isLocalProvider(p) {
				w.Step = wizardStepModel
				return false, w.discoverModels()
			}
			w.keyAvailable = w.providerHasKey(p)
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
		sb.WriteString("\n" + styles.SystemInfo.Render("Choose cloud credentials or a local model server."))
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
			if w.keyAvailable {
				sb.WriteString("Credential detected. Leave the field blank to use it.\n")
			} else if p == "openai" {
				sb.WriteString("Paste an API key, or continue to set a keyless custom endpoint.\n")
			} else {
				sb.WriteString("Paste a provider key to continue.\n")
			}
			sb.WriteString(styles.UserPrompt.Render("Enter continue · Esc providers"))
			if w.settings {
				sb.WriteString(" · Ctrl+D: remove stored key")
			}
		}

	case wizardStepModel:
		p := w.CurrentProvider()
		fmt.Fprintf(&sb, "Enter model configuration for %s:\n\n", strings.ToUpper(p))

		mShown := agentText(w.ModelInput)
		if mShown == "" {
			mShown = "(type model ID)"
		}
		cwShown := agentText(w.ContextWindowInput)
		if cwShown == "" {
			cwShown = "(optional, e.g. 128000)"
		}
		piShown := agentText(w.PriceInInput)
		if piShown == "" {
			piShown = "(optional, e.g. 2.50)"
		}
		poShown := agentText(w.PriceOutInput)
		if poShown == "" {
			poShown = "(optional, e.g. 10.00)"
		}

		endpoint := agentText(w.BaseURLInput)
		if endpoint == "" {
			endpoint = "(provider endpoint)"
		}
		for i, row := range []string{"Model ID: " + mShown, "Context window: " + cwShown, "Input price ($/M): " + piShown, "Output price ($/M): " + poShown, "Endpoint: " + endpoint} {
			if !w.advanced && i != 0 && i != 4 {
				continue
			}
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
			sb.WriteString(styles.SystemInfo.Render(ansi.Wrap(w.StatusMsg, columns, "")) + "\n")
		}
		sb.WriteString("Ctrl+L test / discover · ↑/↓ browse found models\n")
		sb.WriteString(styles.UserPrompt.Render("Enter save and use · Tab next · Ctrl+A advanced · Esc back"))

	}

	return box.Render(sb.String())
}

func (w *WizardState) cancelDiscovery() {
	w.discoveryRequest++
	if w.discoveryCancel != nil {
		w.discoveryCancel()
		w.discoveryCancel = nil
	}
}

func (w *WizardState) applyDiscovery(result modelDiscoveryMsg) {
	w.discoveryCancel = nil
	if result.err != nil {
		w.StatusMsg = result.err.Error()
		return
	}
	w.discovered = result.models
	if len(w.discovered) == 0 {
		w.StatusMsg = "Connection verified. The endpoint reported no usable models."
		if isLocalProvider(w.CurrentProvider()) {
			w.StatusMsg = "Server reachable. Install or load a model, then press Ctrl+L."
		}
		return
	}
	if w.ModelInput == "" {
		w.ModelInput = w.discovered[0]
	}
	w.StatusMsg = fmt.Sprintf("Connection verified · %d models reported", len(w.discovered))
}

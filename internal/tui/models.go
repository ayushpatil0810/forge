package tui

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/config"
	tea "github.com/charmbracelet/bubbletea"
)

type savedModel struct {
	provider, id, endpoint string
	config.UserModelEntry
}

type modelPicker struct {
	models   []savedModel
	provider string
	settings bool
	cursor   int
	err      string
}

func (m *Model) openModelPicker(settings bool, provider string) {
	cfg, err := config.Load(config.LoadOptions{WorkspaceRoot: m.workspaceRoot})
	if err != nil {
		m.items = append(m.items, errorMessage{text: "Could not load saved models: " + err.Error()})
		m.updateViewportContent()
		return
	}
	p := &modelPicker{settings: settings, provider: provider}
	for key, entry := range cfg.Models {
		kind, id, ok := strings.Cut(key, "/")
		if !ok || kind == "" || id == "" || (provider != "" && kind != provider) {
			continue
		}
		if entry.ID != "" {
			id = entry.ID
		}
		endpoint := ""
		if entry.BaseURL != nil {
			endpoint = *entry.BaseURL
		}
		p.models = append(p.models, savedModel{provider: kind, id: id, endpoint: endpoint, UserModelEntry: entry})
	}
	sort.Slice(p.models, func(i, j int) bool {
		return config.ModelKey(p.models[i].provider, p.models[i].id) < config.ModelKey(p.models[j].provider, p.models[j].id)
	})
	m.modelPicker = p
}

func (m *Model) updateModelPicker(key tea.KeyMsg) {
	p := m.modelPicker
	switch key.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		m.modelPicker = nil
	case tea.KeyUp:
		p.cursor = max(0, p.cursor-1)
	case tea.KeyDown:
		p.cursor = min(len(p.models), p.cursor+1)
	case tea.KeyEnter:
		if p.cursor == len(p.models) {
			m.editSavedModel(savedModel{provider: p.provider}, p.settings)
		} else {
			choice := p.models[p.cursor]
			if p.settings {
				m.editSavedModel(choice, true)
			} else if err := m.saveModel(choice.provider, choice.id, choice.endpoint, nil); err != nil {
				p.err = agent.RedactSecrets(err.Error())
				return
			} else {
				m.items = append(m.items, systemMessage{text: fmt.Sprintf("Using %s/%s.", choice.provider, choice.id)})
				m.updateViewportContent()
			}
		}
		m.modelPicker = nil
	}
}

func (m *Model) editSavedModel(choice savedModel, settings bool) {
	w := NewWizardState()
	w.settings = settings
	m.SetWizard(w)
	for i, provider := range w.Providers {
		if provider == choice.provider {
			w.ProviderIndex = i
			w.Step = wizardStepKey
			w.BaseURLInput = choice.endpoint
			break
		}
	}
	w.ModelInput = choice.id
	if choice.ContextWindow > 0 {
		w.ContextWindowInput = strconv.Itoa(choice.ContextWindow)
	}
	if choice.PriceIn > 0 {
		w.PriceInInput = strconv.FormatFloat(choice.PriceIn, 'f', -1, 64)
	}
	if choice.PriceOut > 0 {
		w.PriceOutInput = strconv.FormatFloat(choice.PriceOut, 'f', -1, 64)
	}
}

func (p *modelPicker) render(width, height int, styles Styles) string {
	width = min(width, 80)
	box := fitPanel(styles.BorderBox.Padding(1, 2), width)
	columns := max(1, width-box.GetHorizontalFrameSize())
	title, action := "Saved models", "use model"
	if p.settings {
		title, action = "Settings · models and credentials", "edit model"
	}
	var sb strings.Builder
	sb.WriteString(styles.UserPrompt.Render(truncateVisual(title, columns)) + "\n\n")
	if len(p.models) == 0 {
		sb.WriteString("No models saved yet.\n")
	}
	rows := max(1, height-9)
	start := max(0, p.cursor-rows+1)
	for i := start; i <= len(p.models) && i < start+rows; i++ {
		label := "Add a model"
		if i < len(p.models) {
			model := p.models[i]
			label = agent.RedactSecrets(model.provider + "/" + model.id)
			if endpoint, err := url.Parse(model.endpoint); err == nil && endpoint.Host != "" {
				label += " · " + agent.RedactSecrets(endpoint.Host)
			}
		}
		if i == p.cursor {
			sb.WriteString(styles.Selected.Render(truncateVisual("❯ "+label, columns)) + "\n")
		} else {
			sb.WriteString(styles.AssistantText.Render(truncateVisual("  "+label, columns)) + "\n")
		}
	}
	if p.err != "" {
		sb.WriteString("\n" + styles.ErrorText.Render(p.err) + "\n")
	}
	sb.WriteString("\n↑/↓: move · Enter: " + action + " · Esc: cancel")
	return box.Render(sb.String())
}

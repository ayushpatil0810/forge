package tui

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/ayushpatil0810/forge/internal/config"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type savedModel struct {
	provider, id, endpoint string
	config.UserModelEntry
}

type modelPicker struct {
	models     []savedModel
	provider   string
	settings   bool
	cursor     int
	err        string
	query      string
	active     string
	defaultKey string
	removeKey  string
}

func (m *Model) openModelPicker(settings bool, provider string) {
	cfg, err := config.Load(config.LoadOptions{WorkspaceRoot: m.workspaceRoot})
	if err != nil {
		m.items = append(m.items, errorMessage{text: "Could not load saved models: " + err.Error()})
		m.updateViewportContent()
		return
	}
	p := &modelPicker{settings: settings, provider: provider, active: config.ModelKey(m.providerName, m.modelName), defaultKey: config.ModelKey(cfg.Provider, cfg.Model)}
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
	choices := p.matches()
	if key.Type != tea.KeyCtrlD && p.removeKey != "" {
		p.removeKey, p.err = "", ""
	}
	switch key.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		m.modelPicker = nil
		m.pendingModelSwitch = ""
	case tea.KeyCtrlD:
		if !p.settings || p.cursor >= len(choices) {
			return
		}
		choice := choices[p.cursor]
		key := config.ModelKey(choice.provider, choice.id)
		if key == p.defaultKey || key == p.active {
			p.err = "Choose a different active and default model before removing this model."
			return
		}
		if p.removeKey != key {
			p.removeKey = key
			p.err = "Press Ctrl+D again to remove this saved model. Its provider key stays in the keychain."
			return
		}
		p.removeKey = ""
		if err := config.RemoveUserModel(choice.provider, choice.id); err != nil {
			p.err = agentText(err.Error())
			return
		}
		m.openModelPicker(true, p.provider)
	case tea.KeyUp:
		p.cursor = max(0, p.cursor-1)
	case tea.KeyDown:
		p.cursor = min(len(choices), p.cursor+1)
	case tea.KeyEnter:
		if p.cursor == len(choices) {
			m.editSavedModel(savedModel{provider: p.provider}, p.settings)
		} else {
			choice := choices[p.cursor]
			if p.settings {
				m.editSavedModel(choice, true)
			} else {
				window, price, err := m.modelMetadata(choice.provider, choice.id, &choice.UserModelEntry)
				if err == nil {
					err = m.switchModelAt(choice.provider, choice.id, choice.endpoint, window, price, false)
				}
				if err != nil {
					p.err = agentText(err.Error())
					return
				}
				m.items = append(m.items, systemMessage{text: fmt.Sprintf("Using %s/%s.", choice.provider, choice.id)})
				m.updateViewportContent()
			}
		}
		if m.wizard == nil {
			m.modelPicker = nil
		}
	default:
		p.query = editSearch(p.query, key)
		p.cursor = 0
		p.err = ""
	}
}

func (m *Model) editSavedModel(choice savedModel, settings bool) {
	w := NewWizardState()
	w.settings = settings
	m.SetWizard(w)
	for i, provider := range w.Providers {
		if provider == choice.provider {
			w.ProviderIndex = i
			w.Step, w.initialProvider = wizardStepKey, provider
			w.keyAvailable = w.providerHasKey(provider)
			if isLocalProvider(provider) {
				w.Step = wizardStepModel
			}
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
		title, action = "Providers and model defaults", "edit model"
	}
	var sb strings.Builder
	sb.WriteString(styles.UserPrompt.Render(truncateVisual(title, columns)) + "\n")
	sb.WriteString(truncateVisual("Search: "+agentText(p.query)+"_", columns) + "\n")
	choices := p.matches()
	if len(choices) == 0 {
		sb.WriteString("No matching saved models.\n")
	}
	detail := ansi.Wrap(p.err, columns, "")
	rows := max(1, height-9-strings.Count(detail, "\n"))
	start := max(0, p.cursor-rows+1)
	for i := start; i <= len(choices) && i < start+rows; i++ {
		label := "Add a provider / model"
		if i < len(choices) {
			model := choices[i]
			label = agentText(model.provider + "/" + model.id)
			if config.ModelKey(model.provider, model.id) == p.active {
				label += " (active)"
			}
			if config.ModelKey(model.provider, model.id) == p.defaultKey {
				label += " (default)"
			}
			if endpoint, err := url.Parse(model.endpoint); err == nil && endpoint.Host != "" {
				label += " · " + agentText(endpoint.Host)
			}
		}
		if i == p.cursor {
			sb.WriteString(styles.Selected.Render(truncateVisual("❯ "+label, columns)) + "\n")
		} else {
			sb.WriteString(styles.AssistantText.Render(truncateVisual("  "+label, columns)) + "\n")
		}
	}
	if detail != "" {
		sb.WriteString("\n" + styles.ErrorText.Render(detail) + "\n")
	}
	sb.WriteString("\n↑/↓: move · Enter: " + action + " · Esc: cancel")
	if p.settings {
		sb.WriteString(" · Ctrl+D: remove")
	}
	return box.Render(sb.String())
}

func (p *modelPicker) matches() []savedModel {
	if p.query == "" {
		return p.models
	}
	var results []savedModel
	for _, model := range p.models {
		if matchesQuery(model.provider+"/"+model.id+" "+model.endpoint, p.query) {
			results = append(results, model)
		}
	}
	return results
}

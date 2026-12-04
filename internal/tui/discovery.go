package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ayushpatil0810/forge/internal/config"
	"github.com/ayushpatil0810/forge/internal/credentials"
	"github.com/ayushpatil0810/forge/internal/llm/openai"
	tea "github.com/charmbracelet/bubbletea"
)

func isLocalProvider(provider string) bool { return provider == "ollama" || provider == "lmstudio" }

func modelDestination(provider, endpoint string) string {
	if u, err := url.Parse(effectiveEndpoint(provider, endpoint)); err == nil && u.Host != "" {
		return provider + " at " + u.Host
	}
	if isLocalProvider(provider) {
		return provider + " on loopback"
	}
	return provider
}

func effectiveEndpoint(provider, endpoint string) string {
	if provider == "openai" && endpoint == "" {
		return strings.TrimSpace(os.Getenv("OPENAI_BASE_URL"))
	}
	return endpoint
}

func validateModelEndpoint(endpoint string) error {
	if endpoint == "" {
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("enter an HTTP or HTTPS endpoint without credentials, query parameters, or a fragment")
	}
	if msg := config.CheckInsecureBaseURL(endpoint); msg != "" {
		return errors.New(msg)
	}
	return nil
}

type modelDiscoveryMsg struct {
	wizard  *WizardState
	request int
	models  []string
	err     error
}

func (w *WizardState) discoverModels() tea.Cmd {
	if err := validateModelEndpoint(effectiveEndpoint(w.CurrentProvider(), strings.TrimSpace(w.BaseURLInput))); err != nil {
		w.StatusMsg = agentText(err.Error())
		return nil
	}
	w.cancelDiscovery()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	w.discoveryCancel = cancel
	w.StatusMsg = "Checking model list..."
	provider, endpoint, request := w.CurrentProvider(), strings.TrimSpace(w.BaseURLInput), w.discoveryRequest
	return func() tea.Msg {
		defer cancel()
		models, err := fetchProviderModels(ctx, provider, endpoint)
		return modelDiscoveryMsg{wizard: w, request: request, models: models, err: err}
	}
}

func fetchProviderModels(ctx context.Context, provider, endpoint string) ([]string, error) {
	endpoint = effectiveEndpoint(provider, endpoint)
	if err := validateModelEndpoint(endpoint); err != nil {
		return nil, err
	}
	key := ""
	if !isLocalProvider(provider) {
		key = credentials.NewManager(nil).Resolve(provider).Key
		if key == "" && (provider != "openai" || endpoint == "") {
			return nil, errors.New("no provider credential found. Return to the credential step or enter the model ID manually")
		}
	}
	endpoint = strings.TrimRight(endpoint, "/")
	modelsURL := ""
	switch provider {
	case "openai":
		modelsURL = openai.NormalizeBaseURL(endpoint) + "/models"
	case "anthropic":
		if endpoint == "" {
			endpoint = "https://api.anthropic.com/v1/messages"
		}
		modelsURL = strings.TrimSuffix(endpoint, "/messages") + "/models"
	case "gemini":
		if endpoint == "" {
			endpoint = "https://generativelanguage.googleapis.com"
		}
		modelsURL = endpoint + "/v1beta/models"
	case "ollama", "lmstudio":
		if endpoint == "" && provider == "ollama" {
			endpoint = "http://127.0.0.1:11434"
		} else if endpoint == "" {
			endpoint = "http://127.0.0.1:1234"
		}
		modelsURL = openai.NormalizeBaseURL(endpoint) + "/models"
	default:
		return nil, errors.New("model discovery is unavailable for this provider")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, errors.New("could not read the model list at that endpoint")
	}
	switch provider {
	case "openai":
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	case "anthropic":
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "gemini":
		req.Header.Set("x-goog-api-key", key)
	}

	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		if isLocalProvider(provider) {
			return nil, errors.New("Local server unreachable. Start the server, check the endpoint, then press Ctrl+L to retry.")
		}
		return nil, errors.New("Provider unreachable. Check the endpoint and network, then press Ctrl+L to retry.")
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errors.New("The provider refused access to its model list. Check the credential or endpoint permissions.")
	case http.StatusTooManyRequests:
		return nil, errors.New("Model discovery is rate limited. Retry later or enter the model ID manually.")
	default:
		return nil, fmt.Errorf("Model list returned HTTP %d. Check the endpoint or enter a model ID manually", resp.StatusCode)
	}
	var list struct {
		Data   []struct{ ID string }
		Models []struct {
			Name                       string
			SupportedGenerationMethods []string
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&list); err != nil || (list.Data == nil && list.Models == nil) {
		return nil, errors.New("The endpoint returned an invalid or oversized model list. Enter a model ID manually or check the server.")
	}
	var models []string
	for _, model := range list.Data {
		models = append(models, model.ID)
	}
	for _, model := range list.Models {
		if slices.Contains(model.SupportedGenerationMethods, "generateContent") {
			models = append(models, strings.TrimPrefix(model.Name, "models/"))
		}
	}
	models = slices.DeleteFunc(models, func(id string) bool {
		return id == "" || len(id) > 256 || agentText(id) != id || strings.ContainsAny(id, "\r\n\t")
	})
	slices.Sort(models)
	return slices.Compact(models), nil
}

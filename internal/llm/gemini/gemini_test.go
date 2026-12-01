package gemini_test

import (
	"strings"
	"testing"

	"github.com/ayushpatil0810/forge/internal/llm/gemini"
)

func TestMissingAPIKeyFailsFast(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	_, err := gemini.New(gemini.Config{})
	if err == nil {
		t.Fatal("expected error when GEMINI_API_KEY and GOOGLE_API_KEY are missing")
	}
	if !strings.Contains(err.Error(), "GEMINI_API_KEY") {
		t.Fatalf("expected error mentioning GEMINI_API_KEY, got: %v", err)
	}
}

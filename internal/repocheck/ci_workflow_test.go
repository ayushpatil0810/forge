package repocheck

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestWorkflowsPinReleaseTooling(t *testing.T) {
	root := repoRoot(t)
	read := func(parts ...string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(append([]string{root}, parts...)...))
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	ci := read(".github", "workflows", "ci.yml")
	release := read(".github", "workflows", "release.yml")
	pin := regexp.MustCompile(`^[\w./-]+@[a-f0-9]{40}$`)
	for _, workflow := range []string{ci, release} {
		for _, line := range strings.Split(workflow, "\n") {
			if action, ok := strings.CutPrefix(strings.TrimSpace(line), "uses:"); ok {
				ref, _, _ := strings.Cut(strings.TrimSpace(action), " #")
				if !pin.MatchString(strings.TrimSpace(ref)) {
					t.Errorf("action must use a full commit SHA: %s", line)
				}
			}
		}
	}

	const releaseGo = "go-version: '1.27.4'"
	const releaser = "version: v2.20.2"
	requireStepSettings(t, ci, "Set up release Go", releaseGo)
	requireStepSettings(t, ci, "Check release configuration", releaser, "args: check")
	requireStepSettings(t, ci, "Run govulncheck", "run: go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...")
	requireStepSettings(t, ci, "Run golangci-lint", "version: v2.15.0")
	requireStepSettings(t, release, "Set up Go", releaseGo)
	requireStepSettings(t, release, "Run GoReleaser", releaser, "args: release --clean")

	goDirective := regexp.MustCompile(`(?m)^go ([0-9]+\.[0-9]+)(?:\.[0-9]+)?$`).FindStringSubmatch(read("go.mod"))
	if len(goDirective) != 2 || !strings.Contains(ci, "go-version: ['"+goDirective[1]+".x', 'stable']\n") {
		t.Fatal("CI matrix should test the go.mod floor and stable Go")
	}
}

func requireStepSettings(t *testing.T, workflow, name string, settings ...string) {
	t.Helper()
	for _, raw := range strings.Split(workflow, "\n      - name: ")[1:] {
		step, body, _ := strings.Cut(raw, "\n")
		if step != name {
			continue
		}
		lines := strings.Split(body, "\n")
		for _, setting := range settings {
			if !slices.ContainsFunc(lines, func(line string) bool { return strings.TrimSpace(line) == setting }) {
				t.Errorf("%s must set %q", name, setting)
			}
		}
		return
	}
	t.Errorf("workflow step %q is missing", name)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

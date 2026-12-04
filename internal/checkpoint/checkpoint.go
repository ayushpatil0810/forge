// Package checkpoint implements an isolated, shadow-git repository snapshot and undo engine (SPEC §3.4 S-3, S-4, S-7).
package checkpoint

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/tools"
)

const (
	DefaultMaxCheckpoints = 50
	DefaultMaxFileSize    = 10 * 1024 * 1024 // 10MB
)

// Checkpoint represents a recorded snapshot in the shadow repository.
type Checkpoint struct {
	ID           string    `json:"id"`
	Commit       string    `json:"commit"`
	Tree         string    `json:"tree"`
	Message      string    `json:"message"`
	Timestamp    time.Time `json:"timestamp"`
	SkippedFiles []string  `json:"skipped_files,omitempty"`
}

// Manager manages shadow git checkpoints for a specific workspace.
type Manager struct {
	mu             sync.Mutex
	WorkspaceRoot  string
	ShadowDir      string
	MaxCheckpoints int
	MaxFileSize    int64
	LockTimeout    time.Duration
	disabled       bool
	disableReason  string
	initialized    bool
}

func (m *Manager) lockTimeout() time.Duration {
	if m.LockTimeout > 0 {
		return m.LockTimeout
	}
	return 30 * time.Second
}

// GitVersionFunc allows mocking git version output in tests.
var gitVersionCmd = func(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "--version")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// SetGitVersionCmdForTesting allows tests to simulate different Git versions.
func SetGitVersionCmdForTesting(fn func(ctx context.Context) (string, error)) func() {
	orig := gitVersionCmd
	gitVersionCmd = fn
	return func() { gitVersionCmd = orig }
}

// ParseGitVersion extracts major and minor integers from a git --version string.
func ParseGitVersion(raw string) (major, minor int, err error) {
	fields := strings.Fields(raw)
	for i, f := range fields {
		if f == "version" && i+1 < len(fields) {
			parts := strings.Split(fields[i+1], ".")
			if len(parts) >= 2 {
				maj, err1 := strconv.Atoi(parts[0])
				min, err2 := strconv.Atoi(parts[1])
				if err1 == nil && err2 == nil {
					return maj, min, nil
				}
			}
		}
	}
	return 0, 0, fmt.Errorf("unable to parse git version from %q", raw)
}

// IsDisabled reports whether checkpoints are disabled (e.g. due to unsupported git version).
func (m *Manager) IsDisabled() (bool, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.disabled, m.disableReason
}

// New creates a new checkpoint manager for the given workspace root.
func New(workspaceRoot string) (*Manager, error) {
	absRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("resolving workspace root: %w", err)
	}
	cleanRoot := filepath.Clean(absRoot)

	// Canonical workspace path hash
	hash := sha256.Sum256([]byte(strings.ToLower(cleanRoot)))
	hashHex := hex.EncodeToString(hash[:16])

	cacheDir, err := os.UserCacheDir()
	if err != nil || cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), "forge-cache")
	}

	shadowDir := filepath.Join(cacheDir, "forge", "checkpoints", hashHex)

	return &Manager{
		WorkspaceRoot:  cleanRoot,
		ShadowDir:      shadowDir,
		MaxCheckpoints: DefaultMaxCheckpoints,
		MaxFileSize:    DefaultMaxFileSize,
	}, nil
}

// ensureInit initializes the isolated bare shadow repository if not yet created.
func (m *Manager) ensureInit(ctx context.Context) error {
	if m.initialized {
		return nil
	}

	// Verify git version >= 2.32 (when GIT_CONFIG_GLOBAL was introduced)
	verStr, err := gitVersionCmd(ctx)
	if err == nil {
		if maj, min, pErr := ParseGitVersion(verStr); pErr == nil {
			if maj < 2 || (maj == 2 && min < 32) {
				m.disabled = true
				m.disableReason = fmt.Sprintf("git version %d.%d is older than required 2.32.0 (GIT_CONFIG_GLOBAL isolation unsupported); checkpoints disabled", maj, min)
				m.initialized = true
				return nil
			}
		}
	}

	if _, err := os.Stat(filepath.Join(m.ShadowDir, "HEAD")); os.IsNotExist(err) {
		if err := os.MkdirAll(m.ShadowDir, 0700); err != nil {
			return fmt.Errorf("creating shadow git dir %q: %w", m.ShadowDir, err)
		}

		// Initialize bare shadow repository
		cmd := exec.CommandContext(ctx, "git", "init", "--bare", m.ShadowDir)
		cmd.Env = []string{
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=" + os.DevNull,
			"PATH=" + os.Getenv("PATH"),
			"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"),
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git init bare failed: %s (%w)", string(out), err)
		}

		// Setup info/exclude to ignore secrets, credentials, and user's .git
		infoDir := filepath.Join(m.ShadowDir, "info")
		_ = os.MkdirAll(infoDir, 0700)
		excludeContent := strings.Join([]string{
			"# Forge automated exclusion",
			".git",
			".git/**",
			".env*",
			"*.pem",
			"*.key",
			"*.pfx",
			"*.p12",
			"id_rsa*",
			"id_ed25519*",
			"id_ecdsa*",
			"id_dsa*",
			".ssh",
			".ssh/**",
			".aws",
			".aws/**",
			"credentials",
			"credentials.json",
			"",
		}, "\n")
		_ = os.WriteFile(filepath.Join(infoDir, "exclude"), []byte(excludeContent), 0600)
	}

	m.initialized = true
	return nil
}

func (m *Manager) isolatedEnv() []string {
	indexPath := filepath.Join(m.ShadowDir, "index")
	return []string{
		"GIT_DIR=" + m.ShadowDir,
		"GIT_WORK_TREE=" + m.WorkspaceRoot,
		"GIT_INDEX_FILE=" + indexPath,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_NAME=Forge",
		"GIT_AUTHOR_EMAIL=forge@localhost",
		"GIT_COMMITTER_NAME=Forge",
		"GIT_COMMITTER_EMAIL=forge@localhost",
		"PATH=" + os.Getenv("PATH"),
		"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"),
	}
}

func (m *Manager) git(ctx context.Context, args ...string) (string, error) {
	out, err := m.gitOutput(ctx, nil, args...)
	return strings.TrimSpace(out), err
}

func (m *Manager) gitOutput(ctx context.Context, input io.Reader, args ...string) (string, error) {
	// Explicit flags guarantee safety even on Git < 2.32 (where GIT_CONFIG_GLOBAL is ignored)
	fullArgs := append([]string{
		"-c", "core.hooksPath=",
		"-c", "core.autocrlf=false",
		"-c", "commit.gpgsign=false",
		"-c", "commit.template=",
		"-c", "user.useConfigOnly=false",
		"-c", "user.name=Forge",
		"-c", "user.email=forge@localhost",
	}, args...)

	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Dir = m.WorkspaceRoot
	cmd.Env = m.isolatedEnv()
	cmd.Stdin = input

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		return "", fmt.Errorf("git %s failed: %s (%w)", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	return stdout.String(), nil
}

func (m *Manager) stageSnapshot(ctx context.Context) ([]string, error) {
	paths, err := m.gitOutput(ctx, nil, "ls-files", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var stage, exclude strings.Builder
	var large []string
	// shortcut: filesystem entries can change before Git reads them, use handle-based snapshotting for hostile concurrent writers.
	for path := range strings.SplitSeq(strings.TrimSuffix(paths, "\x00"), "\x00") {
		if path == "" {
			continue
		}
		info, allowed, err := tools.CheckpointFile(m.WorkspaceRoot, path)
		if err != nil {
			return nil, fmt.Errorf("checking snapshot file %q: %w", path, err)
		}
		if allowed && info != nil && m.MaxFileSize > 0 && info.Size() > m.MaxFileSize {
			large = append(large, path)
			allowed = false
		}
		if allowed {
			stage.WriteString(path + "\x00")
		} else {
			exclude.WriteString(path + "\x00")
		}
	}
	if exclude.Len() > 0 {
		if _, err := m.gitOutput(ctx, strings.NewReader(exclude.String()), "update-index", "--force-remove", "-z", "--stdin"); err != nil {
			return nil, err
		}
	}
	if stage.Len() > 0 {
		if _, err := m.gitOutput(ctx, strings.NewReader(stage.String()), "--literal-pathspecs", "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return nil, err
		}
	}
	return large, nil
}

// Create records a new snapshot of the workspace.
func (m *Manager) Create(ctx context.Context, message string) (*Checkpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	lock, err := acquireLock(ctx, m.ShadowDir+".lock", m.lockTimeout())
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()

	if err := m.ensureInit(ctx); err != nil {
		return nil, err
	}

	if m.disabled {
		return nil, fmt.Errorf("checkpoints disabled: %s", m.disableReason)
	}
	return m.createUnlocked(ctx, message, false)
}

func (m *Manager) createUnlocked(ctx context.Context, message string, preRestore bool) (*Checkpoint, error) {
	skipped, err := m.stageSnapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("staging workspace files: %w", err)
	}

	// Write tree
	treeSHA, err := m.git(ctx, "write-tree")
	if err != nil {
		return nil, fmt.Errorf("writing tree: %w", err)
	}

	// Get current HEAD commit if any
	parentCommit, _ := m.git(ctx, "rev-parse", "--verify", "refs/heads/main")

	// If parent commit exists and has identical tree, avoid duplicate snapshot
	if parentCommit != "" && !preRestore {
		parentTree, _ := m.git(ctx, "rev-parse", parentCommit+"^{tree}")
		if parentTree == treeSHA {
			// No changes compared to last checkpoint
			chks, _ := m.listUnlocked(ctx, 1)
			if len(chks) > 0 {
				chks[0].SkippedFiles = skipped
				return &chks[0], nil
			}
		}
	}

	// Create commit
	commitArgs := []string{"commit-tree", treeSHA}
	if parentCommit != "" {
		commitArgs = append(commitArgs, "-p", parentCommit)
	}
	if message == "" {
		message = fmt.Sprintf("Checkpoint %s", time.Now().Format(time.RFC3339))
	}
	commitArgs = append(commitArgs, "-m", message)

	commitSHA, err := m.git(ctx, commitArgs...)
	if err != nil {
		return nil, fmt.Errorf("creating commit-tree: %w", err)
	}

	shortID := commitSHA[:min(8, len(commitSHA))]
	if !preRestore {
		updates := fmt.Sprintf("update refs/heads/main %s\nupdate refs/forge/checkpoints/%s %s\n", commitSHA, shortID, commitSHA)
		if _, err := m.gitOutput(ctx, strings.NewReader(updates), "update-ref", "--stdin"); err != nil {
			return nil, err
		}
		m.pruneOldCheckpoints(ctx)
	}

	return &Checkpoint{
		ID:           shortID,
		Commit:       commitSHA,
		Tree:         treeSHA,
		Message:      message,
		Timestamp:    time.Now(),
		SkippedFiles: skipped,
	}, nil
}

// Restore restores workspace files to the specified checkpoint ID.
// A pre-restore checkpoint is automatically taken first.
func (m *Manager) Restore(ctx context.Context, id string) (*Checkpoint, error) {
	return m.restore(ctx, id, "")
}

func (m *Manager) restore(ctx context.Context, id, expectedTree string) (*Checkpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	lock, err := acquireLock(ctx, m.ShadowDir+".lock", m.lockTimeout())
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()

	if err := m.ensureInit(ctx); err != nil {
		return nil, err
	}

	if m.disabled {
		return nil, fmt.Errorf("checkpoints disabled: %s", m.disableReason)
	}

	targetCommit, err := m.resolveCommit(ctx, id)
	if err != nil {
		return nil, err
	}

	targetTree, err := m.git(ctx, "rev-parse", targetCommit+"^{tree}")
	if err != nil {
		return nil, fmt.Errorf("resolving target tree: %w", err)
	}

	// Check the target before trusting snapshots made by older versions of Forge.
	entries, err := m.gitOutput(ctx, nil, "ls-tree", "-r", "-z", targetTree)
	if err != nil {
		return nil, err
	}
	existing := make(map[string]bool)
	for entry := range strings.SplitSeq(strings.TrimSuffix(entries, "\x00"), "\x00") {
		if entry == "" {
			continue
		}
		mode, _, _ := strings.Cut(entry, " ")
		_, path, _ := strings.Cut(entry, "\t")
		info, allowed, err := tools.CheckpointFile(m.WorkspaceRoot, path)
		if err != nil {
			return nil, err
		}
		if !allowed || (mode != "100644" && mode != "100755") {
			return nil, fmt.Errorf("checkpoint contains an unsafe restore path %q", path)
		}
		existing[path] = info != nil
	}

	preRestoreCP, err := m.createUnlocked(ctx, fmt.Sprintf("Pre-restore snapshot before reverting to %s", id), true)
	if err != nil {
		return nil, fmt.Errorf("creating pre-restore checkpoint: %w", err)
	}
	if expectedTree != "" && expectedTree != preRestoreCP.Tree {
		return nil, fmt.Errorf("workspace files changed after preview. Open the checkpoint again to review the latest changes")
	}
	paths, err := m.gitOutput(ctx, nil, "ls-tree", "-r", "--name-only", "-z", preRestoreCP.Tree)
	if err != nil {
		return nil, err
	}
	for path := range strings.SplitSeq(strings.TrimSuffix(paths, "\x00"), "\x00") {
		delete(existing, path)
	}
	for path, exists := range existing {
		if exists {
			return nil, fmt.Errorf("restore would overwrite %q, which was excluded from the pre-restore checkpoint", path)
		}
	}

	if _, err := m.git(ctx, "update-ref", "refs/forge/pre-restore", preRestoreCP.Commit); err != nil {
		return nil, fmt.Errorf("recording pre-restore checkpoint: %w", err)
	}
	if _, err := m.git(ctx, "read-tree", "-m", "-u", preRestoreCP.Tree, targetTree); err != nil {
		return nil, fmt.Errorf("checking out files into workspace (recovery checkpoint %s): %w", preRestoreCP.ID, err)
	}

	// Update refs/heads/main to restored commit
	if _, err := m.git(ctx, "update-ref", "refs/heads/main", targetCommit); err != nil {
		return nil, fmt.Errorf("updating restored checkpoint (recovery checkpoint %s): %w", preRestoreCP.ID, err)
	}

	shortID := targetCommit
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}

	ts := time.Now()
	if out, err := m.git(ctx, "log", "-1", "--format=%ct", targetCommit); err == nil {
		if sec, parseErr := strconv.ParseInt(strings.TrimSpace(out), 10, 64); parseErr == nil {
			ts = time.Unix(sec, 0)
		}
	}

	return &Checkpoint{
		ID:        shortID,
		Commit:    targetCommit,
		Tree:      targetTree,
		Message:   "Restored to " + id,
		Timestamp: ts,
	}, nil
}

func (m *Manager) resolveCommit(ctx context.Context, id string) (string, error) {
	commit, err := m.git(ctx, "rev-parse", "--verify", "--end-of-options", id+"^{commit}")
	if err != nil {
		commit, err = m.git(ctx, "rev-parse", "--verify", "--end-of-options", "refs/forge/checkpoints/"+id+"^{commit}")
		if err != nil {
			return "", fmt.Errorf("unknown checkpoint %q: %w", id, err)
		}
	}
	return commit, nil
}

// List returns the recorded checkpoints, newest first.
func (m *Manager) List(ctx context.Context, limit int) ([]Checkpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listUnlocked(ctx, limit)
}

func (m *Manager) listUnlocked(ctx context.Context, limit int) ([]Checkpoint, error) {
	if err := m.ensureInit(ctx); err != nil {
		return nil, err
	}

	if m.disabled {
		return nil, fmt.Errorf("checkpoints disabled: %s", m.disableReason)
	}

	out, err := m.git(ctx, "log", "refs/heads/main", "--format=%H|%T|%ct|%s", fmt.Sprintf("-n%d", limit))
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, nil
	}

	var results []Checkpoint
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 4)
		if len(parts) < 4 {
			continue
		}
		commitSHA := parts[0]
		treeSHA := parts[1]
		sec, _ := strconv.ParseInt(parts[2], 10, 64)
		msg := parts[3]

		shortID := commitSHA
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}

		results = append(results, Checkpoint{
			ID:        shortID,
			Commit:    commitSHA,
			Tree:      treeSHA,
			Message:   msg,
			Timestamp: time.Unix(sec, 0),
		})
	}
	return results, nil
}

func (m *Manager) pruneOldCheckpoints(ctx context.Context) {
	if m.MaxCheckpoints <= 0 {
		return
	}
	out, err := m.git(ctx, "rev-list", "refs/heads/main")
	if err != nil {
		return
	}
	commits := strings.Fields(out)
	if len(commits) > m.MaxCheckpoints {
		// Prune references beyond MaxCheckpoints
		for _, oldCommit := range commits[m.MaxCheckpoints:] {
			shortID := oldCommit
			if len(shortID) > 8 {
				shortID = shortID[:8]
			}
			_, _ = m.git(ctx, "update-ref", "-d", fmt.Sprintf("refs/forge/checkpoints/%s", shortID))
		}
	}
}

// AsCheckpointer wraps Manager to satisfy the agent.Checkpointer interface.
type checkpointerAdapter struct {
	m *Manager
}

func (m *Manager) AsCheckpointer() agent.Checkpointer {
	return &checkpointerAdapter{m: m}
}

func (a *checkpointerAdapter) Create(ctx context.Context, message string) (agent.CheckpointInfo, error) {
	cp, err := a.m.Create(ctx, message)
	if err != nil {
		return agent.CheckpointInfo{}, err
	}
	return agent.CheckpointInfo{
		ID:           cp.ID,
		Message:      cp.Message,
		Timestamp:    cp.Timestamp,
		SkippedFiles: cp.SkippedFiles,
	}, nil
}

func (a *checkpointerAdapter) Restore(ctx context.Context, id string) (agent.CheckpointInfo, error) {
	cp, err := a.m.Restore(ctx, id)
	if err != nil {
		return agent.CheckpointInfo{}, err
	}
	return agent.CheckpointInfo{
		ID:        cp.ID,
		Message:   cp.Message,
		Timestamp: cp.Timestamp,
	}, nil
}

func (a *checkpointerAdapter) List(ctx context.Context, limit int) ([]agent.CheckpointInfo, error) {
	list, err := a.m.List(ctx, limit)
	if err != nil {
		return nil, err
	}
	res := make([]agent.CheckpointInfo, len(list))
	for i, cp := range list {
		res[i] = agent.CheckpointInfo{
			ID:           cp.ID,
			Message:      cp.Message,
			Timestamp:    cp.Timestamp,
			SkippedFiles: cp.SkippedFiles,
		}
	}
	return res, nil
}

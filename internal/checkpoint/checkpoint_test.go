package checkpoint_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/checkpoint"
)

func TestRestorePreviewRejectsChangesAfterReview(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	path := filepath.Join(workspace, "note.txt")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("original")
	manager, err := checkpoint.New(workspace)
	if err != nil {
		t.Fatal(err)
	}
	cp, err := manager.Create(ctx, "before editing")
	if err != nil {
		t.Fatal(err)
	}
	write("reviewed")
	previewer := manager.AsCheckpointer().(agent.CheckpointPreviewer)
	preview, err := previewer.PreviewRestore(ctx, cp.ID)
	if err != nil || len(preview.Files) != 1 || preview.Files[0] != "M  note.txt" {
		t.Fatalf("unexpected preview: %+v, %v", preview, err)
	}
	write("changed after review")
	if _, err := previewer.RestorePreview(ctx, preview); err == nil || !strings.Contains(err.Error(), "after preview") {
		t.Fatalf("stale preview was accepted: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "changed after review" {
		t.Fatalf("stale restore changed the file: %q, %v", got, err)
	}
	preview, err = previewer.PreviewRestore(ctx, cp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := previewer.RestorePreview(ctx, preview); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "original" {
		t.Fatalf("confirmed restore failed: %q, %v", got, err)
	}
}

func TestRoundTripRestore(t *testing.T) {
	ws := t.TempDir()

	// Create initial workspace files
	f1 := filepath.Join(ws, "main.go")
	f2 := filepath.Join(ws, "pkg", "lib.go")
	_ = os.MkdirAll(filepath.Dir(f2), 0755)

	initialContent1 := []byte("package main\n\nfunc main() {}\n")
	initialContent2 := []byte("package pkg\n\nconst Version = \"1.0.0\"\n")
	_ = os.WriteFile(f1, initialContent1, 0644)
	_ = os.WriteFile(f2, initialContent2, 0644)

	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatalf("failed to create manager: %v", err)
	}

	// 1. Take initial checkpoint
	cp1, err := mgr.Create(context.Background(), "initial commit")
	if err != nil {
		t.Fatalf("failed to create checkpoint 1: %v", err)
	}

	// 2. Mutate files and create new file
	_ = os.WriteFile(f1, []byte("package main\n\nfunc main() { panic(\"broken\") }\n"), 0644)
	f3 := filepath.Join(ws, "[new file].txt")
	_ = os.WriteFile(f3, []byte("temporary file\n"), 0644)

	// Take second checkpoint
	cp2, err := mgr.Create(context.Background(), "broken edits")
	if err != nil {
		t.Fatalf("failed to create checkpoint 2: %v", err)
	}
	if cp1.ID == cp2.ID {
		t.Fatal("expected distinct checkpoints")
	}

	// 3. Restore cp1
	restored, err := mgr.Restore(context.Background(), cp1.ID)
	if err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	if restored == nil {
		t.Fatal("expected non-nil restored checkpoint")
	}

	// Verify byte-for-byte tree equality on main.go
	content1, err := os.ReadFile(f1)
	if err != nil {
		t.Fatalf("failed to read restored f1: %v", err)
	}
	if !bytes.Equal(content1, initialContent1) {
		t.Fatalf("restored content mismatch: got %q, want %q", string(content1), string(initialContent1))
	}
	if _, err := os.Stat(f3); !os.IsNotExist(err) {
		t.Fatalf("restore left the new file behind: %v", err)
	}

	// 4. Recover the state immediately before restore.
	_, err = mgr.Restore(context.Background(), "refs/forge/pre-restore")
	if err != nil {
		t.Fatalf("undo-of-undo restore failed: %v", err)
	}
	contentBroken, _ := os.ReadFile(f1)
	if !strings.Contains(string(contentBroken), "panic(\"broken\")") {
		t.Fatalf("expected rolled-forward content, got: %s", string(contentBroken))
	}
}

func TestUserRepoUntouched(t *testing.T) {
	ws := t.TempDir()

	// Initialize real user git repository
	cmd := exec.Command("git", "init", ws)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("user git init failed: %s (%v)", string(out), err)
	}

	_ = exec.Command("git", "-C", ws, "config", "user.name", "User").Run()
	_ = exec.Command("git", "-C", ws, "config", "user.email", "user@example.com").Run()

	file := filepath.Join(ws, "app.go")
	_ = os.WriteFile(file, []byte("package app\n"), 0644)

	_ = exec.Command("git", "-C", ws, "add", ".").Run()
	_ = exec.Command("git", "-C", ws, "commit", "-m", "user commit").Run()

	userHEADBefore, _ := exec.Command("git", "-C", ws, "rev-parse", "HEAD").Output()
	userStatusBefore, _ := exec.Command("git", "-C", ws, "status", "--porcelain").Output()

	// Now run Forge checkpointing
	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatal(err)
	}
	mgr.LockTimeout = 45 * time.Second

	// Take checkpoint
	cp, err := mgr.Create(context.Background(), "forge snapshot")
	if err != nil {
		t.Fatalf("forge checkpoint failed: %v", err)
	}

	// Mutate and restore
	_ = os.WriteFile(file, []byte("package app\n// edited\n"), 0644)
	_, err = mgr.Restore(context.Background(), cp.ID)
	if err != nil {
		t.Fatalf("forge restore failed: %v", err)
	}

	// Verify user's git repo is 100% untouched
	userHEADAfter, _ := exec.Command("git", "-C", ws, "rev-parse", "HEAD").Output()
	userStatusAfter, _ := exec.Command("git", "-C", ws, "status", "--porcelain").Output()

	if string(userHEADBefore) != string(userHEADAfter) {
		t.Fatalf("user HEAD changed! before: %s, after: %s", userHEADBefore, userHEADAfter)
	}
	if string(userStatusBefore) != string(userStatusAfter) {
		t.Fatalf("user git status changed! before: %s, after: %s", userStatusBefore, userStatusAfter)
	}
}

func TestNonGitWorkspace(t *testing.T) {
	ws := t.TempDir() // Plain folder with NO .git

	f := filepath.Join(ws, "notes.txt")
	_ = os.WriteFile(f, []byte("Draft 1"), 0644)

	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatal(err)
	}
	mgr.LockTimeout = 45 * time.Second

	cp1, err := mgr.Create(context.Background(), "non-git initial")
	if err != nil {
		t.Fatalf("checkpoint in non-git workspace failed: %v", err)
	}

	_ = os.WriteFile(f, []byte("Draft 2 (modified)"), 0644)

	_, err = mgr.Restore(context.Background(), cp1.ID)
	if err != nil {
		t.Fatalf("restore in non-git workspace failed: %v", err)
	}

	data, _ := os.ReadFile(f)
	if string(data) != "Draft 1" {
		t.Fatalf("expected 'Draft 1', got %q", string(data))
	}
}

func TestCRLFAndBOMPreservation(t *testing.T) {
	ws := t.TempDir()

	crlfFile := filepath.Join(ws, "windows.txt")
	crlfData := []byte("Line 1\r\nLine 2\r\nLine 3\r\n")
	_ = os.WriteFile(crlfFile, crlfData, 0644)

	bomFile := filepath.Join(ws, "utf8_bom.txt")
	bomData := append([]byte{0xEF, 0xBB, 0xBF}, []byte("BOM header content\r\n")...)
	_ = os.WriteFile(bomFile, bomData, 0644)

	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatal(err)
	}
	mgr.LockTimeout = 45 * time.Second

	cp, err := mgr.Create(context.Background(), "crlf and bom")
	if err != nil {
		t.Fatal(err)
	}

	// Mutate files
	_ = os.WriteFile(crlfFile, []byte("mutated"), 0644)
	_ = os.WriteFile(bomFile, []byte("mutated"), 0644)

	// Restore
	_, err = mgr.Restore(context.Background(), cp.ID)
	if err != nil {
		t.Fatal(err)
	}

	restoredCRLF, _ := os.ReadFile(crlfFile)
	if !bytes.Equal(restoredCRLF, crlfData) {
		t.Fatalf("CRLF line endings were modified! got %q, want %q", restoredCRLF, crlfData)
	}

	restoredBOM, _ := os.ReadFile(bomFile)
	if !bytes.Equal(restoredBOM, bomData) {
		t.Fatalf("UTF-8 BOM was modified! got %q, want %q", restoredBOM, bomData)
	}
}

func TestSizeCapSkip(t *testing.T) {
	ws := t.TempDir()

	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatal(err)
	}
	mgr.LockTimeout = 45 * time.Second
	mgr.MaxFileSize = 1024 // 1 KB cap for test

	smallFile := filepath.Join(ws, "small.txt")
	_ = os.WriteFile(smallFile, []byte("small file under 1KB"), 0644)

	largeFile := filepath.Join(ws, "large.bin")
	largeData := make([]byte, 2048) // 2 KB: exceeds cap
	_ = os.WriteFile(largeFile, largeData, 0644)

	cp, err := mgr.Create(context.Background(), "size cap check")
	if err != nil {
		t.Fatal(err)
	}

	if len(cp.SkippedFiles) == 0 {
		t.Fatalf("expected large file to be reported in SkippedFiles")
	}
	found := false
	for _, f := range cp.SkippedFiles {
		if strings.Contains(f, "large.bin") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected large.bin in skipped files, got: %v", cp.SkippedFiles)
	}
	if err := os.WriteFile(smallFile, largeData, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Restore(t.Context(), cp.ID); err == nil || !strings.Contains(err.Error(), "excluded from the pre-restore checkpoint") {
		t.Fatalf("restore error = %v, want refusal to overwrite excluded file", err)
	}
	if got, err := os.ReadFile(smallFile); err != nil || !bytes.Equal(got, largeData) {
		t.Fatalf("current large file changed during restore: %d bytes, %v", len(got), err)
	}
}

func TestSecretExclusion(t *testing.T) {
	ws := t.TempDir()

	envFile := filepath.Join(ws, ".env")
	_ = os.WriteFile(envFile, []byte("SECRET_KEY=12345\n"), 0600)

	pemFile := filepath.Join(ws, "cert.pem")
	_ = os.WriteFile(pemFile, []byte("-----BEGIN CERTIFICATE-----\n"), 0600)

	codeFile := filepath.Join(ws, "safe.go")
	_ = os.WriteFile(codeFile, []byte("package safe\n"), 0644)

	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatal(err)
	}
	mgr.LockTimeout = 45 * time.Second

	cp, err := mgr.Create(context.Background(), "secrets test")
	if err != nil {
		t.Fatal(err)
	}

	// Verify tracked files in shadow git
	cmd := exec.Command("git", "--git-dir="+mgr.ShadowDir, "ls-tree", "-r", "--name-only", cp.Tree)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ls-tree failed: %v", err)
	}

	tracked := string(out)
	if strings.Contains(tracked, ".env") {
		t.Fatalf(".env must be excluded from shadow checkpoints! tracked:\n%s", tracked)
	}
	if strings.Contains(tracked, "cert.pem") {
		t.Fatalf("*.pem must be excluded from shadow checkpoints! tracked:\n%s", tracked)
	}
	if !strings.Contains(tracked, "safe.go") {
		t.Fatalf("safe.go should be tracked, got:\n%s", tracked)
	}

	if err := os.Remove(codeFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(envFile, codeFile); err != nil {
		t.Skipf("hardlinks unavailable: %v", err)
	}
	aliased, err := mgr.Create(t.Context(), "credential alias")
	if err != nil {
		t.Fatal(err)
	}
	trackedAfter, err := exec.Command("git", "--git-dir="+mgr.ShadowDir, "ls-tree", "-r", "--name-only", aliased.Tree).Output()
	if err != nil || strings.Contains(string(trackedAfter), "safe.go") {
		t.Fatalf("alias exclusion failed: %q, %v", trackedAfter, err)
	}
	if _, err := mgr.Restore(t.Context(), cp.ID); err == nil {
		t.Fatal("restore accepted a path that now aliases a credential")
	}
	if got, err := os.ReadFile(envFile); err != nil || string(got) != "SECRET_KEY=12345\n" {
		t.Fatalf("credential changed during restore: %q, %v", got, err)
	}
}

func TestRestoreBlocksWhenSafetyCheckpointFails(t *testing.T) {
	ws := t.TempDir()
	file := filepath.Join(ws, "tracked.txt")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatal(err)
	}
	cp, err := mgr.Create(t.Context(), "original")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("unsaved edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mgr.ShadowDir, "index.lock"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Restore(t.Context(), cp.ID); err == nil || !strings.Contains(err.Error(), "creating pre-restore checkpoint") {
		t.Fatalf("restore error = %v, want failed pre-restore checkpoint", err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "unsaved edit" {
		t.Fatalf("workspace file = %q, %v", got, err)
	}
}

func TestRestoreKeepsUnbackedFileBlockingDirectory(t *testing.T) {
	ws := t.TempDir()
	dir := filepath.Join(ws, "dir")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatal(err)
	}
	mgr.MaxFileSize = 16
	cp, err := mgr.Create(t.Context(), "directory")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("x"), 32)
	if err := os.WriteFile(dir, big, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Restore(t.Context(), cp.ID); err == nil {
		t.Fatal("restore accepted an unbacked file blocking a directory")
	}
	if got, err := os.ReadFile(dir); err != nil || !bytes.Equal(got, big) {
		t.Fatalf("unbacked file changed during restore: %q, %v", got, err)
	}
}

func BenchmarkIncrementalSnapshot10kFiles(b *testing.B) {
	ws := b.TempDir()

	// Generate ~10,000 small files in hierarchy
	totalFiles := 1000
	if testing.Short() {
		totalFiles = 200
	}

	for i := 0; i < totalFiles; i++ {
		dir := filepath.Join(ws, fmt.Sprintf("dir_%02d", i%20))
		_ = os.MkdirAll(dir, 0755)
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("file_%04d.txt", i)), []byte("sample line\n"), 0644)
	}

	mgr, err := checkpoint.New(ws)
	if err != nil {
		b.Fatal(err)
	}

	// Warm-up initial snapshot
	_, err = mgr.Create(context.Background(), "baseline")
	if err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// Mutate 1 file to benchmark incremental snapshot time
		target := filepath.Join(ws, "dir_00", "file_0000.txt")
		_ = os.WriteFile(target, []byte(fmt.Sprintf("mutated %d\n", i)), 0644)

		_, err := mgr.Create(context.Background(), fmt.Sprintf("iteration %d", i))
		if err != nil {
			b.Fatalf("incremental snapshot failed: %v", err)
		}
	}
}

func TestConcurrentLockingSubprocesses(t *testing.T) {
	if os.Getenv("FORGE_TEST_SUBPROCESS_LOCK") == "1" {
		ws := os.Getenv("FORGE_TEST_WS")
		procID := os.Getenv("FORGE_TEST_PROC_ID")
		mgr, err := checkpoint.New(ws)
		if err != nil {
			fmt.Fprintf(os.Stderr, "New failed: %v\n", err)
			os.Exit(1)
		}
		mgr.LockTimeout = 45 * time.Second
		for round := 0; round < 2; round++ {
			target := filepath.Join(ws, fmt.Sprintf("proc_%s_round_%d.txt", procID, round))
			if err := os.WriteFile(target, []byte(fmt.Sprintf("proc %s round %d time %d\n", procID, round, time.Now().UnixNano())), 0644); err != nil {
				fmt.Fprintf(os.Stderr, "WriteFile failed: %v\n", err)
				os.Exit(1)
			}
			if _, err := mgr.Create(context.Background(), fmt.Sprintf("commit proc %s round %d", procID, round)); err != nil {
				fmt.Fprintf(os.Stderr, "Create failed: %v\n", err)
				os.Exit(1)
			}
			time.Sleep(30 * time.Millisecond)
		}
		os.Exit(0)
	}

	ws := t.TempDir()
	initFile := filepath.Join(ws, "init.txt")
	_ = os.WriteFile(initFile, []byte("init\n"), 0644)

	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatal(err)
	}
	mgr.LockTimeout = 45 * time.Second

	numProcs := 3
	var wg sync.WaitGroup
	errCh := make(chan error, numProcs)

	for i := 0; i < numProcs; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=TestConcurrentLockingSubprocesses", "--")
			cmd.Env = append(os.Environ(),
				"FORGE_TEST_SUBPROCESS_LOCK=1",
				fmt.Sprintf("FORGE_TEST_WS=%s", ws),
				fmt.Sprintf("FORGE_TEST_PROC_ID=%d", id),
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				errCh <- fmt.Errorf("proc %d failed (%v): %s", id, err, string(out))
			}
		}(i)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("concurrent subprocess error: %v", err)
	}

	list, err := mgr.List(context.Background(), 20)
	if err != nil {
		t.Fatalf("failed to list checkpoints: %v", err)
	}
	if len(list) < 2 {
		t.Fatalf("expected at least 2 checkpoints, got %d", len(list))
	}
}

func TestCheckpoint_NoNewWorkspaceFiles(t *testing.T) {
	ws := t.TempDir()
	fileA := filepath.Join(ws, "a.txt")
	subDir := filepath.Join(ws, "sub")
	_ = os.MkdirAll(subDir, 0755)
	fileB := filepath.Join(subDir, "b.txt")

	_ = os.WriteFile(fileA, []byte("original a"), 0644)
	_ = os.WriteFile(fileB, []byte("original b"), 0644)

	collectFiles := func() map[string]string {
		res := make(map[string]string)
		_ = filepath.Walk(ws, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(ws, path)
			data, _ := os.ReadFile(path)
			res[filepath.ToSlash(rel)] = string(data)
			return nil
		})
		return res
	}

	initialFiles := collectFiles()

	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatal(err)
	}
	mgr.LockTimeout = 45 * time.Second

	// 1. Create checkpoint
	cp, err := mgr.Create(context.Background(), "baseline")
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}

	// Verify no new files in workspace after create
	afterCreate := collectFiles()
	if len(afterCreate) != len(initialFiles) {
		t.Fatalf("Create added files to workspace: %+v vs %+v", afterCreate, initialFiles)
	}

	// 2. Mutate files and add a new one
	_ = os.WriteFile(fileA, []byte("mutated a"), 0644)
	fileC := filepath.Join(ws, "c.txt")
	_ = os.WriteFile(fileC, []byte("new c"), 0644)

	// 3. Restore checkpoint
	_, err = mgr.Restore(context.Background(), cp.ID)
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	// Verify files match original exactly - no .forge, no .lock, no extra files
	afterRestore := collectFiles()
	if len(afterRestore) != len(initialFiles) {
		t.Fatalf("Restore left extra files: %+v vs %+v", afterRestore, initialFiles)
	}
	for k, v := range initialFiles {
		if afterRestore[k] != v {
			t.Errorf("file %s mismatch after restore: got %q, want %q", k, afterRestore[k], v)
		}
	}
}

func TestCheckpoint_Sub232Degradation(t *testing.T) {
	restore := checkpoint.SetGitVersionCmdForTesting(func(ctx context.Context) (string, error) {
		return "git version 2.31.1.windows.1", nil
	})
	defer restore()

	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "sample.txt"), []byte("data"), 0644)

	mgr, err := checkpoint.New(ws)
	if err != nil {
		t.Fatal(err)
	}
	mgr.LockTimeout = 45 * time.Second

	_, err = mgr.Create(context.Background(), "test old git")
	if err == nil {
		t.Fatal("expected error on sub-2.32 git, got nil")
	}
	if !strings.Contains(err.Error(), "older than required 2.32.0") {
		t.Fatalf("expected error mentioning 'older than required 2.32.0', got: %v", err)
	}

	disabled, reason := mgr.IsDisabled()
	if !disabled {
		t.Fatal("expected manager to be disabled")
	}
	if !strings.Contains(reason, "GIT_CONFIG_GLOBAL") {
		t.Fatalf("expected reason to mention GIT_CONFIG_GLOBAL, got: %s", reason)
	}
}

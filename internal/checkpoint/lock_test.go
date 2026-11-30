package checkpoint

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLockStalenessUsesModificationTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shadow.lock")
	if err := os.WriteFile(path, []byte("pid: 1\ntime: 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if isLockStale(path, time.Minute) {
		t.Fatal("recently modified lock was treated as stale")
	}
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if !isLockStale(path, time.Minute) {
		t.Fatal("old lock was not treated as stale")
	}
}

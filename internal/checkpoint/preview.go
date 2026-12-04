package checkpoint

import (
	"context"
	"fmt"
	"strings"

	"github.com/ayushpatil0810/forge/internal/agent"
)

func (a *checkpointerAdapter) PreviewRestore(ctx context.Context, id string) (agent.RestorePreview, error) {
	m := a.m
	m.mu.Lock()
	defer m.mu.Unlock()
	lock, err := acquireLock(ctx, m.ShadowDir+".lock", m.lockTimeout())
	if err != nil {
		return agent.RestorePreview{}, err
	}
	defer func() { _ = lock.Release() }()
	if err := m.ensureInit(ctx); err != nil {
		return agent.RestorePreview{}, err
	}
	if m.disabled {
		return agent.RestorePreview{}, fmt.Errorf("checkpoints disabled: %s", m.disableReason)
	}
	target, err := m.resolveCommit(ctx, id)
	if err != nil {
		return agent.RestorePreview{}, err
	}
	if _, err = m.stageSnapshot(ctx); err != nil {
		return agent.RestorePreview{}, err
	}
	tree, err := m.git(ctx, "write-tree")
	if err != nil {
		return agent.RestorePreview{}, err
	}
	out, err := m.gitOutput(ctx, nil, "diff-tree", "-r", "--no-commit-id", "--no-renames", "--name-status", "-z", tree, target+"^{tree}")
	if err != nil {
		return agent.RestorePreview{}, err
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	preview := agent.RestorePreview{Target: target, WorkspaceTree: tree}
	for i := 0; i+1 < len(fields); i += 2 {
		preview.Files = append(preview.Files, fields[i]+"  "+fields[i+1])
	}
	return preview, nil
}

func (a *checkpointerAdapter) RestorePreview(ctx context.Context, preview agent.RestorePreview) (agent.CheckpointInfo, error) {
	cp, err := a.m.restore(ctx, preview.Target, preview.WorkspaceTree)
	if err != nil {
		return agent.CheckpointInfo{}, err
	}
	return agent.CheckpointInfo{ID: cp.ID, Message: cp.Message, Timestamp: cp.Timestamp}, nil
}

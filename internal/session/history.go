package session

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/llm"
	"github.com/ayushpatil0810/forge/internal/redact"
)

func persistedToolID(assistantID, callID string) string {
	key := sha256.Sum256([]byte(assistantID + "\x00" + callID))
	return fmt.Sprintf("call_%x", key[:12])
}

// SaveHistory keeps a model message and its related tool records consistent on disk.
func (s *Store) SaveHistory(ctx context.Context, sessionID string, msg llm.Message, assistantID string, result agent.ToolFinishedPayload) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC()
	callID, content := "", sanitize(msg.Text)
	if msg.Role == llm.RoleTool {
		callID, content = persistedToolID(assistantID, msg.ToolCallID), capToolOutput(msg.Text)
		if _, err := tx.ExecContext(ctx, `UPDATE tool_calls SET output = ?, status = ?, duration_ms = ? WHERE id = ?`, capToolOutput(result.Result), result.Status, result.DurationMs, callID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO messages (id, session_id, role, content, tool_call_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`, msg.ID, sessionID, msg.Role, content, callID, now); err != nil {
		return err
	}
	for _, call := range msg.ToolCalls {
		if _, err := tx.ExecContext(ctx, `INSERT INTO tool_calls (id, message_id, name, input, output, status, duration_ms, created_at) VALUES (?, ?, ?, ?, '', 'pending', 0, ?)`,
			persistedToolID(msg.ID, call.ID), msg.ID, sanitize(call.Name), redact.JSON(string(call.Input)), now); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET updated_at = ? WHERE id = ?`, now, sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ayushpatil0810/forge/internal/agent"
	"github.com/ayushpatil0810/forge/internal/redact"
	_ "modernc.org/sqlite"
)

const MaxToolOutputBytes = 65536 // 64KB cap

type SessionRecord struct {
	ID        string    `json:"id"`
	Workspace string    `json:"workspace"`
	Provider  string    `json:"provider"`
	Model     string    `json:"model"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type SessionSummary struct {
	ID            string    `json:"id"`
	Workspace     string    `json:"workspace"`
	Provider      string    `json:"provider"`
	Model         string    `json:"model"`
	Title         string    `json:"title"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	MessageCount  int       `json:"message_count"`
	TotalCost     float64   `json:"total_cost"`
	UnpricedCalls int       `json:"unpriced_calls,omitempty"`
}

type MessageRecord struct {
	ID         string    `json:"id"`
	SessionID  string    `json:"session_id"`
	Role       string    `json:"role"`
	Content    string    `json:"content"`
	ToolCallID string    `json:"tool_call_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type ToolCallRecord struct {
	ID         string    `json:"id"`
	MessageID  string    `json:"message_id"`
	Name       string    `json:"name"`
	Input      string    `json:"input"`
	Output     string    `json:"output"`
	Status     string    `json:"status"`
	DurationMs int64     `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
}

type CheckpointRecord struct {
	ID        string    `json:"id"`
	SessionID string    `json:"session_id"`
	TurnIndex int       `json:"turn_index"`
	GitRef    string    `json:"git_ref"`
	Files     string    `json:"files,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type UsageRecord struct {
	ID           int64     `json:"id"`
	SessionID    string    `json:"session_id"`
	Model        string    `json:"model"`
	InputTokens  int       `json:"input_tokens"`
	OutputTokens int       `json:"output_tokens"`
	Cost         float64   `json:"cost"`
	Unpriced     bool      `json:"unpriced,omitempty"`
	Compaction   bool      `json:"compaction,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type CompactionRecord = agent.CompactionRecord

// Store provides thread-safe access to session storage in SQLite.
type Store struct {
	dbPath string
	mu     sync.Mutex
	db     *sql.DB
}

// DefaultDBPath returns the session SQLite database path (or FORGE_SESSIONS_PATH if set).
func DefaultDBPath() (string, error) {
	if env := os.Getenv("FORGE_SESSIONS_PATH"); env != "" {
		return env, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("user home directory not found")
	}
	dir := filepath.Join(home, ".forge")
	return filepath.Join(dir, "sessions.db"), nil
}

// NewStore creates a Store with lazy database initialization.
func NewStore(dbPath string) (*Store, error) {
	if dbPath == "" {
		def, err := DefaultDBPath()
		if err != nil {
			return nil, err
		}
		dbPath = def
	}
	return &Store{dbPath: dbPath}, nil
}

// Open lazily opens and initializes the SQLite database with WAL and migrations.
func (s *Store) Open() (*sql.DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db != nil {
		return s.db, nil
	}

	dir := filepath.Dir(s.dbPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("creating database directory %s: %w", dir, err)
	}

	// Mode 0600 if file does not exist yet
	if _, err := os.Stat(s.dbPath); os.IsNotExist(err) {
		f, err := os.OpenFile(s.dbPath, os.O_CREATE|os.O_RDWR, 0600)
		if err == nil {
			_ = f.Close()
		}
	}

	// SQLite connection string with busy_timeout and foreign_keys
	dsn := fmt.Sprintf("%s?_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=journal_mode(WAL)", s.dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("opening sqlite database: %w", err)
	}

	db.SetMaxOpenConns(1)
	_, _ = db.Exec("PRAGMA journal_mode = WAL;")
	_, _ = db.Exec("PRAGMA busy_timeout = 5000;")
	_, _ = db.Exec("PRAGMA foreign_keys = ON;")

	// Run migrations
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	s.db = db
	return s.db, nil
}

// UpdateSessionTitle updates the title of an existing session if currently unset or default.
func (s *Store) UpdateSessionTitle(ctx context.Context, id, title string) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	title = TruncateTitle(sanitize(title))
	if title == "" {
		return nil
	}
	_, err = db.ExecContext(ctx, "UPDATE sessions SET title = ?, updated_at = ? WHERE id = ? AND (title IS NULL OR title = '' OR title = 'New Session')", title, time.Now().UTC(), id)
	return err
}

// Doctor performs an integrity check (PRAGMA quick_check) on the database file.
func (s *Store) Doctor(ctx context.Context) (string, error) {
	db, err := s.Open()
	if err != nil {
		return "", err
	}
	var res string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&res); err != nil {
		return "", fmt.Errorf("database integrity check failed: %w", err)
	}
	return res, nil
}

// Close closes the underlying SQLite database.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		err := s.db.Close()
		s.db = nil
		return err
	}
	return nil
}

// DBPath returns the configured file path.
func (s *Store) DBPath() string {
	return s.dbPath
}

func sanitize(s string) string {
	return agent.RedactSecrets(s)
}

func capToolOutput(output string) string {
	output = sanitize(output)
	if len(output) > MaxToolOutputBytes {
		return output[:MaxToolOutputBytes] + "\n\n[truncated: tool output exceeded 64KB]"
	}
	return output
}

// CreateSession persists a new session.
func (s *Store) CreateSession(ctx context.Context, rec SessionRecord) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	query := `INSERT INTO sessions (id, workspace, provider, model, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`
	_, err = db.ExecContext(ctx, query,
		rec.ID,
		rec.Workspace,
		rec.Provider,
		rec.Model,
		sanitize(rec.Title),
		rec.CreatedAt.UTC(),
		rec.UpdatedAt.UTC(),
	)
	return err
}

// UpdateSessionModel records the provider and model used for the next turn.
func (s *Store) UpdateSessionModel(ctx context.Context, id, provider, model string) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	query := `UPDATE sessions SET provider = ?, model = ?, updated_at = ? WHERE id = ?`
	result, err := db.ExecContext(ctx, query, provider, model, time.Now().UTC(), id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return fmt.Errorf("session %q not found", id)
	}
	return err
}

// GetSession retrieves a single session record by ID.
func (s *Store) GetSession(ctx context.Context, id string) (*SessionRecord, error) {
	db, err := s.Open()
	if err != nil {
		return nil, err
	}
	query := `SELECT id, workspace, provider, model, title, created_at, updated_at FROM sessions WHERE id = ?`
	row := db.QueryRowContext(ctx, query, id)

	var rec SessionRecord
	if err := row.Scan(&rec.ID, &rec.Workspace, &rec.Provider, &rec.Model, &rec.Title, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("session %q not found", id)
		}
		return nil, err
	}
	return &rec, nil
}

// ListSessions lists sessions, optionally filtered by workspace root.
func (s *Store) ListSessions(ctx context.Context, workspace string, all bool) ([]SessionSummary, error) {
	db, err := s.Open()
	if err != nil {
		return nil, err
	}

	query := `SELECT s.id, s.workspace, s.provider, s.model, s.title, s.created_at, s.updated_at,
		(SELECT COUNT(*) FROM messages m WHERE m.session_id = s.id),
		COALESCE((SELECT SUM(u.cost) FROM usage u WHERE u.session_id = s.id), 0.0),
		COALESCE((SELECT SUM(u.unpriced) FROM usage u WHERE u.session_id = s.id), 0)
		FROM sessions s`
	var args []any
	if !all && workspace != "" {
		query += " WHERE s.workspace = ?"
		args = append(args, workspace)
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY s.updated_at DESC", args...)

	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var summaries []SessionSummary
	for rows.Next() {
		var sum SessionSummary
		if err := rows.Scan(
			&sum.ID,
			&sum.Workspace,
			&sum.Provider,
			&sum.Model,
			&sum.Title,
			&sum.CreatedAt,
			&sum.UpdatedAt,
			&sum.MessageCount,
			&sum.TotalCost,
			&sum.UnpricedCalls,
		); err != nil {
			return nil, err
		}
		summaries = append(summaries, sum)
	}
	return summaries, rows.Err()
}

// DeleteSession deletes a session and cascades to messages, tool_calls, checkpoints, and usage.
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	_, _ = db.ExecContext(ctx, "DELETE FROM tool_calls WHERE message_id IN (SELECT id FROM messages WHERE session_id = ?)", id)
	_, _ = db.ExecContext(ctx, "DELETE FROM checkpoints WHERE session_id = ?", id)
	_, _ = db.ExecContext(ctx, "DELETE FROM usage WHERE session_id = ?", id)
	_, _ = db.ExecContext(ctx, "DELETE FROM compactions WHERE session_id = ?", id)
	_, _ = db.ExecContext(ctx, "DELETE FROM messages WHERE session_id = ?", id)
	res, err := db.ExecContext(ctx, "DELETE FROM sessions WHERE id = ?", id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("session %q not found", id)
	}
	return nil
}

// PruneSessions removes sessions older than retentionDays. Returns count of deleted sessions.
func (s *Store) PruneSessions(ctx context.Context, retentionDays int) (int, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	db, err := s.Open()
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	res, err := db.ExecContext(ctx, "DELETE FROM sessions WHERE updated_at < ?", cutoff)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// SaveMessage stores a provider-neutral message record.
func (s *Store) SaveMessage(ctx context.Context, m MessageRecord) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	createdAt := m.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	} else {
		createdAt = createdAt.UTC()
	}
	query := `INSERT INTO messages (id, session_id, role, content, tool_call_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`
	_, err = db.ExecContext(ctx, query,
		m.ID,
		m.SessionID,
		m.Role,
		sanitize(m.Content),
		m.ToolCallID,
		createdAt,
	)
	if err == nil {
		// update session updated_at
		_, _ = db.ExecContext(ctx, "UPDATE sessions SET updated_at = ? WHERE id = ?", createdAt, m.SessionID)
	}
	return err
}

// GetMessages loads all messages for a session in chronological order.
func (s *Store) GetMessages(ctx context.Context, sessionID string) ([]MessageRecord, error) {
	db, err := s.Open()
	if err != nil {
		return nil, err
	}
	query := `SELECT id, session_id, role, content, tool_call_id, created_at FROM messages WHERE session_id = ? ORDER BY created_at ASC`
	rows, err := db.QueryContext(ctx, query, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var msgs []MessageRecord
	for rows.Next() {
		var m MessageRecord
		var toolCallID sql.NullString
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Role, &m.Content, &toolCallID, &m.CreatedAt); err != nil {
			return nil, err
		}
		if toolCallID.Valid {
			m.ToolCallID = toolCallID.String
		}
		m.Content = sanitize(m.Content)
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

// UpdateMessageContent updates the content of an existing message.
func (s *Store) UpdateMessageContent(ctx context.Context, id, content string) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "UPDATE messages SET content = ? WHERE id = ?", sanitize(content), id)
	return err
}

// SaveToolCall stores a tool call record with inputs and capped outputs.
// Supports UPSERT so tool calls can be written on start and updated on finish.
func (s *Store) SaveToolCall(ctx context.Context, tc ToolCallRecord) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	query := `
		INSERT INTO tool_calls (id, message_id, name, input, output, status, duration_ms, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			message_id = CASE WHEN excluded.message_id != '' THEN excluded.message_id ELSE tool_calls.message_id END,
			name = CASE WHEN excluded.name != '' THEN excluded.name ELSE tool_calls.name END,
			input = CASE WHEN excluded.input != '' THEN excluded.input ELSE tool_calls.input END,
			output = CASE WHEN excluded.output != '' THEN excluded.output ELSE tool_calls.output END,
			status = excluded.status,
			duration_ms = CASE WHEN excluded.duration_ms > 0 THEN excluded.duration_ms ELSE tool_calls.duration_ms END
	`
	_, err = db.ExecContext(ctx, query,
		tc.ID,
		tc.MessageID,
		sanitize(tc.Name),
		redact.JSON(tc.Input),
		capToolOutput(tc.Output),
		tc.Status,
		tc.DurationMs,
		tc.CreatedAt.UTC(),
	)
	return err
}

// GetToolCalls retrieves all tool calls for a given assistant message.
func (s *Store) GetToolCalls(ctx context.Context, messageID string) ([]ToolCallRecord, error) {
	db, err := s.Open()
	if err != nil {
		return nil, err
	}
	query := `SELECT id, message_id, name, input, output, status, duration_ms, created_at FROM tool_calls WHERE message_id = ? ORDER BY created_at ASC`
	rows, err := db.QueryContext(ctx, query, messageID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var tcs []ToolCallRecord
	for rows.Next() {
		var tc ToolCallRecord
		if err := rows.Scan(&tc.ID, &tc.MessageID, &tc.Name, &tc.Input, &tc.Output, &tc.Status, &tc.DurationMs, &tc.CreatedAt); err != nil {
			return nil, err
		}
		tc.Name, tc.Input, tc.Output = sanitize(tc.Name), redact.JSON(tc.Input), sanitize(tc.Output)
		tcs = append(tcs, tc)
	}
	return tcs, rows.Err()
}

// SaveCheckpoint stores a checkpoint ID and metadata for a turn.
func (s *Store) SaveCheckpoint(ctx context.Context, cp CheckpointRecord) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	query := `INSERT INTO checkpoints (id, session_id, turn_index, git_ref, files, created_at) VALUES (?, ?, ?, ?, ?, ?)`
	_, err = db.ExecContext(ctx, query,
		cp.ID,
		cp.SessionID,
		cp.TurnIndex,
		cp.GitRef,
		sanitize(cp.Files),
		cp.CreatedAt.UTC(),
	)
	return err
}

// GetCheckpoints returns all checkpoints recorded for a session.
func (s *Store) GetCheckpoints(ctx context.Context, sessionID string) ([]CheckpointRecord, error) {
	db, err := s.Open()
	if err != nil {
		return nil, err
	}
	query := `SELECT id, session_id, turn_index, git_ref, files, created_at FROM checkpoints WHERE session_id = ? ORDER BY turn_index ASC`
	rows, err := db.QueryContext(ctx, query, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var cps []CheckpointRecord
	for rows.Next() {
		var cp CheckpointRecord
		var files sql.NullString
		if err := rows.Scan(&cp.ID, &cp.SessionID, &cp.TurnIndex, &cp.GitRef, &files, &cp.CreatedAt); err != nil {
			return nil, err
		}
		if files.Valid {
			cp.Files = files.String
		}
		cps = append(cps, cp)
	}
	return cps, rows.Err()
}

// SaveUsage records token usage and cost for a model turn.
func (s *Store) SaveUsage(ctx context.Context, u UsageRecord) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	query := `INSERT INTO usage (session_id, model, input_tokens, output_tokens, cost, unpriced, compaction, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`
	_, err = db.ExecContext(ctx, query,
		u.SessionID,
		u.Model,
		u.InputTokens,
		u.OutputTokens,
		u.Cost,
		u.Unpriced,
		u.Compaction,
		u.CreatedAt.UTC(),
	)
	return err
}

// SaveUsageDelta stores the usage added by a single UsageUpdated event.
func (s *Store) SaveUsageDelta(ctx context.Context, sessionID, model string, delta agent.Usage) error {
	return s.SaveUsage(ctx, UsageRecord{
		SessionID: sessionID, Model: model,
		InputTokens: delta.InputTokens, OutputTokens: delta.OutputTokens, Cost: delta.Cost,
		Unpriced: delta.UnpricedCalls > 0, Compaction: delta.CompactionTokens > 0 || delta.UnpricedCompactions > 0,
		CreatedAt: time.Now(),
	})
}

// GetUsage retrieves all usage segments for a session.
func (s *Store) GetUsage(ctx context.Context, sessionID string) ([]UsageRecord, error) {
	db, err := s.Open()
	if err != nil {
		return nil, err
	}
	query := `SELECT id, session_id, model, input_tokens, output_tokens, cost, unpriced, compaction, created_at FROM usage WHERE session_id = ? ORDER BY id ASC`
	rows, err := db.QueryContext(ctx, query, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var usages []UsageRecord
	for rows.Next() {
		var u UsageRecord
		if err := rows.Scan(&u.ID, &u.SessionID, &u.Model, &u.InputTokens, &u.OutputTokens, &u.Cost, &u.Unpriced, &u.Compaction, &u.CreatedAt); err != nil {
			return nil, err
		}
		usages = append(usages, u)
	}
	return usages, rows.Err()
}

// SaveCompaction stores a context compaction record within a database transaction.
func (s *Store) SaveCompaction(ctx context.Context, c CompactionRecord) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	createdAt := c.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting compaction transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	query := `INSERT INTO compactions (id, session_id, tier, summary, first_message_id, last_message_id, tokens_before, tokens_after, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`
	_, err = tx.ExecContext(ctx, query,
		c.ID,
		c.SessionID,
		c.Tier,
		redact.JSON(c.Summary),
		c.FirstMessageID,
		c.LastMessageID,
		c.TokensBefore,
		c.TokensAfter,
		createdAt,
	)
	if err != nil {
		return fmt.Errorf("saving compaction in transaction: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing compaction transaction: %w", err)
	}
	return nil
}

// DiscardCompactionsAfter deletes all compaction records for a session created after the specified timestamp.
func (s *Store) DiscardCompactionsAfter(ctx context.Context, sessionID string, after time.Time) error {
	db, err := s.Open()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting discard transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	afterUTC := after.UTC()
	_, err = tx.ExecContext(ctx, "DELETE FROM compactions WHERE session_id = ? AND created_at > ?", sessionID, afterUTC)
	if err != nil {
		return fmt.Errorf("deleting compactions after %v: %w", after, err)
	}
	return tx.Commit()
}

// GetCompactions retrieves all compaction records for a session in chronological order.
func (s *Store) GetCompactions(ctx context.Context, sessionID string) ([]CompactionRecord, error) {
	db, err := s.Open()
	if err != nil {
		return nil, err
	}
	query := `SELECT id, session_id, tier, summary, first_message_id, last_message_id, tokens_before, tokens_after, created_at
FROM compactions WHERE session_id = ? ORDER BY created_at ASC`
	rows, err := db.QueryContext(ctx, query, sessionID)
	if err != nil {
		return nil, fmt.Errorf("querying compactions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var compactions []CompactionRecord
	for rows.Next() {
		var c CompactionRecord
		if err := rows.Scan(
			&c.ID,
			&c.SessionID,
			&c.Tier,
			&c.Summary,
			&c.FirstMessageID,
			&c.LastMessageID,
			&c.TokensBefore,
			&c.TokensAfter,
			&c.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scanning compaction row: %w", err)
		}
		c.Summary = redact.JSON(c.Summary)
		compactions = append(compactions, c)
	}
	return compactions, rows.Err()
}

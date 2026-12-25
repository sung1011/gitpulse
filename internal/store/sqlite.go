package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Record represents a persisted AI summary for a commit in a repository.
type Record struct {
	RepoPath    string    `json:"repo_path"`
	CommitHash  string    `json:"commit_hash"`
	ShortHash   string    `json:"short_hash"`
	Author      string    `json:"author"`
	CommittedAt time.Time `json:"committed_at"`
	RawMessage  string    `json:"raw_message"`
	ChangeType  string    `json:"change_type"`
	RiskLevel   string    `json:"risk_level"`
	RiskReason  string    `json:"risk_reason,omitempty"`
	Brief       string    `json:"brief"`
	Details     []string  `json:"details"`
	FilesStat   string    `json:"files_stat"`
	Model       string    `json:"model"`
	CreatedAt   time.Time `json:"created_at"`
}

// Store wraps a local SQLite database caching commit summaries.
type Store struct {
	db *sql.DB
}

// Open opens (and initializes/migrates if needed) the SQLite database at dbPath.
func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, err
		}
	}

	schema := `
	CREATE TABLE IF NOT EXISTS commit_summaries (
		repo_path     TEXT NOT NULL,
		commit_hash   TEXT NOT NULL,
		short_hash    TEXT NOT NULL,
		author        TEXT NOT NULL,
		committed_at  INTEGER NOT NULL,
		raw_message   TEXT NOT NULL,
		change_type   TEXT NOT NULL DEFAULT '',
		risk_level    TEXT NOT NULL DEFAULT '',
		risk_reason   TEXT NOT NULL DEFAULT '',
		brief         TEXT NOT NULL,
		details_json  TEXT NOT NULL,
		files_stat    TEXT NOT NULL,
		model         TEXT NOT NULL,
		created_at    INTEGER NOT NULL,
		PRIMARY KEY (repo_path, commit_hash)
	);
	CREATE INDEX IF NOT EXISTS idx_commit_summaries_repo_time
		ON commit_summaries (repo_path, committed_at DESC);
	`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}

	// Seamless schema migration for databases created before change_type / risk columns existed.
	migrations := []string{
		"ALTER TABLE commit_summaries ADD COLUMN change_type TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE commit_summaries ADD COLUMN risk_level TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE commit_summaries ADD COLUMN risk_reason TEXT NOT NULL DEFAULT ''",
	}
	for _, m := range migrations {
		if _, err := db.Exec(m); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			_ = db.Close()
			return nil, fmt.Errorf("migrate schema: %w", err)
		}
	}

	return &Store{db: db}, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// GetMany fetches cached records for the specified commit hashes in repoPath.
func (s *Store) GetMany(repoPath string, hashes []string) (map[string]Record, error) {
	result := make(map[string]Record)
	if len(hashes) == 0 {
		return result, nil
	}

	placeholders := make([]string, len(hashes))
	args := make([]any, 0, len(hashes)+1)
	args = append(args, repoPath)
	for i, h := range hashes {
		placeholders[i] = "?"
		args = append(args, h)
	}

	query := fmt.Sprintf(`
		SELECT repo_path, commit_hash, short_hash, author, committed_at,
		       raw_message, change_type, risk_level, risk_reason,
		       brief, details_json, files_stat, model, created_at
		FROM commit_summaries
		WHERE repo_path = ? AND commit_hash IN (%s)
	`, strings.Join(placeholders, ","))

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var rec Record
		var committedUnix, createdUnix int64
		var detailsJSON string
		if err := rows.Scan(
			&rec.RepoPath,
			&rec.CommitHash,
			&rec.ShortHash,
			&rec.Author,
			&committedUnix,
			&rec.RawMessage,
			&rec.ChangeType,
			&rec.RiskLevel,
			&rec.RiskReason,
			&rec.Brief,
			&detailsJSON,
			&rec.FilesStat,
			&rec.Model,
			&createdUnix,
		); err != nil {
			return nil, err
		}
		rec.CommittedAt = time.Unix(committedUnix, 0)
		rec.CreatedAt = time.Unix(createdUnix, 0)
		_ = json.Unmarshal([]byte(detailsJSON), &rec.Details)
		result[rec.CommitHash] = rec
	}

	return result, rows.Err()
}

// Upsert inserts or updates a commit summary record.
func (s *Store) Upsert(rec Record) error {
	detailsBytes, err := json.Marshal(rec.Details)
	if err != nil {
		detailsBytes = []byte("[]")
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now()
	}

	_, err = s.db.Exec(`
		INSERT INTO commit_summaries (
			repo_path, commit_hash, short_hash, author, committed_at,
			raw_message, change_type, risk_level, risk_reason,
			brief, details_json, files_stat, model, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(repo_path, commit_hash) DO UPDATE SET
			short_hash   = excluded.short_hash,
			author       = excluded.author,
			committed_at = excluded.committed_at,
			raw_message  = excluded.raw_message,
			change_type  = excluded.change_type,
			risk_level   = excluded.risk_level,
			risk_reason  = excluded.risk_reason,
			brief        = excluded.brief,
			details_json = excluded.details_json,
			files_stat   = excluded.files_stat,
			model        = excluded.model,
			created_at   = excluded.created_at
	`,
		rec.RepoPath,
		rec.CommitHash,
		rec.ShortHash,
		rec.Author,
		rec.CommittedAt.Unix(),
		rec.RawMessage,
		rec.ChangeType,
		rec.RiskLevel,
		rec.RiskReason,
		rec.Brief,
		string(detailsBytes),
		rec.FilesStat,
		rec.Model,
		rec.CreatedAt.Unix(),
	)
	return err
}

// Delete removes a cached summary so it can be regenerated.
func (s *Store) Delete(repoPath, hash string) error {
	_, err := s.db.Exec(`DELETE FROM commit_summaries WHERE repo_path = ? AND commit_hash = ?`, repoPath, hash)
	return err
}

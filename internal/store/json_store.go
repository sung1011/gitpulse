package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Record represents a persisted AI summary for a commit in a repository.
type Record struct {
	RepoPath    string    `json:"repo_path"`
	CommitHash  string    `json:"commit_hash"`
	ShortHash   string    `json:"short_hash"`
	Author      string    `json:"author"`
	CommittedAt time.Time `json:"committed_at"`
	RawMessage  string    `json:"raw_message"`
	ChangeType  string    `json:"change_type,omitempty"`
	RiskLevel   string    `json:"risk_level,omitempty"`
	RiskReason  string    `json:"risk_reason,omitempty"`
	Brief       string    `json:"brief"`
	Details     []string  `json:"details,omitempty"`
	FilesStat   string    `json:"files_stat,omitempty"`
	Model       string    `json:"model"`
	CreatedAt   time.Time `json:"created_at"`
}

type jsonDiskFile struct {
	LastViewedAt time.Time                    `json:"last_viewed_at,omitempty"`
	Repos        map[string]map[string]Record `json:"repos"`
}

// Store persists commit summaries in a local JSON file, keeping only the current commit list per repo.
type Store struct {
	path         string
	mu           sync.RWMutex
	lastViewedAt time.Time
	data         map[string]map[string]Record
}

// Open loads (or initializes) the JSON store at storePath.
func Open(storePath string) (*Store, error) {
	s := &Store{
		path: storePath,
		data: make(map[string]map[string]Record),
	}

	if storePath == "" || storePath == ":memory:" {
		return s, nil
	}

	raw, err := os.ReadFile(storePath)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("read json store: %w", err)
	}
	if len(raw) == 0 {
		return s, nil
	}

	var disk jsonDiskFile
	if err := json.Unmarshal(raw, &disk); err != nil {
		return nil, fmt.Errorf("decode json store: %w", err)
	}
	s.lastViewedAt = disk.LastViewedAt
	if disk.Repos != nil {
		s.data = disk.Repos
	}
	return s, nil
}

// LastViewedAt returns the timestamp of the user's previous session.
func (s *Store) LastViewedAt() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastViewedAt
}

// SetLastViewedAt updates and persists the last viewed timestamp.
func (s *Store) SetLastViewedAt(t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastViewedAt = t
	return s.saveLocked()
}

// Close satisfies the store lifecycle interface.
func (s *Store) Close() error {
	return nil
}

// GetMany fetches cached records for the specified commit hashes in repoPath.
func (s *Store) GetMany(repoPath string, hashes []string) (map[string]Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make(map[string]Record)
	repoMap, ok := s.data[repoPath]
	if !ok || len(hashes) == 0 {
		return result, nil
	}
	for _, h := range hashes {
		if rec, exists := repoMap[h]; exists {
			result[h] = rec
		}
	}
	return result, nil
}

// Upsert inserts or updates a commit summary record and persists atomically to JSON.
func (s *Store) Upsert(rec Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now()
	}
	if s.data[rec.RepoPath] == nil {
		s.data[rec.RepoPath] = make(map[string]Record)
	}
	s.data[rec.RepoPath][rec.CommitHash] = rec
	return s.saveLocked()
}

// Delete removes a cached summary so it can be regenerated.
func (s *Store) Delete(repoPath, hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	repoMap, ok := s.data[repoPath]
	if !ok {
		return nil
	}
	if _, exists := repoMap[hash]; !exists {
		return nil
	}
	delete(repoMap, hash)
	return s.saveLocked()
}

// PruneRepo removes any persisted commits for repoPath that are not in keepHashes,
// ensuring the JSON file only stores summaries for the current commit list.
func (s *Store) PruneRepo(repoPath string, keepHashes []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	repoMap, ok := s.data[repoPath]
	if !ok || len(repoMap) == 0 {
		return nil
	}

	keep := make(map[string]struct{}, len(keepHashes))
	for _, h := range keepHashes {
		keep[h] = struct{}{}
	}

	changed := false
	for h := range repoMap {
		if _, ok := keep[h]; !ok {
			delete(repoMap, h)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.saveLocked()
}

func (s *Store) saveLocked() error {
	if s.path == "" || s.path == ":memory:" {
		return nil
	}

	dir := filepath.Dir(s.path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create store dir: %w", err)
		}
	}

	payload, err := json.MarshalIndent(jsonDiskFile{
		LastViewedAt: s.lastViewedAt,
		Repos:        s.data,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal json store: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".gitpulse-store-*")
	if err != nil {
		return fmt.Errorf("create temp store file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

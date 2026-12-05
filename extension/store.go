package extension

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// ErrStore is wrapped by every persistence failure.
var ErrStore = errors.New("extension: store failure")

// Record is the persisted form of a registered component. The manifest is kept
// verbatim so the management UI can show it without this package knowing its
// schema.
type Record struct {
	ID                         string          `json:"id"`
	Version                    string          `json:"version"`
	Runtime                    string          `json:"runtime"`
	Permissions                []string        `json:"permissions,omitempty"`
	Requires                   []Dependency    `json:"requires,omitempty"`
	RequiresNoActiveConnection bool            `json:"requiresNoActiveConnection,omitempty"`
	Manifest                   json.RawMessage `json:"manifest,omitempty"`
	State                      State           `json:"state"`
}

// Store persists the registry across host restarts.
type Store interface {
	Load(context.Context) ([]Record, error)
	Save(context.Context, []Record) error
}

// MemoryStore keeps records in process memory. The zero value is ready to use.
type MemoryStore struct {
	mu      sync.Mutex
	records []Record
}

// Load returns a copy of the stored records.
func (s *MemoryStore) Load(context.Context) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Record(nil), s.records...), nil
}

// Save replaces the stored records.
func (s *MemoryStore) Save(_ context.Context, records []Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append([]Record(nil), records...)
	return nil
}

// FileStore persists records as one JSON document on disk. Writes go to a
// temporary file in the same directory and are renamed into place, so a crash
// never leaves a half-written registry.
type FileStore struct {
	Path string
}

// Load reads the registry. A missing file is an empty registry.
func (s *FileStore) Load(ctx context.Context) ([]Record, error) {
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Join(ErrStore, err)
	}
	var records []Record
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, errors.Join(ErrStore, err)
	}
	return records, nil
}

// Save atomically replaces the registry file.
func (s *FileStore) Save(ctx context.Context, records []Record) error {
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return errors.Join(ErrStore, err)
	}
	data = append(data, '\n')
	if old, err := os.ReadFile(s.Path); err == nil && bytes.Equal(old, data) {
		return nil // unchanged: do not touch the file
	}
	dir := filepath.Dir(s.Path)
	tmp, err := os.CreateTemp(dir, ".registry-*.tmp")
	if err != nil {
		return errors.Join(ErrStore, err)
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op once the rename succeeded
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return errors.Join(ErrStore, err)
	}
	if err := tmp.Close(); err != nil {
		return errors.Join(ErrStore, err)
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(ErrStore, err)
	}
	if err := os.Rename(name, s.Path); err != nil {
		return errors.Join(ErrStore, err)
	}
	return nil
}

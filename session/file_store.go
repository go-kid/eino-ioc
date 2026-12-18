package session

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/go-kid/eino-ioc/kernel"
)

// FileStore is a process-local, file-backed kernel.SessionEventStore. Each
// session is one JSON file under Dir; appends rewrite that file atomically.
// Use InMemoryStore for tests and single-process prototypes; use a database or
// object store for multi-process production deployments.
type FileStore struct {
	mu  sync.Mutex
	dir string
}

// NewFileStore creates a file store rooted at dir, creating the directory when needed.
func NewFileStore(dir string) (*FileStore, error) {
	if dir == "" {
		return nil, errors.New("session: empty store dir")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &FileStore{dir: dir}, nil
}

func (s *FileStore) path(sessionID string) string {
	return filepath.Join(s.dir, hex.EncodeToString([]byte(sessionID))+".json")
}

func (s *FileStore) read(sessionID string) ([]*kernel.SessionEvent, error) {
	data, err := os.ReadFile(s.path(sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var events []*kernel.SessionEvent
	if err := json.Unmarshal(data, &events); err != nil {
		return nil, fmt.Errorf("session: decode %q: %w", sessionID, err)
	}
	return events, nil
}

// LoadEvents implements kernel.SessionEventStore.
func (s *FileStore) LoadEvents(ctx context.Context, sessionID string, req *kernel.LoadSessionEventsRequest) (*kernel.LoadSessionEventsResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	events, err := s.read(sessionID)
	if err != nil {
		return nil, err
	}
	filtered, err := selectEvents(events, req)
	if err != nil {
		return nil, err
	}
	return resultFor(append([]*kernel.SessionEvent(nil), filtered...)), nil
}

// AppendEvents implements kernel.SessionEventStore. Event IDs must be non-empty
// and unique within the session.
func (s *FileStore) AppendEvents(ctx context.Context, sessionID string, events []*kernel.SessionEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, err := s.read(sessionID)
	if err != nil {
		return err
	}
	ids := make(map[string]struct{}, len(existing)+len(events))
	for _, ev := range existing {
		if ev != nil {
			ids[ev.EventID] = struct{}{}
		}
	}
	if err := validateNewEvents(ids, events); err != nil {
		return err
	}
	next := make([]*kernel.SessionEvent, 0, len(existing)+len(events))
	next = append(next, existing...)
	next = append(next, events...)
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".session-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, s.path(sessionID)); err != nil {
		cleanup()
		return err
	}
	return nil
}

var _ kernel.SessionEventStore = (*FileStore)(nil)

package session

import (
	"bytes"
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

// JSONLStore is the JSON Lines file-backed kernel.SessionEventStore plugin.
// Each session is one append-only file at <dir>/<hex(sessionID)>.jsonl: every
// line is one JSON-encoded kernel.SessionEvent. Appends only add lines (and
// fsync the file); existing lines are never rewritten, so the log is readable
// and auditable. It is process-local: use a database/object-store adapter when
// multiple processes share sessions.
//
// The store is intentionally a small adapter behind kernel.SessionEventStore:
// switching to a database means implementing LoadEvents/AppendEvents and passing
// that store to session.Plugin.Store.
type JSONLStore struct {
	mu  sync.Mutex
	dir string
}

// NewJSONLStore creates a JSONL store rooted at dir, creating the directory when needed.
func NewJSONLStore(dir string) (*JSONLStore, error) {
	if dir == "" {
		return nil, errors.New("session: empty store dir")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &JSONLStore{dir: dir}, nil
}

// FileStore is kept as an alias for the JSONL file-backed store.
type FileStore = JSONLStore

// NewFileStore is an alias for NewJSONLStore.
func NewFileStore(dir string) (*JSONLStore, error) { return NewJSONLStore(dir) }

func (s *JSONLStore) path(sessionID string) string {
	return filepath.Join(s.dir, hex.EncodeToString([]byte(sessionID))+".jsonl")
}

func decodeJSONLEvents(sessionID string, data []byte) ([]*kernel.SessionEvent, error) {
	var out []*kernel.SessionEvent
	lines := bytes.Split(data, []byte("\n"))
	for i, raw := range lines {
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		var ev kernel.SessionEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, fmt.Errorf("session: decode %q line %d: %w", sessionID, i+1, err)
		}
		out = append(out, &ev)
	}
	return out, nil
}

func (s *JSONLStore) read(sessionID string) ([]*kernel.SessionEvent, []byte, error) {
	data, err := os.ReadFile(s.path(sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	events, err := decodeJSONLEvents(sessionID, data)
	if err != nil {
		return nil, nil, err
	}
	return events, data, nil
}

// LoadEvents implements kernel.SessionEventStore.
func (s *JSONLStore) LoadEvents(ctx context.Context, sessionID string, req *kernel.LoadSessionEventsRequest) (*kernel.LoadSessionEventsResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	events, _, err := s.read(sessionID)
	if err != nil {
		return nil, err
	}
	filtered, err := SelectEvents(events, req)
	if err != nil {
		return nil, err
	}
	return resultFor(append([]*kernel.SessionEvent(nil), filtered...)), nil
}

// AppendEvents implements kernel.SessionEventStore. It validates event IDs
// against the existing log, writes one JSON object per line and fsyncs the file.
// The log is append-only; a missing final newline in an existing file is
// repaired before the new lines are written.
func (s *JSONLStore) AppendEvents(ctx context.Context, sessionID string, events []*kernel.SessionEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(events) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, data, err := s.read(sessionID)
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

	var buf bytes.Buffer
	if len(data) > 0 && data[len(data)-1] != '\n' {
		buf.WriteByte('\n')
	}
	for _, ev := range events {
		line, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(s.path(sessionID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

var _ kernel.SessionEventStore = (*JSONLStore)(nil)

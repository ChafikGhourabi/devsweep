// Package runlog is the append-only JSON-lines action log.
package runlog

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Actions.
const (
	ActionClean   = "clean"
	ActionTrash   = "trash"
	ActionRestore = "restore"
	ActionPurge   = "purge"
	ActionSkip    = "skip"
	ActionFail    = "fail"
)

// Results.
const (
	ResultStarted  = "started"
	ResultOK       = "ok"
	ResultPartial  = "partial"
	ResultError    = "error"
	ResultDeclined = "declined"
)

// Entry is one log line.
type Entry struct {
	Time    time.Time `json:"time"`
	Run     string    `json:"run"`
	Action  string    `json:"action"`
	Entry   string    `json:"entry,omitempty"`
	Item    string    `json:"item,omitempty"`
	Rule    string    `json:"rule,omitempty"`
	Paths   []string  `json:"paths,omitempty"`
	Command []string  `json:"command,omitempty"`
	Bytes   int64     `json:"bytes"`
	Result  string    `json:"result"`
	Error   string    `json:"error,omitempty"`
}

// Log is an open append-only log file.
type Log struct {
	mu sync.Mutex
	f  *os.File
}

// Open creates the parent directory (0700) and opens path for append (file 0600).
func Open(path string) (*Log, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("log: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("log: %w", err)
	}
	return &Log{f: f}, nil
}

// Append stamps Time (UTC) when zero, writes one JSON line and syncs it.
func (l *Log) Append(e Entry) error {
	if l == nil {
		return errors.New("log: closed")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return errors.New("log: closed")
	}
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	} else {
		e.Time = e.Time.UTC()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("log: %w", err)
	}
	if _, err := l.f.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("log: %w", err)
	}
	if err := l.f.Sync(); err != nil {
		return fmt.Errorf("log: %w", err)
	}
	return nil
}

// Close closes the log. Later Appends fail.
func (l *Log) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	return f.Close()
}

// NewRunID returns yyyymmdd-hhmmss-<4 hex> for now (UTC).
func NewRunID(now time.Time) string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return now.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

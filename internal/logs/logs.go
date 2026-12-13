// Package logs stores local application and gateway diagnostics.
package logs

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	Info  = "INFO"
	Warn  = "WARN"
	Error = "ERROR"

	maxSize    = 5 << 20
	maxEntries = 500
)

var files = [...]string{"gateway.jsonl", "gateway.1.jsonl", "gateway.2.jsonl"}

type Details map[string]any

type Entry struct {
	Time    string  `json:"time"`
	Level   string  `json:"level"`
	Event   string  `json:"event"`
	Message string  `json:"message"`
	Details Details `json:"details"`
}

type Store struct {
	Dir    string
	mu     sync.Mutex
	recent []Entry
	active map[string]func() Details
	file   *os.File
	size   int64
}

func Open(dataDir string) *Store {
	s := &Store{Dir: filepath.Join(dataDir, "logs")}
	if os.MkdirAll(s.Dir, 0700) == nil {
		s.loadRecent()
		s.openFile()
	}
	return s
}

func (s *Store) openFile() {
	f, err := os.OpenFile(filepath.Join(s.Dir, files[0]), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return
	}
	s.file = f
	s.size = info.Size()
}

func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeFile()
}

func (s *Store) closeFile() {
	if s.file != nil {
		s.file.Close()
		s.file = nil
	}
}

func (s *Store) rotate() {
	s.closeFile()
	for i := len(files) - 1; i > 0; i-- {
		err := os.Rename(filepath.Join(s.Dir, files[i-1]), filepath.Join(s.Dir, files[i]))
		if err != nil && !os.IsNotExist(err) {
			return
		}
	}
	s.openFile()
}

// Read the newest records first so a full log only needs its last 500 lines parsed.
func (s *Store) loadRecent() {
	for _, name := range files {
		data, err := os.ReadFile(filepath.Join(s.Dir, name))
		if err != nil {
			continue
		}
		data = bytes.TrimSuffix(data, []byte("\n"))
		for len(data) > 0 && len(s.recent) < maxEntries {
			i := bytes.LastIndexByte(data, '\n') + 1
			var entry Entry
			if json.Unmarshal(data[i:], &entry) == nil {
				s.recent = append(s.recent, entry)
			}
			if i == 0 {
				break
			}
			data = data[:i-1]
		}
		if len(s.recent) == maxEntries {
			break
		}
	}
	slices.Reverse(s.recent)
}

func (s *Store) Recent() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := append([]Entry{}, s.recent...)
	if len(s.active) != 0 {
		for i, entry := range entries {
			if entry.Event != "gateway.chat_dispatched" {
				continue
			}
			id, _ := entry.Details["request_id"].(string)
			if snapshot := s.active[id]; snapshot != nil {
				// Keep the original record immutable for concurrent readers and JSONL.
				entries[i].Details = maps.Clone(entry.Details)
				maps.Copy(entries[i].Details, snapshot())
			}
		}
	}
	return entries
}

// TrackDispatch overlays in-flight diagnostics only on Recent results.
// The snapshot must not call back into the store.
func (s *Store) TrackDispatch(requestID string, snapshot func() Details) func() {
	if s == nil {
		return func() {}
	}
	s.mu.Lock()
	if s.active == nil {
		s.active = make(map[string]func() Details)
	}
	s.active[requestID] = snapshot
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.active, requestID)
		s.mu.Unlock()
	}
}

// Record accepts controlled diagnostic fields only. HTTP errors and request data
// must never be forwarded directly to the journal.
func (s *Store) Record(level, event, message string, details Details) {
	if s == nil {
		return
	}
	if details == nil {
		details = Details{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := Entry{Time: time.Now().Format(time.RFC3339Nano), Level: level, Event: event, Message: message, Details: details}
	if len(s.recent) == maxEntries {
		s.recent = s.recent[1:]
	}
	s.recent = append(s.recent, entry)
	if s.file == nil {
		return
	}
	data, err := json.Marshal(entry)
	if err != nil || len(data)+1 > maxSize {
		return
	}
	line := append(data, '\n')
	if s.size+int64(len(line)) > maxSize {
		s.rotate()
	}
	if s.file != nil {
		n, err := s.file.Write(line)
		s.size += int64(n)
		if err != nil {
			s.closeFile()
		}
	}
}

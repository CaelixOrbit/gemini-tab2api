// Package logs stores local application and gateway diagnostics.
package logs

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxSize    = 5 << 20
	maxEntries = 500
)

var files = [...]string{"gateway.log", "gateway.1.log", "gateway.2.log"}

type Entry struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

type Store struct {
	Dir    string
	Logger *log.Logger
	mu     sync.Mutex
	recent []Entry
	file   *os.File
	size   int64
}

func Open(dataDir string) *Store {
	s := &Store{Dir: filepath.Join(dataDir, "logs")}
	s.Logger = log.New(s, "", 0)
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
			stamp, rest, _ := strings.Cut(string(data[i:]), " ")
			level, message, ok := strings.Cut(rest, " ")
			if ok && allowed(message) {
				s.recent = append(s.recent, Entry{stamp, level, message})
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
	return append([]Entry{}, s.recent...)
}

// The gateway logger is also net/http's ErrorLog. Do not persist raw server errors.
func allowed(message string) bool {
	return (strings.HasPrefix(message, "gateway event=") || strings.HasPrefix(message, "app event=")) && !strings.ContainsAny(message, "\r\n")
}

func severity(message string) string {
	_, fields, _ := strings.Cut(message, " event=")
	name, _, _ := strings.Cut(fields, " ")
	switch {
	case strings.HasSuffix(name, "_failed"), strings.Contains(message, " outcome=error "):
		return "ERROR"
	case strings.HasSuffix(name, "_rejected"), strings.HasSuffix(name, "_cancelled"), name == "extension_disconnected",
		strings.Contains(message, " outcome=cancelled "), strings.Contains(message, " checkpoint=failed "),
		strings.HasSuffix(message, " reason=browser_exit"), strings.HasSuffix(message, " to=login_required"), strings.HasSuffix(message, " to=restricted"):
		return "WARN"
	default:
		return "INFO"
	}
}

func (s *Store) Write(p []byte) (int, error) {
	message := strings.TrimSuffix(string(p), "\n")
	if !allowed(message) {
		return len(p), nil
	}
	entry := Entry{time.Now().Format(time.RFC3339), severity(message), message}
	line := entry.Time + " " + entry.Level + " " + entry.Message + "\n"
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.recent) == maxEntries {
		s.recent = s.recent[1:]
	}
	s.recent = append(s.recent, entry)
	if len(line) > maxSize {
		return len(p), nil
	}
	if s.file != nil && s.size+int64(len(line)) > maxSize {
		s.rotate()
	}
	if s.file != nil {
		n, err := s.file.WriteString(line)
		s.size += int64(n)
		if err != nil {
			s.closeFile()
		}
	}
	return len(p), nil
}

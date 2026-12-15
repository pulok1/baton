package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Claude Code keeps every conversation as JSONL under
// ~/.claude/projects/<encoded-cwd>/<session-id>.jsonl. The format is internal
// and may change, so everything here is best-effort and tolerant.

type Todo struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

type Session struct {
	Path          string
	ID            string
	Updated       time.Time
	UserPrompts   []string
	LastAssistant string
	Todos         []Todo
	TouchedFiles  []string
	Commands      []string
	LastError     string
	Summary       string // "ai-title" line (newer) or "summary" line (older versions)
	Compacted     string // latest compaction summary, if the context was compacted
}

type block struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Content json.RawMessage `json:"content"`
	IsError bool            `json:"is_error"`
}

type rawLine struct {
	Type             string `json:"type"`
	Cwd              string `json:"cwd"`
	SessionID        string `json:"sessionId"`
	Summary          string `json:"summary"`
	AITitle          string `json:"aiTitle"`
	IsMeta           bool   `json:"isMeta"`
	IsSidechain      bool   `json:"isSidechain"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	Message          struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func claudeHome() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".claude")
}

var nonAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)

// findLatestSession returns the most recently modified session file for root.
func findLatestSession(root string) string {
	projects := filepath.Join(claudeHome(), "projects")
	var files []string
	// Fast path: the directory name is the cwd with non-alphanumerics -> '-'.
	if m, _ := filepath.Glob(filepath.Join(projects, nonAlnum.ReplaceAllString(root, "-"), "*.jsonl")); len(m) > 0 {
		files = m
	} else {
		// Slow path: scan all sessions and match on the recorded cwd.
		all, _ := filepath.Glob(filepath.Join(projects, "*", "*.jsonl"))
		for _, f := range all {
			if samePath(sessionCwd(f), root) {
				files = append(files, f)
			}
		}
	}
	if len(files) == 0 {
		return ""
	}
	sort.Slice(files, func(i, j int) bool { return modTime(files[i]).After(modTime(files[j])) })
	return files[0]
}

func modTime(p string) time.Time {
	st, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// samePath compares two directories, ignoring case on Windows and macOS
// where the file system usually does too. Claude Code may record "e:\\x"
// while os.Getwd returns "E:\\x".
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// sessionCwd returns the cwd recorded in a session file. The first lines are
// often bookkeeping records without a cwd, so it reads until one is found.
func sessionCwd(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	for i := 0; i < 500; i++ {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"cwd"`)) {
			var rl rawLine
			if json.Unmarshal(line, &rl) == nil && rl.Cwd != "" {
				return rl.Cwd
			}
		}
		if err != nil {
			break
		}
	}
	return ""
}

func parseBlocks(raw json.RawMessage) (string, []block) {
	if len(raw) == 0 {
		return "", nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var bs []block
	_ = json.Unmarshal(raw, &bs)
	return "", bs
}

func blockText(raw json.RawMessage) string {
	s, bs := parseBlocks(raw)
	if s != "" {
		return s
	}
	var parts []string
	for _, b := range bs {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// isNoise filters out slash-command wrappers, reminders and similar.
func isNoise(s string) bool {
	t := strings.TrimSpace(s)
	return t == "" || strings.HasPrefix(t, "<") || strings.HasPrefix(t, "Caveat:") ||
		strings.HasPrefix(t, "[Request interrupted")
}

func parseSession(path string) (*Session, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := &Session{Path: path, Updated: modTime(path)}
	s.ID = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, rerr := r.ReadBytes('\n')
		if len(line) > 0 {
			s.consume(line)
		}
		if rerr == io.EOF {
			break
		} else if rerr != nil {
			return s, rerr
		}
	}
	return s, nil
}

func (s *Session) consume(line []byte) {
	var rl rawLine
	if json.Unmarshal(line, &rl) != nil {
		return
	}
	switch {
	case rl.Type == "summary" && rl.Summary != "":
		s.Summary = rl.Summary
		return
	case rl.Type == "ai-title" && rl.AITitle != "":
		s.Summary = rl.AITitle
		return
	case rl.IsMeta || rl.IsSidechain:
		// meta lines are injected context; sidechains are subagent chatter
		return
	case rl.IsCompactSummary:
		s.Compacted = compactText(blockText(rl.Message.Content))
		return
	}
	text, blocks := parseBlocks(rl.Message.Content)
	switch rl.Type {
	case "user":
		if text != "" && !isNoise(text) {
			s.UserPrompts = append(s.UserPrompts, text)
		}
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if !isNoise(b.Text) {
					s.UserPrompts = append(s.UserPrompts, b.Text)
				}
			case "tool_result":
				if b.IsError {
					s.LastError = blockText(b.Content)
				}
			}
		}
	case "assistant":
		var texts []string
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					texts = append(texts, b.Text)
				}
			case "tool_use":
				s.toolUse(b)
			}
		}
		if len(texts) > 0 {
			s.LastAssistant = strings.Join(texts, "\n")
		}
	}
}

func (s *Session) toolUse(b block) {
	var in struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Command      string `json:"command"`
		Todos        []Todo `json:"todos"`
	}
	_ = json.Unmarshal(b.Input, &in)
	switch b.Name {
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		p := in.FilePath
		if p == "" {
			p = in.NotebookPath
		}
		if p != "" {
			s.TouchedFiles = uniqueAppend(s.TouchedFiles, p)
		}
	case "Bash", "PowerShell":
		if in.Command != "" {
			s.Commands = append(s.Commands, in.Command)
		}
	case "TodoWrite":
		s.Todos = in.Todos // latest list wins
	}
}

// compactText drops the fixed preamble Claude Code puts before a compaction
// summary ("This session is being continued ... Summary:").
func compactText(t string) string {
	if i := strings.Index(t, "\nSummary:"); i >= 0 {
		t = t[i+len("\nSummary:"):]
	}
	return strings.TrimSpace(t)
}

func (s *Session) PendingTodos() []Todo {
	var out []Todo
	for _, t := range s.Todos {
		if t.Status != "completed" {
			out = append(out, t)
		}
	}
	return out
}

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseSessionFixture(t *testing.T) {
	s, err := parseSession(filepath.Join("testdata", "session.jsonl"))
	if err != nil {
		t.Fatalf("parseSession: %v", err)
	}
	if s.ID != "session" {
		t.Errorf("ID = %q, want %q", s.ID, "session")
	}

	wantPrompts := []string{"Add a --verbose flag to the CLI", "Now make verbose print timings too"}
	if !reflect.DeepEqual(s.UserPrompts, wantPrompts) {
		t.Errorf("UserPrompts = %q, want %q", s.UserPrompts, wantPrompts)
	}

	if s.Summary != "Add verbose flag" {
		t.Errorf("Summary = %q, want the ai-title", s.Summary)
	}
	wantCompact := "1. Primary Request: add a --verbose flag.\n2. Pending: fix the failing test."
	if s.Compacted != wantCompact {
		t.Errorf("Compacted = %q, want %q", s.Compacted, wantCompact)
	}

	if s.LastAssistant != "last line has no newline" {
		t.Errorf("LastAssistant = %q", s.LastAssistant)
	}

	wantFiles := []string{"/work/demo/main.go", "/work/demo/flags.go", "/work/demo/nb.ipynb"}
	if !reflect.DeepEqual(s.TouchedFiles, wantFiles) {
		t.Errorf("TouchedFiles = %q, want %q", s.TouchedFiles, wantFiles)
	}

	wantCmds := []string{"go test ./...", "go vet ./..."}
	if !reflect.DeepEqual(s.Commands, wantCmds) {
		t.Errorf("Commands = %q, want %q", s.Commands, wantCmds)
	}

	if s.LastError != "vet: flags.go:3: unused variable" {
		t.Errorf("LastError = %q", s.LastError)
	}

	wantTodos := []Todo{
		{Content: "Add flag", Status: "completed"},
		{Content: "Write tests", Status: "completed"},
		{Content: "Print timings", Status: "in_progress"},
	}
	if !reflect.DeepEqual(s.Todos, wantTodos) {
		t.Errorf("Todos = %+v, want %+v", s.Todos, wantTodos)
	}
	if p := s.PendingTodos(); len(p) != 1 || p[0].Content != "Print timings" {
		t.Errorf("PendingTodos = %+v", p)
	}

	for _, p := range s.UserPrompts {
		if strings.Contains(p, "sidechain") || strings.Contains(p, "being continued") {
			t.Errorf("unexpected prompt %q", p)
		}
	}
	for _, c := range s.Commands {
		if strings.Contains(c, "sidechain") {
			t.Errorf("sidechain command leaked: %q", c)
		}
	}
}

func TestParseSessionLastTextWins(t *testing.T) {
	path := writeSession(t, t.TempDir(), "s.jsonl",
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"first"},{"type":"text","text":"second"}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Read","input":{"file_path":"x"}}]}}`,
	)
	s, err := parseSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.LastAssistant != "first\nsecond" {
		t.Errorf("LastAssistant = %q, want both text blocks joined", s.LastAssistant)
	}
	if len(s.TouchedFiles) != 0 {
		t.Errorf("Read must not count as a touched file: %q", s.TouchedFiles)
	}
}

func TestParseSessionOldSummaryLine(t *testing.T) {
	path := writeSession(t, t.TempDir(), "s.jsonl",
		`{"type":"summary","summary":"Fix login bug","leafUuid":"x"}`,
		`{"type":"user","message":{"role":"user","content":"fix the login bug"}}`,
	)
	s, err := parseSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Summary != "Fix login bug" {
		t.Errorf("Summary = %q", s.Summary)
	}
	if len(s.UserPrompts) != 1 || s.UserPrompts[0] != "fix the login bug" {
		t.Errorf("UserPrompts = %q", s.UserPrompts)
	}
}

func TestParseSessionMissingFile(t *testing.T) {
	if _, err := parseSession(filepath.Join(t.TempDir(), "nope.jsonl")); err == nil {
		t.Fatal("expected an error for a missing file")
	}
}

func TestParseSessionEmptyFile(t *testing.T) {
	path := writeSession(t, t.TempDir(), "empty.jsonl")
	s, err := parseSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.UserPrompts) != 0 || s.LastAssistant != "" || s.Summary != "" {
		t.Errorf("expected an empty session, got %+v", s)
	}
}

func TestIsNoise(t *testing.T) {
	cases := map[string]bool{
		"":                                    true,
		"   \n":                               true,
		"<command-name>/clear</command-name>": true,
		"<ide_selection>x</ide_selection>":    true,
		"Caveat: the messages below":          true,
		"[Request interrupted by user]":       true,
		"fix the bug":                         false,
		"  please refactor <Foo>":             false,
	}
	for in, want := range cases {
		if got := isNoise(in); got != want {
			t.Errorf("isNoise(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestCompactText(t *testing.T) {
	in := "This session is being continued.\n\n<system-reminder>x</system-reminder>\nSummary:\n  the work  "
	if got := compactText(in); got != "the work" {
		t.Errorf("compactText = %q", got)
	}
	if got := compactText("  no marker here "); got != "no marker here" {
		t.Errorf("compactText without marker = %q", got)
	}
}

func TestBlockText(t *testing.T) {
	if got := blockText([]byte(`"plain"`)); got != "plain" {
		t.Errorf("string content: %q", got)
	}
	if got := blockText([]byte(`[{"type":"text","text":"a"},{"type":"image"},{"type":"text","text":"b"}]`)); got != "a\nb" {
		t.Errorf("block content: %q", got)
	}
	if got := blockText(nil); got != "" {
		t.Errorf("nil content: %q", got)
	}
}

func TestSamePath(t *testing.T) {
	dir := t.TempDir()
	if !samePath(dir, dir+string(filepath.Separator)) {
		t.Error("trailing separator should not matter")
	}
	if samePath("", "") {
		t.Error("empty paths must not match")
	}
	if samePath(dir, filepath.Join(dir, "sub")) {
		t.Error("different directories matched")
	}
	upper := strings.ToUpper(dir)
	if upper != dir {
		want := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
		if got := samePath(dir, upper); got != want {
			t.Errorf("case-insensitive match = %v, want %v", got, want)
		}
	}
}

func TestSessionCwdSkipsBookkeepingLines(t *testing.T) {
	lines := make([]string, 0, 60)
	for i := 0; i < 50; i++ {
		lines = append(lines, `{"type":"queue-operation","operation":"enqueue","sessionId":"x"}`)
	}
	lines = append(lines, `{"type":"user","cwd":"/work/demo","message":{"role":"user","content":"hi"}}`)
	path := writeSession(t, t.TempDir(), "s.jsonl", lines...)
	if got := sessionCwd(path); got != "/work/demo" {
		t.Errorf("sessionCwd = %q, want /work/demo", got)
	}
	if got := sessionCwd(filepath.Join(t.TempDir(), "missing.jsonl")); got != "" {
		t.Errorf("missing file gave %q", got)
	}
}

func TestFindLatestSessionFastPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	root := filepath.Join(t.TempDir(), "my project")
	dir := filepath.Join(home, "projects", nonAlnum.ReplaceAllString(root, "-"))

	old := writeSession(t, dir, "old.jsonl", `{"type":"user","message":{"content":"a"}}`)
	recent := writeSession(t, dir, "new.jsonl", `{"type":"user","message":{"content":"b"}}`)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}

	if got := findLatestSession(root); got != recent {
		t.Errorf("findLatestSession = %q, want %q", got, recent)
	}
}

func TestFindLatestSessionByRecordedCwd(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	root := t.TempDir()
	// Directory name does not follow the encoding, so only the cwd matches.
	writeSession(t, filepath.Join(home, "projects", "elsewhere"), "a.jsonl",
		`{"type":"user","cwd":"/somewhere/else","message":{"content":"x"}}`)
	want := writeSession(t, filepath.Join(home, "projects", "renamed"), "b.jsonl",
		`{"type":"session-owner","sessionId":"b"}`,
		`{"type":"user","cwd":`+jsonString(root+string(filepath.Separator))+`,"message":{"content":"x"}}`)

	if got := findLatestSession(root); got != want {
		t.Errorf("findLatestSession = %q, want %q", got, want)
	}
}

func TestFindLatestSessionNone(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	if got := findLatestSession(t.TempDir()); got != "" {
		t.Errorf("expected no session, got %q", got)
	}
}

// writeSession writes lines as a JSONL file in dir and returns its path.
func writeSession(t *testing.T, dir, name string, lines ...string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	body := ""
	if len(lines) > 0 {
		body = strings.Join(lines, "\n") + "\n"
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func jsonString(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}

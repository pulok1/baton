package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestKeepFallbackStart(t *testing.T) {
	prev := State{
		SessionID: "s1", SessionUpdated: "u1", Generated: "2026-01-01T10:00:00Z",
		GitHead: "abc", Branch: "main",
	}
	cases := []struct {
		name      string
		prev      *State
		cur       State
		wantSince string
		wantHead  string
	}{
		{"no previous state", nil, State{SessionID: "s1", SessionUpdated: "u1", Generated: "G", GitHead: "new"}, "G", "new"},
		{"same session, no activity", &prev, State{SessionID: "s1", SessionUpdated: "u1", Generated: "G", GitHead: "new"}, prev.Generated, "abc"},
		{"claude worked since", &prev, State{SessionID: "s1", SessionUpdated: "u2", Generated: "G", GitHead: "new"}, "G", "new"},
		{"other session", &prev, State{SessionID: "s2", SessionUpdated: "u1", Generated: "G", GitHead: "new"}, "G", "new"},
		{"no session at all", &State{Generated: "old"}, State{Generated: "G", GitHead: "new"}, "G", "new"},
		{"earlier since wins", &State{SessionID: "s1", SessionUpdated: "u1", Generated: "mid", Since: "first", GitHead: "abc"},
			State{SessionID: "s1", SessionUpdated: "u1", Generated: "G", GitHead: "new"}, "first", "abc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cur := c.cur
			keepFallbackStart(c.prev, &cur)
			if cur.Since != c.wantSince || cur.GitHead != c.wantHead {
				t.Errorf("since=%q head=%q, want since=%q head=%q", cur.Since, cur.GitHead, c.wantSince, c.wantHead)
			}
		})
	}
}

// writeBackup creates a backup dir with a manifest, like commit does.
func writeBackup(t *testing.T, root string, when time.Time, files map[string]bool) string {
	t.Helper()
	dir := filepath.Join(root, ".baton", "backups", when.Format(backupStamp))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(dir, "manifest.json"), manifest{Time: when.Format(backupStamp), Files: files}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestBackupsSince(t *testing.T) {
	root := t.TempDir()
	since := time.Now().Add(-time.Hour)
	writeBackup(t, root, since.Add(-time.Minute), map[string]bool{"old": true})
	a := writeBackup(t, root, since.Add(time.Minute), map[string]bool{"a": true})
	b := writeBackup(t, root, since.Add(2*time.Minute), map[string]bool{"b": true})
	if err := os.MkdirAll(filepath.Join(root, ".baton", "backups", "not-a-stamp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := backupsSince(root, since); !reflect.DeepEqual(got, []string{a, b}) {
		t.Errorf("backupsSince = %q, want %q", got, []string{a, b})
	}
	if got := backupsSince(root, time.Time{}); len(got) != 3 {
		t.Errorf("zero time should return all 3 backups, got %q", got)
	}
}

func TestAppliedChanges(t *testing.T) {
	root := newRoot(t, map[string]string{"mod.txt": "x", "added.txt": "x", "twice.txt": "x"})
	now := time.Now()
	d1 := writeBackup(t, root, now, map[string]bool{
		"mod.txt": true, "added.txt": false, "gone.txt": true, "temp.txt": false, "twice.txt": false,
	})
	// A later apply sees twice.txt as existing; the first backup decides.
	d2 := writeBackup(t, root, now.Add(time.Second), map[string]bool{"twice.txt": true})

	got := appliedChanges(root, []string{d1, d2})
	want := []appliedChange{
		{"added.txt", "added"},
		{"gone.txt", "deleted"},
		{"mod.txt", "modified"},
		{"twice.txt", "added"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("appliedChanges = %+v, want %+v", got, want)
	}
}

func TestBuildBackWithoutGit(t *testing.T) {
	root := newRoot(t, map[string]string{"app.go": "new\n", ".baton/tasks.md": ""})
	since := time.Now().Add(-time.Hour).Truncate(time.Second)
	st := State{
		Generated: since.Add(30 * time.Minute).Format(time.RFC3339),
		Since:     since.Format(time.RFC3339),
		SessionID: "sess-1",
		Pending:   []string{"finish login"},
	}
	if err := writeJSON(filepath.Join(root, ".baton", "state.json"), st); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tasksPath(root), []byte("- [x] finish login\n- [ ] write docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeBackup(t, root, since.Add(-time.Minute), map[string]bool{"before.go": false})
	writeBackup(t, root, since.Add(time.Minute), map[string]bool{"app.go": true})
	if err := os.WriteFile(filepath.Join(root, ".baton", "last_reply.md"),
		[]byte("Fixed the login check.\n=== FILE: app.go ===\nnew\n=== END FILE ===\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := RunResult{Cmd: "go test ./...", Exit: 1, Output: "--- FAIL: TestLogin\n", Time: time.Now().Format(time.RFC3339)}
	if err := writeJSON(filepath.Join(root, ".baton", "last_run.json"), run); err != nil {
		t.Fatal(err)
	}

	md := buildBack(root)
	for _, want := range []string{
		"Claude Code session at handoff: `sess-1`",
		"## Open at handoff\n\n- finish login",
		"- [x] finish login\n- [ ] write docs",
		"(1 apply run(s))",
		"- modified: `app.go`",
		"## Last notes from the fallback AI\n\nFixed the login check.",
		"`go test ./...` FAILED with exit 1",
		"--- FAIL: TestLogin",
		"3. Then continue with: **write docs**",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("BACK.md is missing %q\n---\n%s", want, md)
		}
	}
	for _, unwanted := range []string{"before.go", "## Git", "=== FILE"} {
		if strings.Contains(md, unwanted) {
			t.Errorf("BACK.md should not contain %q\n---\n%s", unwanted, md)
		}
	}
}

func TestBuildBackSkipsOldRunAndReply(t *testing.T) {
	root := newRoot(t, nil)
	if err := os.MkdirAll(filepath.Join(root, ".baton"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	reply := filepath.Join(root, ".baton", "last_reply.md")
	if err := os.WriteFile(reply, []byte("old notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(reply, old, old); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(root, ".baton", "last_run.json"),
		RunResult{Cmd: "make", Exit: 2, Time: old.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	st := State{Generated: time.Now().Add(-time.Hour).Format(time.RFC3339)}
	if err := writeJSON(filepath.Join(root, ".baton", "state.json"), st); err != nil {
		t.Fatal(err)
	}

	md := buildBack(root)
	if strings.Contains(md, "old notes") || strings.Contains(md, "Last check run") {
		t.Errorf("output from before the handoff leaked into BACK.md:\n%s", md)
	}
	if !strings.Contains(md, "3. Then continue the original task.") {
		t.Errorf("missing default next step:\n%s", md)
	}
}

func TestBuildBackNoState(t *testing.T) {
	root := newRoot(t, nil)
	md := buildBack(root)
	if !strings.Contains(md, "No handoff record") {
		t.Errorf("missing no-state note:\n%s", md)
	}
}

func TestBuildBackGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Keep the user's git config (signing, hooks, autocrlf) out of the test.
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(p, c string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, p), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	write(".gitignore", ".baton/\n")
	write("a.txt", "a\n")
	run("add", ".")
	run("commit", "-q", "-m", "before handoff")
	head := git(root, "rev-parse", "HEAD")

	st := State{Generated: time.Now().Add(-time.Minute).Format(time.RFC3339), GitHead: head, Branch: "main"}
	if err := os.MkdirAll(filepath.Join(root, ".baton"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(root, ".baton", "state.json"), st); err != nil {
		t.Fatal(err)
	}

	write("b.txt", "b\n")
	run("add", "b.txt")
	run("commit", "-q", "-m", "fallback added b")
	write("a.txt", "a changed\n")
	run("checkout", "-q", "-b", "fallback-work")

	md := buildBack(root)
	for _, want := range []string{
		"Branch changed: `main` at handoff, now `fallback-work`.",
		"fallback added b",
		"Changes since handoff commit `" + shortHash(head) + "`",
		"b.txt",
		"Uncommitted now:",
		" M a.txt",
		"git diff " + shortHash(head),
	} {
		if !strings.Contains(md, want) {
			t.Errorf("BACK.md is missing %q\n---\n%s", want, md)
		}
	}
	if strings.Contains(md, ".baton") && strings.Contains(md, "state.json") {
		t.Errorf(".baton files leaked into the git section:\n%s", md)
	}

	// A head that no longer exists (rebased away) falls back to time-based log.
	st.GitHead = strings.Repeat("0", 40)
	if err := writeJSON(filepath.Join(root, ".baton", "state.json"), st); err != nil {
		t.Fatal(err)
	}
	md = buildBack(root)
	if !strings.Contains(md, "fallback added b") || strings.Contains(md, "Changes since handoff commit") {
		t.Errorf("unexpected output for a missing head:\n%s", md)
	}
}

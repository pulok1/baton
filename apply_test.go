package main

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// newRoot creates a temporary project with the given files.
func newRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, c := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readFile(t *testing.T, root, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func changeFor(t *testing.T, res parsed, p string) change {
	t.Helper()
	for _, c := range res.Changes {
		if c.Path == p {
			return c
		}
	}
	t.Fatalf("no change for %s in %+v", p, res.Changes)
	return change{}
}

func TestCleanPath(t *testing.T) {
	ok := map[string]string{
		"main.go":           "main.go",
		"  src/app.go  ":    "src/app.go",
		"`src/app.go`":      "src/app.go",
		`"src/app.go"`:      "src/app.go",
		"./a/b/../c.go":     "a/c.go",
		"docs/.gitignore":   "docs/.gitignore",
		"a/.github/ci.yml":  "a/.github/ci.yml",
		"dir/sub/":          "dir/sub",
		"weird..name/x.txt": "weird..name/x.txt",
	}
	for in, want := range ok {
		got, err := cleanPath(in)
		if err != nil || got != want {
			t.Errorf("cleanPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"", ".", "..", "../x", "a/../../x", "/etc/passwd", "C:/Windows/x",
		"c:x", ".git/config", "sub/.git/hooks/pre-commit", ".baton/state.json", "a/.baton/x",
	}
	for _, in := range bad {
		if got, err := cleanPath(in); err == nil {
			t.Errorf("cleanPath(%q) = %q, want an error", in, got)
		}
	}
}

func TestStripFence(t *testing.T) {
	cases := []struct {
		in, want []string
	}{
		{[]string{"", "```go", "x", "```", ""}, []string{"x"}},
		{[]string{"```", "x", "y", "```"}, []string{"x", "y"}},
		{[]string{"x", "y"}, []string{"x", "y"}},
		{[]string{"```go", "x"}, []string{"```go", "x"}}, // unclosed fence is kept
		{[]string{"", " "}, nil},
	}
	for _, c := range cases {
		got := stripFence(c.in)
		if len(got) == 0 && len(c.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("stripFence(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestApplyEdits(t *testing.T) {
	src := "package main\n\nfunc a() {\n\treturn 1\n}\n\nfunc b() {\n\treturn 2\n}\n"
	cases := []struct {
		name    string
		edit    string
		want    string
		errPart string
	}{
		{
			name: "exact",
			edit: "<<<<<<< SEARCH\n\treturn 1\n=======\n\treturn 10\n>>>>>>> REPLACE",
			want: strings.Replace(src, "return 1", "return 10", 1),
		},
		{
			name: "whitespace tolerant",
			edit: "<<<<<<< SEARCH\n  return 2  \n=======\n\treturn 20\n>>>>>>> REPLACE",
			want: strings.Replace(src, "return 2", "return 20", 1),
		},
		{
			name: "two blocks in order",
			edit: "<<<<<<< SEARCH\n\treturn 1\n=======\n\treturn 10\n>>>>>>> REPLACE\n" +
				"<<<<<<< SEARCH\n\treturn 2\n=======\n\treturn 20\n>>>>>>> REPLACE",
			want: strings.Replace(strings.Replace(src, "return 1", "return 10", 1), "return 2", "return 20", 1),
		},
		{
			name: "delete lines",
			edit: "<<<<<<< SEARCH\n\nfunc b() {\n\treturn 2\n}\n=======\n>>>>>>> REPLACE",
			want: "package main\n\nfunc a() {\n\treturn 1\n}\n\n",
		},
		{
			name:    "ambiguous",
			edit:    "<<<<<<< SEARCH\n}\n=======\n};\n>>>>>>> REPLACE",
			want:    src,
			errPart: "matches 2 places",
		},
		{
			name:    "ambiguous after whitespace fallback",
			edit:    "<<<<<<< SEARCH\n  }  \n=======\n};\n>>>>>>> REPLACE",
			want:    src,
			errPart: "not found",
		},
		{
			name:    "not found",
			edit:    "<<<<<<< SEARCH\nreturn 3\n=======\nreturn 4\n>>>>>>> REPLACE",
			want:    src,
			errPart: "not found",
		},
		{
			name:    "empty search",
			edit:    "<<<<<<< SEARCH\n=======\nx\n>>>>>>> REPLACE",
			want:    src,
			errPart: "empty SEARCH",
		},
		{
			name:    "missing REPLACE marker",
			edit:    "<<<<<<< SEARCH\n\treturn 1\n=======\n\treturn 10",
			want:    src,
			errPart: "malformed",
		},
		{
			name:    "missing divider",
			edit:    "<<<<<<< SEARCH\n\treturn 1\n>>>>>>> REPLACE",
			want:    src,
			errPart: "malformed",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, errs := applyEdits(src, strings.Split(c.edit, "\n"))
			if c.errPart == "" {
				if len(errs) > 0 {
					t.Fatalf("unexpected errors: %q", errs)
				}
				if got != c.want {
					t.Fatalf("got\n%q\nwant\n%q", got, c.want)
				}
				return
			}
			if len(errs) == 0 || !strings.Contains(errs[0], c.errPart) {
				t.Fatalf("errors = %q, want one containing %q", errs, c.errPart)
			}
		})
	}
}

func TestFuzzyReplace(t *testing.T) {
	got, ok := fuzzyReplace("a\n  b\nc\n", []string{"b"}, []string{"B1", "B2"})
	if !ok || got != "a\nB1\nB2\nc\n" {
		t.Errorf("fuzzyReplace = %q, %v", got, ok)
	}
	if _, ok := fuzzyReplace("x\ny\n", []string{"z"}, nil); ok {
		t.Error("expected no match")
	}
	if _, ok := fuzzyReplace(" x\nx \n", []string{"x"}, nil); ok {
		t.Error("expected ambiguous match to fail")
	}
	// CRLF content still matches because lines are trimmed.
	if got, ok := fuzzyReplace("a\r\nb\r\n", []string{"a"}, []string{"A"}); !ok || got != "A\nb\r\n" {
		t.Errorf("CRLF fuzzyReplace = %q, %v", got, ok)
	}
}

func TestParseReplyFileBlocks(t *testing.T) {
	root := newRoot(t, map[string]string{"keep.go": "same\n", "old.go": "old\n"})
	reply := strings.Join([]string{
		"Here is the change.",
		"=== FILE: new/app.go ===",
		"```go",
		"package app",
		"```",
		"=== END FILE ===",
		"**=== FILE: old.go ===**",
		"new",
		"=== END FILE ===",
		"=== FILE: keep.go ===",
		"same",
		"=== END FILE ===",
		"=== RUN: go test ./... ===",
		"=== DONE ===",
	}, "\n")
	res := parseReply(root, reply)
	if len(res.Errors) > 0 {
		t.Fatalf("errors: %q", res.Errors)
	}
	if len(res.Changes) != 2 {
		t.Fatalf("want 2 changes (keep.go is a no-op), got %+v", res.Changes)
	}
	c := changeFor(t, res, "new/app.go")
	if c.Kind != "write" || c.Existed || c.Content != "package app\n" {
		t.Errorf("new/app.go change = %+v", c)
	}
	c = changeFor(t, res, "old.go")
	if !c.Existed || c.Old != "old\n" || c.Content != "new\n" {
		t.Errorf("old.go change = %+v", c)
	}
	if !reflect.DeepEqual(res.Runs, []string{"go test ./..."}) {
		t.Errorf("Runs = %q", res.Runs)
	}
	if !res.Done {
		t.Error("Done not set")
	}
	if res.Notes != "Here is the change." {
		t.Errorf("Notes = %q", res.Notes)
	}
	// Changes are sorted by path for a stable plan.
	if res.Changes[0].Path != "new/app.go" || res.Changes[1].Path != "old.go" {
		t.Errorf("changes not sorted: %+v", res.Changes)
	}
}

func TestParseReplyCRLF(t *testing.T) {
	root := newRoot(t, nil)
	reply := "=== FILE: a.txt ===\r\nhello\r\n=== END FILE ===\r\n"
	res := parseReply(root, reply)
	if len(res.Errors) > 0 || len(res.Changes) != 1 || res.Changes[0].Content != "hello\n" {
		t.Fatalf("got %+v", res)
	}
}

func TestParseReplyEditBlocks(t *testing.T) {
	root := newRoot(t, map[string]string{"main.go": "a\nb\nc\n"})
	reply := strings.Join([]string{
		"=== EDIT: main.go ===",
		"<<<<<<< SEARCH",
		"b",
		"=======",
		"B",
		">>>>>>> REPLACE",
		"=== END EDIT ===",
		"**=== EDIT: main.go ===**",
		"```",
		"<<<<<<< SEARCH",
		"c",
		"=======",
		"C",
		">>>>>>> REPLACE",
		"```",
		"=== END EDIT ===",
	}, "\n")
	res := parseReply(root, reply)
	if len(res.Errors) > 0 {
		t.Fatalf("errors: %q", res.Errors)
	}
	if c := changeFor(t, res, "main.go"); c.Content != "a\nB\nC\n" || c.Old != "a\nb\nc\n" {
		t.Errorf("main.go change = %+v", c)
	}
}

func TestParseReplyEditAfterFile(t *testing.T) {
	root := newRoot(t, nil)
	reply := strings.Join([]string{
		"=== FILE: x.go ===",
		"one",
		"two",
		"=== END FILE ===",
		"=== EDIT: x.go ===",
		"<<<<<<< SEARCH",
		"two",
		"=======",
		"2",
		">>>>>>> REPLACE",
		"=== END EDIT ===",
	}, "\n")
	res := parseReply(root, reply)
	if len(res.Errors) > 0 {
		t.Fatalf("errors: %q", res.Errors)
	}
	if c := changeFor(t, res, "x.go"); c.Content != "one\n2\n" || c.Existed {
		t.Errorf("x.go change = %+v", c)
	}
}

func TestParseReplyDelete(t *testing.T) {
	root := newRoot(t, map[string]string{"gone.go": "bye\n"})
	res := parseReply(root, "=== DELETE: gone.go ===\n=== DELETE: never-existed.go ===\n")
	if len(res.Errors) > 0 {
		t.Fatalf("errors: %q", res.Errors)
	}
	if len(res.Changes) != 1 {
		t.Fatalf("want only the existing file deleted, got %+v", res.Changes)
	}
	if c := res.Changes[0]; c.Path != "gone.go" || c.Kind != "delete" || c.Old != "bye\n" {
		t.Errorf("change = %+v", c)
	}
}

func TestParseReplyErrors(t *testing.T) {
	root := newRoot(t, map[string]string{"main.go": "a\n"})
	cases := []struct {
		name, reply, errPart string
	}{
		{"path traversal", "=== FILE: ../evil.go ===\nx\n=== END FILE ===", "unsafe path"},
		{"absolute path", "=== FILE: /etc/passwd ===\nx\n=== END FILE ===", "unsafe path"},
		{"git dir", "=== FILE: .git/config ===\nx\n=== END FILE ===", "refusing"},
		{"baton dir", "=== DELETE: .baton/state.json ===", "refusing"},
		{"cut off file", "=== FILE: a.go ===\npackage a\n", "no END FILE"},
		{"edit missing file", "=== EDIT: nope.go ===\n<<<<<<< SEARCH\na\n=======\nb\n>>>>>>> REPLACE\n=== END EDIT ===", "does not exist"},
		{"edit no match", "=== EDIT: main.go ===\n<<<<<<< SEARCH\nzzz\n=======\nb\n>>>>>>> REPLACE\n=== END EDIT ===", "not found"},
		{"edit cut off", "=== EDIT: main.go ===\n<<<<<<< SEARCH\na\n=======\nb\n", "no END EDIT"},
		{"edit complete pair but no end marker", "=== EDIT: main.go ===\n<<<<<<< SEARCH\na\n=======\nb\n>>>>>>> REPLACE\n", "no END EDIT"},
		{"malformed pair", "=== EDIT: main.go ===\n<<<<<<< SEARCH\na\n=======\nb\n=== END EDIT ===", "malformed"},
		{"unsafe edit", "=== EDIT: ../main.go ===\n<<<<<<< SEARCH\na\n=======\nb\n>>>>>>> REPLACE\n=== END EDIT ===", "unsafe path"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := parseReply(root, c.reply)
			if len(res.Errors) == 0 || !strings.Contains(res.Errors[0], c.errPart) {
				t.Fatalf("errors = %q, want one containing %q", res.Errors, c.errPart)
			}
			for _, ch := range res.Changes {
				if strings.Contains(ch.Path, "..") || strings.HasPrefix(ch.Path, ".git") || strings.HasPrefix(ch.Path, ".baton") {
					t.Errorf("unsafe change planned: %+v", ch)
				}
			}
		})
	}
}

func TestParseReplyCutOffEditPlansNothing(t *testing.T) {
	root := newRoot(t, map[string]string{"main.go": "a\nb\n"})
	reply := strings.Join([]string{
		"=== EDIT: main.go ===",
		"<<<<<<< SEARCH",
		"a",
		"=======",
		"A",
		">>>>>>> REPLACE",
		"<<<<<<< SEARCH",
		"b",
	}, "\n")
	res := parseReply(root, reply)
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "EDIT main.go has no END EDIT marker") {
		t.Fatalf("errors = %q", res.Errors)
	}
	if len(res.Changes) != 0 {
		t.Errorf("cut-off EDIT planned changes: %+v", res.Changes)
	}
}

func TestParseReplyFailedEditKeepsOtherChanges(t *testing.T) {
	// parseReply reports errors but still returns the valid changes;
	// applyReply decides (via --force) whether to write them.
	root := newRoot(t, map[string]string{"main.go": "a\n"})
	reply := "=== FILE: ok.go ===\nok\n=== END FILE ===\n" +
		"=== EDIT: main.go ===\n<<<<<<< SEARCH\nzzz\n=======\nb\n>>>>>>> REPLACE\n=== END EDIT ==="
	res := parseReply(root, reply)
	if len(res.Errors) != 1 {
		t.Fatalf("errors = %q", res.Errors)
	}
	if len(res.Changes) != 1 || res.Changes[0].Path != "ok.go" {
		t.Errorf("changes = %+v", res.Changes)
	}
}

func TestApplyReplyAllOrNothing(t *testing.T) {
	root := newRoot(t, map[string]string{"main.go": "a\n"})
	reply := "=== FILE: ok.go ===\nok\n=== END FILE ===\n" +
		"=== EDIT: main.go ===\n<<<<<<< SEARCH\nzzz\n=======\nb\n>>>>>>> REPLACE\n=== END EDIT ==="

	_, applied := applyReply(root, reply, true, false, false)
	if applied {
		t.Fatal("reply with errors was applied without --force")
	}
	if _, err := os.Stat(filepath.Join(root, "ok.go")); !os.IsNotExist(err) {
		t.Fatal("ok.go was written although another block failed")
	}

	_, applied = applyReply(root, reply, true, false, true)
	if !applied {
		t.Fatal("--force did not apply the valid blocks")
	}
	if got := readFile(t, root, "ok.go"); got != "ok\n" {
		t.Errorf("ok.go = %q", got)
	}
	if got := readFile(t, root, "main.go"); got != "a\n" {
		t.Errorf("main.go changed: %q", got)
	}
}

func TestApplyReplyDryRun(t *testing.T) {
	root := newRoot(t, nil)
	_, applied := applyReply(root, "=== FILE: a.go ===\nx\n=== END FILE ===", true, true, false)
	if applied {
		t.Fatal("dry run applied changes")
	}
	if _, err := os.Stat(filepath.Join(root, "a.go")); !os.IsNotExist(err) {
		t.Fatal("dry run wrote a file")
	}
	if readFile(t, root, ".baton/last_reply.md") == "" {
		t.Error("last reply was not saved")
	}
}

func TestCommitAndUndo(t *testing.T) {
	root := newRoot(t, map[string]string{"mod.go": "old\n", "del.go": "remove me\n"})
	res := parseReply(root, strings.Join([]string{
		"=== FILE: mod.go ===", "new", "=== END FILE ===",
		"=== FILE: dir/added.go ===", "added", "=== END FILE ===",
		"=== DELETE: del.go ===",
	}, "\n"))
	if len(res.Errors) > 0 {
		t.Fatalf("errors: %q", res.Errors)
	}
	bdir, err := commit(root, res.Changes)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if got := readFile(t, root, "mod.go"); got != "new\n" {
		t.Errorf("mod.go = %q", got)
	}
	if got := readFile(t, root, "dir/added.go"); got != "added\n" {
		t.Errorf("dir/added.go = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "del.go")); !os.IsNotExist(err) {
		t.Error("del.go still exists")
	}
	if got := readFile(t, bdir, "files/mod.go"); got != "old\n" {
		t.Errorf("backup of mod.go = %q", got)
	}

	// cmdUndo works on the current project; outside a git repo that is the cwd.
	chdirProject(t, root)
	cmdUndo(nil)

	if got := readFile(t, root, "mod.go"); got != "old\n" {
		t.Errorf("after undo mod.go = %q", got)
	}
	if got := readFile(t, root, "del.go"); got != "remove me\n" {
		t.Errorf("after undo del.go = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "dir", "added.go")); !os.IsNotExist(err) {
		t.Error("added file survived undo")
	}
	if _, err := os.Stat(bdir); !os.IsNotExist(err) {
		t.Error("backup dir was not removed after undo")
	}
}

func TestCountLines(t *testing.T) {
	cases := map[string]int{"": 0, "a": 1, "a\n": 1, "a\nb": 2, "a\nb\n": 2, "\n": 1}
	for in, want := range cases {
		if got := countLines(in); got != want {
			t.Errorf("countLines(%q) = %d, want %d", in, got, want)
		}
	}
}

// chdirProject makes root the current project for commands like cmdUndo.
func chdirProject(t *testing.T, root string) {
	t.Helper()
	t.Chdir(root)
	if !samePath(projectRoot(), root) {
		t.Skipf("project root resolves to %q (inside a git repo?)", projectRoot())
	}
}

func TestUndoRestoresFileModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no exec bits; Go only maps the read-only flag")
	}
	root := newRoot(t, map[string]string{"build.sh": "echo old\n", "deploy.sh": "echo deploy\n"})
	if err := os.Chmod(filepath.Join(root, "build.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "deploy.sh"), 0o750); err != nil {
		t.Fatal(err)
	}
	res := parseReply(root, "=== FILE: build.sh ===\necho new\n=== END FILE ===\n=== DELETE: deploy.sh ===\n")
	if len(res.Errors) > 0 {
		t.Fatalf("errors: %q", res.Errors)
	}
	if _, err := commit(root, res.Changes); err != nil {
		t.Fatal(err)
	}
	// Something else changes the mode after apply; undo must put it back.
	if err := os.Chmod(filepath.Join(root, "build.sh"), 0o600); err != nil {
		t.Fatal(err)
	}

	chdirProject(t, root)
	cmdUndo(nil)

	for p, want := range map[string]os.FileMode{"build.sh": 0o755, "deploy.sh": 0o750} {
		st, err := os.Stat(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", p, got, want)
		}
	}
	if got := readFile(t, root, "build.sh"); got != "echo old\n" {
		t.Errorf("build.sh = %q", got)
	}
}

func TestUndoOldManifestWithoutModes(t *testing.T) {
	root := newRoot(t, map[string]string{
		"a.txt":     "changed\n",
		"added.txt": "new\n",
		".baton/backups/20260101-000000.000/files/a.txt": "original\n",
	})
	// Manifest as written by versions before modes were stored.
	manifestPath := filepath.Join(root, ".baton", "backups", "20260101-000000.000", "manifest.json")
	old := `{"time":"20260101-000000.000","files":{"a.txt":true,"added.txt":false}}`
	if err := os.WriteFile(manifestPath, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}

	chdirProject(t, root)
	cmdUndo(nil)

	if got := readFile(t, root, "a.txt"); got != "original\n" {
		t.Errorf("a.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "added.txt")); !os.IsNotExist(err) {
		t.Error("added.txt survived undo")
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(root, "a.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Mode().Perm(); got != 0o644 {
			t.Errorf("a.txt mode = %o, want 644", got)
		}
	}
}

func TestCommitRecordsModes(t *testing.T) {
	root := newRoot(t, map[string]string{"x.txt": "old\n"})
	res := parseReply(root, "=== FILE: x.txt ===\nnew\n=== END FILE ===\n=== FILE: y.txt ===\ny\n=== END FILE ===\n")
	bdir, err := commit(root, res.Changes)
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	if err := readJSON(filepath.Join(bdir, "manifest.json"), &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Modes["x.txt"]; !ok {
		t.Errorf("no mode stored for existing file x.txt: %+v", m.Modes)
	}
	if _, ok := m.Modes["y.txt"]; ok {
		t.Errorf("mode stored for new file y.txt: %+v", m.Modes)
	}
}

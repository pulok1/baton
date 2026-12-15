package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type change struct {
	Path    string
	Kind    string // write | delete
	Content string
	Old     string
	Existed bool
}

type parsed struct {
	Changes []change
	Runs    []string
	Done    bool
	Notes   string
	Errors  []string
}

var (
	reFile   = regexp.MustCompile(`^\s*(?:\*\*)?===\s*FILE:\s*(.+?)\s*===(?:\*\*)?\s*$`)
	reEdit   = regexp.MustCompile(`^\s*(?:\*\*)?===\s*EDIT:\s*(.+?)\s*===(?:\*\*)?\s*$`)
	reDelete = regexp.MustCompile(`^\s*(?:\*\*)?===\s*DELETE:\s*(.+?)\s*===(?:\*\*)?\s*$`)
	reRun    = regexp.MustCompile(`^\s*===\s*RUN:\s*(.+?)\s*===\s*$`)
	reDone   = regexp.MustCompile(`^\s*===\s*DONE\s*===\s*$`)
	reEndF   = regexp.MustCompile(`^\s*===\s*END FILE\s*===\s*$`)
	reEndE   = regexp.MustCompile(`^\s*===\s*END EDIT\s*===\s*$`)
)

// cleanPath rejects anything that could escape the project or touch internals.
func cleanPath(p string) (string, error) {
	p = strings.Trim(strings.TrimSpace(p), "`\"'")
	p = filepath.ToSlash(filepath.Clean(p))
	if p == "." || p == "" || filepath.IsAbs(p) || strings.HasPrefix(p, "/") ||
		p == ".." || strings.HasPrefix(p, "../") || strings.Contains(p, ":") {
		return "", fmt.Errorf("unsafe path %q", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".git" || seg == ".baton" {
			return "", fmt.Errorf("refusing to write inside %s: %q", seg, p)
		}
	}
	return p, nil
}

// stripFence removes a markdown fence the AI may have wrapped around content.
func stripFence(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) >= 2 && strings.HasPrefix(strings.TrimSpace(lines[0]), "```") &&
		strings.TrimSpace(lines[len(lines)-1]) == "```" {
		return lines[1 : len(lines)-1]
	}
	return lines
}

func parseReply(root, reply string) parsed {
	var res parsed
	lines := strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n")
	var notes []string
	pending := map[string]string{} // path -> working content for chained edits

	current := func(p string) (string, bool) {
		if c, ok := pending[p]; ok {
			return c, true
		}
		b, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			return "", false
		}
		return string(b), true
	}

	for i := 0; i < len(lines); i++ {
		l := lines[i]
		switch {
		case reFile.MatchString(l):
			p, err := cleanPath(reFile.FindStringSubmatch(l)[1])
			j := i + 1
			for j < len(lines) && !reEndF.MatchString(lines[j]) {
				j++
			}
			if j >= len(lines) {
				res.Errors = append(res.Errors, fmt.Sprintf("FILE %s has no END FILE marker (reply cut off?)", p))
				i = j
				continue
			}
			if err != nil {
				res.Errors = append(res.Errors, err.Error())
			} else {
				body := strings.Join(stripFence(lines[i+1:j]), "\n") + "\n"
				pending[p] = body
			}
			i = j
		case reEdit.MatchString(l):
			p, err := cleanPath(reEdit.FindStringSubmatch(l)[1])
			j := i + 1
			for j < len(lines) && !reEndE.MatchString(lines[j]) {
				j++
			}
			if j >= len(lines) {
				// Without the end marker the reply may have been cut off between
				// two SEARCH/REPLACE pairs, so apply none of them.
				res.Errors = append(res.Errors, fmt.Sprintf("EDIT %s has no END EDIT marker (reply cut off?)",
					strings.TrimSpace(reEdit.FindStringSubmatch(l)[1])))
				i = j
				continue
			}
			if err != nil {
				res.Errors = append(res.Errors, err.Error())
				i = j
				continue
			}
			cur, ok := current(p)
			if !ok {
				res.Errors = append(res.Errors, fmt.Sprintf("EDIT %s: file does not exist", p))
				i = j
				continue
			}
			updated, errs := applyEdits(cur, stripFence(lines[i+1:j]))
			for _, e := range errs {
				res.Errors = append(res.Errors, fmt.Sprintf("EDIT %s: %s", p, e))
			}
			if len(errs) == 0 {
				pending[p] = updated
			}
			i = j
		case reDelete.MatchString(l):
			p, err := cleanPath(reDelete.FindStringSubmatch(l)[1])
			if err != nil {
				res.Errors = append(res.Errors, err.Error())
				continue
			}
			pending[p] = "\x00DELETE"
		case reRun.MatchString(l):
			res.Runs = append(res.Runs, reRun.FindStringSubmatch(l)[1])
		case reDone.MatchString(l):
			res.Done = true
		default:
			notes = append(notes, l)
		}
	}

	paths := make([]string, 0, len(pending))
	for p := range pending {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		old, existed := "", false
		if b, err := os.ReadFile(filepath.Join(root, p)); err == nil {
			old, existed = string(b), true
		}
		if pending[p] == "\x00DELETE" {
			if existed {
				res.Changes = append(res.Changes, change{Path: p, Kind: "delete", Old: old, Existed: true})
			}
			continue
		}
		if existed && old == pending[p] {
			continue // no-op
		}
		res.Changes = append(res.Changes, change{Path: p, Kind: "write", Content: pending[p], Old: old, Existed: existed})
	}
	res.Notes = strings.TrimSpace(strings.Join(notes, "\n"))
	return res
}

// applyEdits runs SEARCH/REPLACE pairs against content.
func applyEdits(content string, lines []string) (string, []string) {
	var errs []string
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(strings.TrimSpace(lines[i]), "<<<<<<< SEARCH") {
			continue
		}
		var search, replace []string
		j := i + 1
		for j < len(lines) && strings.TrimSpace(lines[j]) != "=======" {
			search = append(search, lines[j])
			j++
		}
		k := j + 1
		for k < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[k]), ">>>>>>> REPLACE") {
			replace = append(replace, lines[k])
			k++
		}
		if j >= len(lines) || k >= len(lines) {
			errs = append(errs, "malformed SEARCH/REPLACE block")
			break
		}
		s, r := strings.Join(search, "\n"), strings.Join(replace, "\n")
		switch n := strings.Count(content, s); {
		case s == "":
			errs = append(errs, "empty SEARCH text")
		case n == 1:
			content = strings.Replace(content, s, r, 1)
		case n > 1:
			errs = append(errs, fmt.Sprintf("SEARCH text matches %d places; needs to be unique:\n%s", n, truncate(s, 300)))
		default:
			if nc, ok := fuzzyReplace(content, search, replace); ok {
				content = nc
			} else {
				errs = append(errs, "SEARCH text not found:\n"+truncate(s, 300))
			}
		}
		i = k
	}
	return content, errs
}

// fuzzyReplace matches line-by-line ignoring leading/trailing whitespace.
func fuzzyReplace(content string, search, replace []string) (string, bool) {
	cl := strings.Split(content, "\n")
	norm := func(s string) string { return strings.TrimSpace(s) }
	hit := -1
	for i := 0; i+len(search) <= len(cl); i++ {
		ok := true
		for k := range search {
			if norm(cl[i+k]) != norm(search[k]) {
				ok = false
				break
			}
		}
		if ok {
			if hit >= 0 {
				return "", false // ambiguous
			}
			hit = i
		}
	}
	if hit < 0 {
		return "", false
	}
	out := append([]string{}, cl[:hit]...)
	out = append(out, replace...)
	out = append(out, cl[hit+len(search):]...)
	return strings.Join(out, "\n"), true
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(strings.TrimRight(s, "\n"), "\n") + 1
}

type manifest struct {
	Time  string          `json:"time"`
	Files map[string]bool `json:"files"` // path -> existed before
	// Modes holds the permission bits of files that existed before.
	// Backups made by older versions have no modes; undo then uses 0644.
	Modes map[string]os.FileMode `json:"modes,omitempty"`
}

// commit writes changes after backing up originals; returns backup dir.
func commit(root string, changes []change) (string, error) {
	stamp := time.Now().Format("20060102-150405.000")
	bdir := filepath.Join(batonDir(root), "backups", stamp)
	if err := os.MkdirAll(bdir, 0o755); err != nil {
		return "", err
	}
	m := manifest{Time: stamp, Files: map[string]bool{}, Modes: map[string]os.FileMode{}}
	for _, c := range changes {
		m.Files[c.Path] = c.Existed
		if c.Existed {
			if st, err := os.Stat(filepath.Join(root, c.Path)); err == nil {
				m.Modes[c.Path] = st.Mode().Perm()
			}
			dst := filepath.Join(bdir, "files", c.Path)
			os.MkdirAll(filepath.Dir(dst), 0o755)
			if err := os.WriteFile(dst, []byte(c.Old), 0o644); err != nil {
				return "", err
			}
		}
	}
	if err := writeJSON(filepath.Join(bdir, "manifest.json"), m); err != nil {
		return "", err
	}
	for _, c := range changes {
		full := filepath.Join(root, c.Path)
		if c.Kind == "delete" {
			if err := os.Remove(full); err != nil {
				return bdir, err
			}
			continue
		}
		mode := os.FileMode(0o644)
		if st, err := os.Stat(full); err == nil {
			mode = st.Mode().Perm()
		}
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(c.Content), mode); err != nil {
			return bdir, err
		}
	}
	return bdir, nil
}

func printPlan(res parsed) {
	for _, c := range res.Changes {
		switch {
		case c.Kind == "delete":
			fmt.Fprintf(os.Stderr, "  D %s\n", c.Path)
		case !c.Existed:
			fmt.Fprintf(os.Stderr, "  A %s (%d lines)\n", c.Path, countLines(c.Content))
		default:
			fmt.Fprintf(os.Stderr, "  M %s (%d → %d lines)\n", c.Path, countLines(c.Old), countLines(c.Content))
		}
	}
}

func readReply(clip bool, args []string) string {
	switch {
	case clip:
		s, err := readClipboard()
		if err != nil {
			die("%v", err)
		}
		return s
	case len(args) > 0 && args[0] != "-":
		b, err := os.ReadFile(args[0])
		if err != nil {
			die("%v", err)
		}
		return string(b)
	default:
		if st, _ := os.Stdin.Stat(); st.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprintln(os.Stderr, "paste the AI reply, then press Ctrl-D (Ctrl-Z Enter on Windows):")
		}
		b, _ := io.ReadAll(os.Stdin)
		return string(b)
	}
}

// applyReply is shared by `apply` and `auto`.
func applyReply(root, reply string, yes, dry, force bool) (parsed, bool) {
	os.WriteFile(filepath.Join(ensureBatonDir(root), "last_reply.md"), []byte(reply), 0o644)
	res := parseReply(root, reply)
	if res.Notes != "" {
		fmt.Fprintln(os.Stderr, "── AI notes ──\n"+truncate(res.Notes, 1500))
	}
	for _, e := range res.Errors {
		fmt.Fprintln(os.Stderr, "✖ "+e)
	}
	if len(res.Changes) == 0 {
		fmt.Fprintln(os.Stderr, "no file changes in reply")
	} else {
		fmt.Fprintln(os.Stderr, "── changes ──")
		printPlan(res)
	}
	for _, r := range res.Runs {
		fmt.Fprintf(os.Stderr, "→ AI suggests running: %s   (baton run %s)\n", r, r)
	}
	if len(res.Changes) == 0 || dry {
		return res, false
	}
	if len(res.Errors) > 0 && !force {
		fmt.Fprintln(os.Stderr, "nothing applied because of the errors above. Ask the AI to fix them (`baton fixprompt`), or use --force to apply the rest.")
		return res, false
	}
	if !yes && !ask("apply these changes?") {
		fmt.Fprintln(os.Stderr, "cancelled")
		return res, false
	}
	bdir, err := commit(root, res.Changes)
	if err != nil {
		die("apply failed: %v (backup at %s; run `baton undo`)", err, bdir)
	}
	fmt.Fprintf(os.Stderr, "✔ applied %d change(s). undo with: baton undo\n", len(res.Changes))
	return res, true
}

func cmdApply(args []string) {
	fs := newFlags("apply")
	clip := fs.Bool("clip", false, "read the reply from the clipboard")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	dry := fs.Bool("dry-run", false, "show what would change, write nothing")
	force := fs.Bool("force", false, "apply valid blocks even if some failed")
	fs.Parse(args)
	root := projectRoot()
	reply := readReply(*clip, fs.Args())
	if strings.TrimSpace(reply) == "" {
		die("empty reply")
	}
	res, applied := applyReply(root, reply, *yes, *dry, *force)
	if !applied && len(res.Errors) > 0 {
		os.Exit(1)
	}
}

// cmdFixPrompt builds a follow-up message when blocks failed to apply.
func cmdFixPrompt(args []string) {
	root := projectRoot()
	reply := readText(filepath.Join(batonDir(root), "last_reply.md"))
	if reply == "" {
		die("no last reply")
	}
	res := parseReply(root, reply)
	if len(res.Errors) == 0 {
		fmt.Fprintln(os.Stderr, "last reply had no errors")
		return
	}
	msg := "Some of your blocks could not be applied:\n\n- " + strings.Join(res.Errors, "\n- ") +
		"\n\nPlease resend ONLY the failed changes using the same protocol. For EDIT failures, prefer sending the whole file in a FILE block."
	if copyToClipboard(msg) {
		fmt.Fprintln(os.Stderr, "✔ fix request copied to clipboard")
	}
	fmt.Println(msg)
}

func cmdUndo(args []string) {
	root := projectRoot()
	dirs, _ := filepath.Glob(filepath.Join(batonDir(root), "backups", "*"))
	if len(dirs) == 0 {
		die("nothing to undo")
	}
	sort.Strings(dirs)
	last := dirs[len(dirs)-1]
	var m manifest
	if err := readJSON(filepath.Join(last, "manifest.json"), &m); err != nil {
		die("bad backup %s: %v", last, err)
	}
	for p, existed := range m.Files {
		full := filepath.Join(root, p)
		if existed {
			b, err := os.ReadFile(filepath.Join(last, "files", p))
			if err != nil {
				die("missing backup for %s", p)
			}
			mode, ok := m.Modes[p]
			if !ok {
				mode = 0o644
			}
			os.MkdirAll(filepath.Dir(full), 0o755)
			// WriteFile only applies mode when it creates the file, so set it
			// explicitly for files that still exist.
			if err := os.WriteFile(full, b, mode); err != nil {
				die("restoring %s: %v (backup kept at %s)", p, err, last)
			}
			if err := os.Chmod(full, mode); err != nil {
				die("restoring mode of %s: %v (backup kept at %s)", p, err, last)
			}
		} else {
			os.Remove(full)
		}
		fmt.Fprintf(os.Stderr, "  restored %s\n", p)
	}
	os.RemoveAll(last)
	fmt.Fprintf(os.Stderr, "✔ undid changes from %s\n", m.Time)
}

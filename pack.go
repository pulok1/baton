package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const protocol = `You are acting as a coding agent on my local project. I cannot run tools for you,
but a program will apply your reply to my files automatically, so follow this
OUTPUT PROTOCOL exactly. Do not wrap the markers in markdown code fences.

To create or fully replace a file (preferred for small/medium files):
=== FILE: relative/path/to/file.ext ===
<entire new file content>
=== END FILE ===

To change part of a large file, use one or more SEARCH/REPLACE pairs. The SEARCH
text must match the current file exactly (copy it from what I sent), and be
long enough to be unique:
=== EDIT: relative/path/to/file.ext ===
<<<<<<< SEARCH
<exact existing lines>
=======
<replacement lines>
>>>>>>> REPLACE
=== END EDIT ===

To delete a file:
=== DELETE: relative/path/to/file.ext ===

To suggest a command I should run (I will run it and send you the output):
=== RUN: go test ./... ===

When the whole task is finished and nothing is left to change, end with:
=== DONE ===

Rules: paths are relative to the project root; never omit code with "..." or
"rest unchanged" inside a FILE block; keep explanations short and outside the blocks.`

type packOpts struct {
	Task    string
	Files   []string
	Budget  int
	NoHand  bool
	Cmd     string
	WithRun bool
}

// buildPack assembles a self-contained prompt for any chat AI.
func buildPack(root string, cfg Config, o packOpts) (string, []string) {
	var b strings.Builder
	b.WriteString(protocol + "\n\n")

	if instr := projectInstructions(root); instr != "" {
		b.WriteString("## PROJECT INSTRUCTIONS\n\n" + truncate(instr, 6000) + "\n\n")
	}
	if !o.NoHand {
		if h := readText(filepath.Join(batonDir(root), "HANDOFF.md")); h != "" {
			b.WriteString("## HANDOFF FROM PREVIOUS AGENT\n\n" + truncate(h, 9000) + "\n\n")
		}
	}
	if run, ok := lastRun(root); ok && (run.Exit != 0 || o.WithRun) {
		fmt.Fprintf(&b, "## OUTPUT OF LAST COMMAND (`%s`, exit code %d)\n\n```\n%s\n```\n\n", run.Cmd, run.Exit, tail(run.Output, 150))
	}

	tree := fileList(root)
	b.WriteString("## FILE TREE\n\n```\n" + truncate(strings.Join(tree, "\n"), 8000) + "\n```\n\n")

	files := o.Files
	if len(files) == 0 {
		files = defaultFiles(root)
	}
	budget := o.Budget
	if budget <= 0 {
		budget = cfg.Budget
	}
	var included, skipped []string
	b.WriteString("## CURRENT FILE CONTENTS\n\n")
	used := 0
	for _, f := range expandFiles(root, files) {
		data, err := os.ReadFile(filepath.Join(root, f))
		if err != nil || isBinary(data) {
			continue
		}
		if used+len(data) > budget {
			skipped = append(skipped, f)
			continue
		}
		used += len(data)
		included = append(included, f)
		fmt.Fprintf(&b, "----- %s -----\n```%s\n%s\n```\n\n", f, langOf(f), strings.TrimRight(string(data), "\n"))
	}
	if len(included) == 0 {
		b.WriteString("_(no files attached; ask me for the files you need with a short list of paths)_\n\n")
	}
	if len(skipped) > 0 {
		b.WriteString("Not attached (size budget): " + strings.Join(skipped, ", ") + ". Ask if you need them.\n\n")
	}

	b.WriteString("## TASK\n\n" + resolveTask(root, o) + "\n")
	return b.String(), included
}

func resolveTask(root string, o packOpts) string {
	task := strings.TrimSpace(o.Task)
	if o.Cmd != "" {
		body := readText(filepath.Join(root, ".claude", "commands", o.Cmd+".md"))
		if body == "" {
			die("no .claude/commands/%s.md", o.Cmd)
		}
		// drop YAML front matter
		if strings.HasPrefix(body, "---") {
			if i := strings.Index(body[3:], "\n---"); i >= 0 {
				body = body[3+i+4:]
			}
		}
		return strings.TrimSpace(strings.ReplaceAll(body, "$ARGUMENTS", task))
	}
	if task != "" {
		return task
	}
	if p := pendingTasks(root); len(p) > 0 {
		return p[0]
	}
	var st State
	if readJSON(filepath.Join(batonDir(root), "state.json"), &st) == nil && len(st.Pending) > 0 {
		return "Continue the pending work from the HANDOFF. Next item: " + st.Pending[0]
	}
	return "Continue the unfinished work described in the HANDOFF. Do the next concrete step."
}

func projectInstructions(root string) string {
	for _, n := range []string{"CLAUDE.md", "AGENTS.md", "GEMINI.md"} {
		if t := readText(filepath.Join(root, n)); t != "" {
			return t
		}
	}
	return ""
}

var skipDirs = map[string]bool{
	".git": true, ".baton": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, ".next": true, "target": true, "__pycache__": true, ".venv": true,
	".idea": true, ".vscode": true, ".dart_tool": true, "coverage": true,
}

// fileList prefers git's view (respects .gitignore), else walks the tree.
func fileList(root string) []string {
	if isGitRepo(root) {
		out := git(root, "ls-files", "--cached", "--others", "--exclude-standard")
		if out != "" {
			var res []string
			for _, l := range strings.Split(out, "\n") {
				if !strings.HasPrefix(l, ".baton/") {
					res = append(res, l)
				}
			}
			return res
		}
	}
	var res []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		res = append(res, relTo(root, p))
		if len(res) > 3000 {
			return fs.SkipAll
		}
		return nil
	})
	sort.Strings(res)
	return res
}

// defaultFiles: files changed in git + files the previous agent touched.
func defaultFiles(root string) []string {
	var files []string
	if isGitRepo(root) {
		for _, l := range strings.Split(git(root, "status", "--porcelain"), "\n") {
			if len(l) > 3 {
				p := strings.TrimSpace(l[3:])
				if i := strings.Index(p, " -> "); i >= 0 {
					p = p[i+4:]
				}
				files = uniqueAppend(files, strings.Trim(p, `"`))
			}
		}
	}
	var st State
	if readJSON(filepath.Join(batonDir(root), "state.json"), &st) == nil {
		for _, f := range st.TouchedFiles {
			files = uniqueAppend(files, f)
		}
	}
	return files
}

// expandFiles turns directories into their files and drops missing paths.
func expandFiles(root string, in []string) []string {
	var out []string
	for _, f := range in {
		f = filepath.ToSlash(strings.TrimSpace(f))
		if f == "" {
			continue
		}
		full := filepath.Join(root, f)
		st, err := os.Stat(full)
		if err != nil {
			continue
		}
		if !st.IsDir() {
			out = uniqueAppend(out, f)
			continue
		}
		filepath.WalkDir(full, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			if !d.IsDir() {
				out = uniqueAppend(out, relTo(root, p))
			}
			return nil
		})
	}
	return out
}

func langOf(f string) string {
	ext := strings.TrimPrefix(filepath.Ext(f), ".")
	switch ext {
	case "js", "mjs", "cjs":
		return "javascript"
	case "ts":
		return "typescript"
	case "py":
		return "python"
	case "yml":
		return "yaml"
	case "md":
		return "markdown"
	}
	return ext
}

// splitParts cuts a long prompt into chunks for chats with paste limits.
func splitParts(text string, size int) []string {
	if size <= 0 || len(text) <= size {
		return []string{text}
	}
	var chunks []string
	for len(text) > 0 {
		n := size
		if n >= len(text) {
			chunks = append(chunks, text)
			break
		}
		if i := strings.LastIndex(text[:n], "\n"); i > size/2 {
			n = i + 1
		}
		chunks = append(chunks, text[:n])
		text = text[n:]
	}
	total := len(chunks)
	for i := range chunks {
		head := fmt.Sprintf("[PART %d/%d]", i+1, total)
		if i < total-1 {
			head += " Do not answer yet. Reply only \"OK\" and wait for the next part.\n\n"
		} else {
			head += " This is the last part. Now do the TASK.\n\n"
		}
		chunks[i] = head + chunks[i]
	}
	return chunks
}

func cmdPack(args []string) {
	fs := newFlags("pack")
	task := fs.String("task", "", "what the AI should do (default: next pending item)")
	files := fs.String("files", "", "comma-separated files/dirs to attach (default: changed + touched files)")
	budget := fs.Int("budget", 0, "max characters of file content (default from config, 60000)")
	noHand := fs.Bool("no-handoff", false, "do not include HANDOFF.md")
	cmd := fs.String("cmd", "", "use a Claude custom command from .claude/commands/<name>.md")
	split := fs.Int("split", 0, "split into parts of N characters for chats with paste limits")
	withRun := fs.Bool("with-run", false, "include last command output even if it succeeded")
	noClip := fs.Bool("no-clip", false, "do not copy to clipboard")
	stdout := fs.Bool("stdout", false, "print the prompt to stdout")
	fs.Parse(args)

	root := projectRoot()
	cfg := loadConfig(root)
	var fl []string
	if *files != "" {
		fl = strings.Split(*files, ",")
	}
	prompt, included := buildPack(root, cfg, packOpts{Task: *task, Files: fl, Budget: *budget, NoHand: *noHand, Cmd: *cmd, WithRun: *withRun})
	d := ensureBatonDir(root)
	parts := splitParts(prompt, *split)
	for i, p := range parts {
		name := "prompt.md"
		if len(parts) > 1 {
			name = fmt.Sprintf("prompt.part%d.md", i+1)
		}
		os.WriteFile(filepath.Join(d, name), []byte(p), 0o644)
	}
	if *stdout {
		fmt.Println(prompt)
	}
	fmt.Fprintf(os.Stderr, "✔ prompt ready: %d chars, %d file(s) attached\n", len(prompt), len(included))
	if len(parts) > 1 {
		fmt.Fprintf(os.Stderr, "  split into %d parts: .baton/prompt.part1.md … part%d.md (paste in order)\n", len(parts), len(parts))
		if !*noClip && copyToClipboard(parts[0]) {
			fmt.Fprintln(os.Stderr, "  part 1 copied to clipboard")
		}
	} else if !*noClip && copyToClipboard(prompt) {
		fmt.Fprintln(os.Stderr, "  copied to clipboard → paste into ChatGPT / Claude / Gemini / Grok")
	} else {
		fmt.Fprintln(os.Stderr, "  saved at .baton/prompt.md → open it and paste into the chat")
	}
	fmt.Fprintln(os.Stderr, "  then copy the AI's full reply and run: baton apply --clip")
}

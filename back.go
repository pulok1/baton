package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Reverse handoff: when Claude Code is available again, summarize what was
// done with baton (and by hand) since the last handoff, so Claude can review
// it and pick the work back up.

const backupStamp = "20060102-150405.000"

// appliedChange is the net effect of baton applies on one file since handoff.
type appliedChange struct {
	Path   string
	Status string // added | modified | deleted
}

// backupsSince returns backup dirs created at or after since, oldest first.
// Undone applies have no backup dir left, so they are not counted.
func backupsSince(root string, since time.Time) []string {
	dirs, _ := filepath.Glob(filepath.Join(batonDir(root), "backups", "*"))
	sort.Strings(dirs)
	var out []string
	for _, d := range dirs {
		t, err := time.ParseInLocation(backupStamp, filepath.Base(d), time.Local)
		if err != nil || t.Before(since) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// appliedChanges folds the manifests of dirs (oldest first) into one status
// per file, comparing the first backup with what is on disk now.
func appliedChanges(root string, dirs []string) []appliedChange {
	existedBefore := map[string]bool{}
	for _, d := range dirs {
		var m manifest
		if readJSON(filepath.Join(d, "manifest.json"), &m) != nil {
			continue
		}
		for p, existed := range m.Files {
			if _, seen := existedBefore[p]; !seen {
				existedBefore[p] = existed
			}
		}
	}
	var out []appliedChange
	for p, before := range existedBefore {
		now := fileExists(filepath.Join(root, filepath.FromSlash(p)))
		switch {
		case !before && now:
			out = append(out, appliedChange{p, "added"})
		case before && now:
			out = append(out, appliedChange{p, "modified"})
		case before && !now:
			out = append(out, appliedChange{p, "deleted"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// taskLists splits .baton/tasks.md into done and open items.
func taskLists(root string) (done, open []string) {
	for _, l := range readTaskLines(root) {
		switch {
		case strings.HasPrefix(l, "- [x] "):
			done = append(done, strings.TrimPrefix(l, "- [x] "))
		case strings.HasPrefix(l, "- [ ] "):
			open = append(open, strings.TrimPrefix(l, "- [ ] "))
		}
	}
	return done, open
}

// modifiedSince reports whether path exists and was written at or after t.
func modifiedSince(path string, t time.Time) bool {
	st, err := os.Stat(path)
	return err == nil && !st.ModTime().Before(t)
}

func buildBack(root string) string {
	var b strings.Builder
	d := batonDir(root)

	var st State
	hasState := readJSON(filepath.Join(d, "state.json"), &st) == nil
	var since time.Time
	if hasState {
		start := st.Since
		if start == "" {
			start = st.Generated
		}
		since, _ = time.Parse(time.RFC3339, start)
	}

	fmt.Fprintf(&b, "# BACK: %s\n\n", filepath.Base(root))
	if hasState && !since.IsZero() {
		fmt.Fprintf(&b, "Work on this project was handed off from Claude Code at %s. "+
			"This file lists what happened since then, done with other tools or by hand.\n\n", since.Format("2006-01-02 15:04"))
		if st.SessionID != "" {
			fmt.Fprintf(&b, "Claude Code session at handoff: `%s`\n\n", st.SessionID)
		}
	} else {
		b.WriteString("_No handoff record (.baton/state.json) found, so this lists everything baton has recorded._\n\n")
	}

	if hasState && len(st.Pending) > 0 {
		b.WriteString("## Open at handoff\n\n")
		for _, p := range st.Pending {
			b.WriteString("- " + p + "\n")
		}
		b.WriteString("\n")
	}

	done, open := taskLists(root)
	if len(done) > 0 || len(open) > 0 {
		b.WriteString("## Task queue now\n\n")
		for _, t := range done {
			b.WriteString("- [x] " + t + "\n")
		}
		for _, t := range open {
			b.WriteString("- [ ] " + t + "\n")
		}
		b.WriteString("\n")
	}

	dirs := backupsSince(root, since)
	if changes := appliedChanges(root, dirs); len(changes) > 0 {
		fmt.Fprintf(&b, "## Changes applied with baton (%d apply run(s))\n\n", len(dirs))
		for _, c := range changes {
			fmt.Fprintf(&b, "- %s: `%s`\n", c.Status, c.Path)
		}
		b.WriteString("\n")
	}

	if lr := filepath.Join(d, "last_reply.md"); modifiedSince(lr, since) {
		if notes := parseReply(root, readText(lr)).Notes; notes != "" {
			b.WriteString("## Last notes from the fallback AI\n\n")
			b.WriteString(truncate(notes, 1500) + "\n\n")
		}
	}

	if r, ok := lastRun(root); ok {
		t, err := time.Parse(time.RFC3339, r.Time)
		if err == nil && !t.Before(since) {
			b.WriteString("## Last check run\n\n")
			when := t.Format("2006-01-02 15:04")
			switch out := strings.TrimSpace(r.Output); {
			case r.Exit == 0:
				fmt.Fprintf(&b, "`%s` passed (%s).\n\n", r.Cmd, when)
			case out == "":
				fmt.Fprintf(&b, "`%s` FAILED with exit %d (%s), no output.\n\n", r.Cmd, r.Exit, when)
			default:
				fmt.Fprintf(&b, "`%s` FAILED with exit %d (%s):\n\n```\n%s\n```\n\n",
					r.Cmd, r.Exit, when, tail(truncate(out, 4000), 30))
			}
		}
	}

	diffBase := ""
	if isGitRepo(root) {
		b.WriteString("## Git\n\n")
		branch := git(root, "rev-parse", "--abbrev-ref", "HEAD")
		if st.Branch != "" && st.Branch != branch {
			fmt.Fprintf(&b, "Branch changed: `%s` at handoff, now `%s`.\n\n", st.Branch, branch)
		} else {
			fmt.Fprintf(&b, "Branch: `%s`\n\n", branch)
		}
		var commits string
		switch {
		case st.GitHead != "" && git(root, "rev-parse", "--verify", "--quiet", st.GitHead+"^{commit}") != "":
			diffBase = st.GitHead
			commits = git(root, "log", "--oneline", st.GitHead+"..HEAD")
		case !since.IsZero():
			commits = git(root, "log", "--oneline", "--since="+since.Format(time.RFC3339))
		}
		if commits != "" {
			b.WriteString("Commits since handoff:\n```\n" + truncate(commits, 3000) + "\n```\n\n")
		} else if !since.IsZero() {
			b.WriteString("No commits since handoff.\n\n")
		}
		if diffBase != "" {
			if stat := git(root, "diff", "--stat", diffBase, "--", ".", ":(exclude).baton"); stat != "" {
				fmt.Fprintf(&b, "Changes since handoff commit `%s` (committed and uncommitted):\n```\n%s\n```\n\n",
					shortHash(diffBase), truncate(stat, 3000))
			}
		}
		if status := git(root, "status", "--short", "--", ".", ":(exclude).baton"); status != "" {
			b.WriteString("Uncommitted now:\n```\n" + truncate(status, 3000) + "\n```\n\n")
		} else {
			b.WriteString("Working tree clean.\n\n")
		}
	}

	b.WriteString("## What to do now\n\n")
	b.WriteString("1. These changes were made without you. Review them before building on them")
	if diffBase != "" {
		fmt.Fprintf(&b, " (`git diff %s`)", shortHash(diffBase))
	}
	b.WriteString(".\n")
	b.WriteString("2. Run the tests and fix anything the fallback got wrong.\n")
	next := ""
	if len(open) > 0 {
		next = open[0]
	} else if len(st.Pending) > 0 {
		next = st.Pending[0]
	}
	if next != "" {
		b.WriteString("3. Then continue with: **" + next + "**\n")
	} else {
		b.WriteString("3. Then continue the original task.\n")
	}
	return b.String()
}

func shortHash(h string) string {
	if len(h) > 9 {
		return h[:9]
	}
	return h
}

func cmdBack(args []string) {
	fs := newFlags("back")
	print := fs.Bool("print", false, "also print the summary to stdout")
	noClip := fs.Bool("no-clip", false, "do not copy the summary to the clipboard")
	fs.Parse(args)
	root := projectRoot()
	md := buildBack(root)
	out := filepath.Join(ensureBatonDir(root), "BACK.md")
	if err := os.WriteFile(out, []byte(md), 0o644); err != nil {
		die("%v", err)
	}
	if *print {
		fmt.Println(md)
	}
	fmt.Fprintf(os.Stderr, "✔ wrote %s\n", relTo(root, out))
	if !*noClip && copyToClipboard(md) {
		fmt.Fprintln(os.Stderr, "  copied to clipboard: paste it into Claude Code")
	} else {
		fmt.Fprintln(os.Stderr, "  in Claude Code, say: read .baton/BACK.md and continue")
	}
}

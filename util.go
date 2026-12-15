package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// projectRoot returns the git top-level directory, or the current directory.
func projectRoot() string {
	if out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output(); err == nil {
		if p := strings.TrimSpace(string(out)); p != "" {
			return p
		}
	}
	wd, _ := os.Getwd()
	return wd
}

func batonDir(root string) string { return filepath.Join(root, ".baton") }

func ensureBatonDir(root string) string {
	d := batonDir(root)
	_ = os.MkdirAll(d, 0o755)
	return d
}

func readText(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n…[truncated]"
}

// tail keeps the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) <= n {
		return strings.Join(lines, "\n")
	}
	return fmt.Sprintf("…[%d earlier lines omitted]\n", len(lines)-n) + strings.Join(lines[len(lines)-n:], "\n")
}

func git(root string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(out), "\n")
}

func isGitRepo(root string) bool { return git(root, "rev-parse", "--is-inside-work-tree") == "true" }

func isBinary(b []byte) bool {
	n := len(b)
	if n > 8000 {
		n = 8000
	}
	return bytes.IndexByte(b[:n], 0) >= 0
}

func uniqueAppend(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// shellCmd builds a command that runs line through the platform shell.
func shellCmd(line string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.Command("cmd", "/C", line)
	}
	return exec.Command("sh", "-c", line)
}

// ---- clipboard ----

func copyToClipboard(text string) bool {
	cands := [][]string{
		{"pbcopy"}, {"wl-copy"}, {"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"}, {"clip.exe"}, {"clip"},
	}
	for _, c := range cands {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if cmd.Run() == nil {
			return true
		}
	}
	return false
}

func readClipboard() (string, error) {
	cands := [][]string{
		{"pbpaste"}, {"wl-paste", "--no-newline"}, {"xclip", "-selection", "clipboard", "-o"},
		{"xsel", "--clipboard", "--output"},
		{"powershell.exe", "-NoProfile", "-Command", "Get-Clipboard -Raw"},
		{"powershell", "-NoProfile", "-Command", "Get-Clipboard -Raw"},
	}
	for _, c := range cands {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		out, err := exec.Command(c[0], c[1:]...).Output()
		if err == nil {
			return strings.ReplaceAll(string(out), "\r\n", "\n"), nil
		}
	}
	return "", fmt.Errorf("no clipboard tool found (install xclip/wl-clipboard, or pass a file / use stdin)")
}

// ask prompts on the terminal (not stdin, which may carry piped input).
func ask(question string) bool {
	ttyName := "/dev/tty"
	if runtime.GOOS == "windows" {
		ttyName = "CONIN$"
	}
	tty, err := os.Open(ttyName)
	if err != nil {
		fmt.Fprintln(os.Stderr, "no terminal to confirm on; re-run with --yes")
		return false
	}
	defer tty.Close()
	fmt.Fprint(os.Stderr, question+" [y/N] ")
	line, _ := bufio.NewReader(tty).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "baton: "+format+"\n", a...)
	os.Exit(1)
}

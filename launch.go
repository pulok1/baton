package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const launchPrompt = "Read .baton/HANDOFF.md. It is a handoff from a previous coding agent that stopped mid-task. " +
	"Summarize the current state in 3 lines, then continue with the next unfinished step."

func agentNames(cfg Config) []string {
	var names []string
	for k := range cfg.Agents {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func cmdAgents(args []string) {
	cfg := loadConfig(projectRoot())
	found := 0
	for _, n := range agentNames(cfg) {
		bin := strings.Fields(cfg.Agents[n])[0]
		if p, err := exec.LookPath(bin); err == nil {
			fmt.Printf("  ✔ %-9s %s\n", n, p)
			found++
		} else {
			fmt.Printf("  · %-9s not installed\n", n)
		}
	}
	if found == 0 {
		fmt.Println("\nno CLI agent installed. Use the web-AI flow (baton pack / apply) or `baton auto` with Ollama/free API.")
	}
}

func cmdLaunch(args []string) {
	root := projectRoot()
	cfg := loadConfig(root)
	name := ""
	if len(args) > 0 {
		name = args[0]
	} else {
		for _, n := range []string{"opencode", "gemini", "codex", "qwen", "aider"} {
			if t, ok := cfg.Agents[n]; ok {
				if _, err := exec.LookPath(strings.Fields(t)[0]); err == nil {
					name = n
					break
				}
			}
		}
		if name == "" {
			die("no agent installed; see `baton agents`")
		}
	}
	tmpl, ok := cfg.Agents[name]
	if !ok {
		die("unknown agent %q; add it to \"agents\" in .baton/config.json", name)
	}

	// Always refresh the handoff first.
	md, _ := buildHandoff(root, "")
	d := ensureBatonDir(root)
	os.WriteFile(filepath.Join(d, "HANDOFF.md"), []byte(md), 0o644)

	var argv []string
	for _, tok := range strings.Fields(tmpl) {
		argv = append(argv, strings.ReplaceAll(tok, "{prompt}", launchPrompt))
	}
	if _, err := exec.LookPath(argv[0]); err != nil {
		die("%s is not installed", argv[0])
	}
	if !strings.Contains(tmpl, "{prompt}") {
		copyToClipboard(launchPrompt)
		fmt.Fprintln(os.Stderr, "first message (copied to clipboard): "+launchPrompt)
	}
	fmt.Fprintf(os.Stderr, "→ launching %s with the handoff\n", name)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = root
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(ee.ExitCode())
		}
		die("%v", err)
	}
}

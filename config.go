package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	TestCmd  string `json:"test_cmd"` // e.g. "go test ./..." — used by `run` and `auto`
	Provider string `json:"provider"` // ollama | openrouter | gemini | groq | custom
	APIBase  string `json:"api_base"` // only for custom; presets fill this in
	Model    string `json:"model"`    // e.g. qwen2.5-coder:7b
	Budget   int    `json:"budget"`   // max characters of file content in a pack
	// Launch templates per agent; {prompt} is replaced with the handoff prompt.
	Agents map[string]string `json:"agents"`
}

var providerBases = map[string]string{
	"ollama":     "http://localhost:11434/v1",
	"openrouter": "https://openrouter.ai/api/v1",
	"gemini":     "https://generativelanguage.googleapis.com/v1beta/openai",
	"groq":       "https://api.groq.com/openai/v1",
}

var providerKeyEnv = map[string]string{
	"openrouter": "OPENROUTER_API_KEY",
	"gemini":     "GEMINI_API_KEY",
	"groq":       "GROQ_API_KEY",
}

func defaultConfig() Config {
	return Config{
		Provider: "ollama",
		Model:    "qwen2.5-coder:7b",
		Budget:   60000,
		Agents: map[string]string{
			"opencode": "opencode --prompt {prompt}",
			"gemini":   "gemini -i {prompt}",
			"qwen":     "qwen -i {prompt}",
			"codex":    "codex {prompt}",
			"aider":    "aider --read .baton/HANDOFF.md",
		},
	}
}

// loadConfig merges defaults, .baton/config.json and env overrides.
func loadConfig(root string) Config {
	c := defaultConfig()
	var f Config
	if readJSON(filepath.Join(batonDir(root), "config.json"), &f) == nil {
		if f.TestCmd != "" {
			c.TestCmd = f.TestCmd
		}
		if f.Provider != "" {
			c.Provider = f.Provider
		}
		if f.APIBase != "" {
			c.APIBase = f.APIBase
		}
		if f.Model != "" {
			c.Model = f.Model
		}
		if f.Budget > 0 {
			c.Budget = f.Budget
		}
		for k, v := range f.Agents {
			c.Agents[k] = v
		}
	}
	if v := os.Getenv("BATON_PROVIDER"); v != "" {
		c.Provider = v
	}
	if v := os.Getenv("BATON_API_BASE"); v != "" {
		c.APIBase = v
	}
	if v := os.Getenv("BATON_MODEL"); v != "" {
		c.Model = v
	}
	if v, err := strconv.Atoi(os.Getenv("BATON_BUDGET")); err == nil && v > 0 {
		c.Budget = v
	}
	return c
}

func (c Config) apiBase() string {
	if c.APIBase != "" {
		return strings.TrimRight(c.APIBase, "/")
	}
	return providerBases[c.Provider]
}

func (c Config) apiKey() string {
	if v := os.Getenv("BATON_API_KEY"); v != "" {
		return v
	}
	if env, ok := providerKeyEnv[c.Provider]; ok {
		return os.Getenv(env)
	}
	return ""
}

// ---- simple task queue in .baton/tasks.md ----

func tasksPath(root string) string { return filepath.Join(batonDir(root), "tasks.md") }

func readTaskLines(root string) []string {
	t := readText(tasksPath(root))
	if t == "" {
		return nil
	}
	return strings.Split(strings.TrimRight(t, "\n"), "\n")
}

func pendingTasks(root string) []string {
	var out []string
	for _, l := range readTaskLines(root) {
		if strings.HasPrefix(l, "- [ ] ") {
			out = append(out, strings.TrimPrefix(l, "- [ ] "))
		}
	}
	return out
}

func cmdTask(args []string) {
	root := projectRoot()
	if len(args) == 0 || args[0] == "list" {
		lines := readTaskLines(root)
		if len(lines) == 0 {
			fmt.Println("no tasks. add one: baton task add \"fix login bug\"")
			return
		}
		n := 0
		for _, l := range lines {
			if strings.HasPrefix(l, "- [") {
				n++
				fmt.Printf("%2d. %s\n", n, l[2:])
			}
		}
		return
	}
	switch args[0] {
	case "add":
		if len(args) < 2 {
			die("usage: baton task add \"description\"")
		}
		ensureBatonDir(root)
		f, err := os.OpenFile(tasksPath(root), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			die("%v", err)
		}
		fmt.Fprintf(f, "- [ ] %s\n", strings.Join(args[1:], " "))
		f.Close()
		fmt.Fprintln(os.Stderr, "✔ task added")
	case "done":
		if len(args) < 2 {
			die("usage: baton task done <number>")
		}
		want, err := strconv.Atoi(args[1])
		if err != nil {
			die("task number must be an integer")
		}
		lines := readTaskLines(root)
		n := 0
		for i, l := range lines {
			if strings.HasPrefix(l, "- [") {
				n++
				if n == want {
					lines[i] = "- [x] " + l[6:]
				}
			}
		}
		if want < 1 || want > n {
			die("no task #%d", want)
		}
		os.WriteFile(tasksPath(root), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		fmt.Fprintln(os.Stderr, "✔ marked done")
	default:
		die("usage: baton task [list|add|done]")
	}
}

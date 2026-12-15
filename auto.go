package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type chatMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// chat calls any OpenAI-compatible /chat/completions endpoint
// (Ollama, OpenRouter, Gemini, Groq, LM Studio, vLLM…).
func chat(cfg Config, msgs []chatMsg) (string, error) {
	base := cfg.apiBase()
	if base == "" {
		return "", fmt.Errorf("unknown provider %q; set api_base in .baton/config.json", cfg.Provider)
	}
	body, _ := json.Marshal(map[string]any{"model": cfg.Model, "messages": msgs, "temperature": 0.2})
	req, err := http.NewRequest("POST", base+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if k := cfg.apiKey(); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	resp, err := (&http.Client{Timeout: 15 * time.Minute}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("%s: %s", resp.Status, truncate(string(raw), 500))
	}
	var out struct {
		Choices []struct {
			Message chatMsg `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
		return "", fmt.Errorf("unexpected response: %s", truncate(string(raw), 500))
	}
	return out.Choices[0].Message.Content, nil
}

func cmdAuto(args []string) {
	fs := newFlags("auto")
	task := fs.String("task", "", "what to do (default: next pending item / handoff)")
	files := fs.String("files", "", "comma-separated files/dirs to attach")
	max := fs.Int("max", 5, "maximum iterations")
	yes := fs.Bool("yes", false, "apply changes without asking each time")
	provider := fs.String("provider", "", "ollama | openrouter | gemini | groq | custom")
	model := fs.String("model", "", "model name for the provider")
	test := fs.String("test", "", "command that verifies the work (overrides test_cmd)")
	fs.Parse(args)

	root := projectRoot()
	cfg := loadConfig(root)
	if *provider != "" {
		cfg.Provider = *provider
		if *provider != "custom" {
			cfg.APIBase = ""
		}
	}
	if *model != "" {
		cfg.Model = *model
	}
	if *test != "" {
		cfg.TestCmd = *test
	}
	if cfg.Provider != "ollama" && cfg.APIBase == "" && cfg.apiKey() == "" {
		die("no API key: export %s=... (or BATON_API_KEY)", providerKeyEnv[cfg.Provider])
	}
	d := ensureBatonDir(root)
	if !fileExists(filepath.Join(d, "HANDOFF.md")) {
		md, st := buildHandoff(root, "")
		keepFallbackStart(nil, st)
		os.WriteFile(filepath.Join(d, "HANDOFF.md"), []byte(md), 0o644)
		writeJSON(filepath.Join(d, "state.json"), st)
	}
	var fl []string
	if *files != "" {
		fl = strings.Split(*files, ",")
	}

	baseTask := resolveTask(root, packOpts{Task: *task})
	extra := ""
	fmt.Fprintf(os.Stderr, "▶ auto mode: %s / %s, up to %d step(s)\n  task: %s\n", cfg.Provider, cfg.Model, *max, truncate(baseTask, 200))

	for i := 1; i <= *max; i++ {
		prompt, _ := buildPack(root, cfg, packOpts{Task: baseTask + extra, Files: fl})
		fmt.Fprintf(os.Stderr, "\n── step %d/%d: asking the model (%d chars)… ──\n", i, *max, len(prompt))
		reply, err := chat(cfg, []chatMsg{
			{Role: "system", Content: "You are a careful senior software engineer. Make small, correct, complete changes."},
			{Role: "user", Content: prompt},
		})
		if err != nil {
			die("model call failed: %v", err)
		}
		res, applied := applyReply(root, reply, *yes, false, false)

		extra = ""
		if len(res.Errors) > 0 {
			extra = "\n\nYour previous reply could not be applied:\n- " + strings.Join(res.Errors, "\n- ") +
				"\nResend the changes correctly (prefer whole-file FILE blocks)."
			continue
		}
		if !applied && !res.Done {
			fmt.Fprintln(os.Stderr, "■ stopped: the model made no applicable change (see notes above / .baton/last_reply.md)")
			return
		}
		if res.Notes != "" {
			extra = "\n\nProgress so far (your previous notes): " + truncate(res.Notes, 800)
		}
		if cfg.TestCmd != "" {
			fmt.Fprintf(os.Stderr, "→ verifying with: %s\n", cfg.TestCmd)
			r := runAndRecord(root, cfg.TestCmd, false)
			if r.Exit != 0 {
				fmt.Fprintf(os.Stderr, "✖ check failed (exit %d); feeding output back\n%s\n", r.Exit, tail(r.Output, 15))
				continue
			}
			fmt.Fprintln(os.Stderr, "✔ check passed")
		}
		if res.Done {
			fmt.Fprintln(os.Stderr, "■ model reports the task is DONE")
			return
		}
	}
	fmt.Fprintln(os.Stderr, "■ reached max steps; review with `git diff`, continue with `baton auto` again")
}

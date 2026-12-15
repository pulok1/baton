// baton: keep coding when your AI agent runs out of quota.
//
// It turns the state of an interrupted Claude Code session into a handoff,
// lets any other agent or any free web chat AI continue the work, and applies
// the chat's reply back to your files safely.
package main

import (
	"flag"
	"fmt"
	"os"
)

const version = "0.1.0"

const usage = `baton %s — keep coding when your AI agent runs out of quota

SETUP
  baton init                 create .baton/, AGENTS.md/GEMINI.md from CLAUDE.md
  baton status               what was going on, pending items, installed agents

HANDOFF
  baton handoff [--print]    build .baton/HANDOFF.md from the last Claude Code
                             session + git state + pending tasks
  baton agents               list installed CLI agents (opencode, gemini, codex…)
  baton launch [agent]       refresh handoff and start another agent on it

WEB AI LOOP  (free ChatGPT / Claude / Gemini / Grok in the browser)
  baton pack [--task ".."]   build a prompt (handoff + files + rules), copy it
       [--files a,b] [--split 30000] [--cmd <claude-command>]
  baton apply --clip         apply the AI's reply from clipboard (or file / stdin)
       [--dry-run] [--yes] [--force]
  baton fixprompt            ask the AI to resend blocks that failed to apply
  baton run [cmd]            run tests/build; failures go into the next pack
  baton undo                 revert the last apply

AUTO LOOP  (Ollama local, or free API keys: OpenRouter, Gemini, Groq)
  baton auto [--task ".."] [--provider ollama] [--model m] [--test "go test ./..."]
       [--max 5] [--yes]

BACK TO CLAUDE CODE
  baton back [--print]       write .baton/BACK.md: what was done since the
       [--no-clip]           handoff, for Claude Code to review and continue

TASKS
  baton task add "..." | baton task list | baton task done <n>
`

func newFlags(name string) *flag.FlagSet {
	return flag.NewFlagSet("baton "+name, flag.ExitOnError)
}

func main() {
	if len(os.Args) < 2 {
		fmt.Printf(usage, version)
		return
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "init":
		cmdInit(args)
	case "status":
		cmdStatus(args)
	case "handoff":
		cmdHandoff(args)
	case "agents":
		cmdAgents(args)
	case "launch":
		cmdLaunch(args)
	case "pack":
		cmdPack(args)
	case "apply":
		cmdApply(args)
	case "fixprompt":
		cmdFixPrompt(args)
	case "run":
		cmdRun(args)
	case "undo":
		cmdUndo(args)
	case "auto":
		cmdAuto(args)
	case "back":
		cmdBack(args)
	case "task", "tasks":
		cmdTask(args)
	case "version", "--version", "-v":
		fmt.Println("baton", version)
	case "help", "--help", "-h":
		fmt.Printf(usage, version)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		fmt.Printf(usage, version)
		os.Exit(2)
	}
}

func cmdStatus(args []string) {
	root := projectRoot()
	fmt.Println("project:", root)
	if p := findLatestSession(root); p != "" {
		s, _ := parseSession(p)
		fmt.Printf("claude session: %s (last active %s)\n", s.ID, s.Updated.Format("2006-01-02 15:04"))
		if pend := s.PendingTodos(); len(pend) > 0 {
			fmt.Println("unfinished agent todos:")
			for _, t := range pend {
				fmt.Printf("  - [%s] %s\n", t.Status, t.Content)
			}
		}
	} else {
		fmt.Println("claude session: none found for this folder")
	}
	if t := pendingTasks(root); len(t) > 0 {
		fmt.Printf("baton tasks pending: %d\n", len(t))
	}
	if isGitRepo(root) {
		if st := git(root, "status", "--short"); st != "" {
			fmt.Println("uncommitted changes:\n" + st)
		}
	}
	fmt.Println("agents:")
	cmdAgents(nil)
}

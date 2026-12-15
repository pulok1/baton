# baton

Keep coding when your AI agent runs out of quota.

When Claude Code hits its usage limit, or your subscription ends mid-task, the work is still half-done and the next tool knows nothing about it. `baton` passes the baton:

1. **Handoff**: reads the interrupted Claude Code session (goal, todo list, last error, edited files) plus git state and writes `.baton/HANDOFF.md`.
2. **Any CLI agent**: `baton launch` starts OpenCode, Gemini CLI, Codex, Qwen Code or Aider on that handoff.
3. **Any free web chat**: `baton pack` builds a prompt for free ChatGPT, Claude, Gemini or Grok, and `baton apply` writes the reply back to your files safely, with a backup and undo.
4. **Auto loop**: `baton auto` does pack → model → apply → test → retry on its own, using Ollama (local, free) or a free API key (OpenRouter, Gemini, Groq).

It is a single Go binary with no dependencies.

## Install

```bash
go install github.com/pulok1/baton@latest
# or from source
go build -o baton . && sudo mv baton /usr/local/bin/
```

## Quick start

```bash
cd your-project
baton init        # .baton/, AGENTS.md + GEMINI.md from CLAUDE.md, .gitignore entry
baton status      # what was going on, unfinished todos, installed agents
```

Set your test command in `.baton/config.json`:

```json
{ "test_cmd": "go test ./...", "provider": "ollama", "model": "qwen2.5-coder:7b", "budget": 60000 }
```

## Flow A: another CLI agent

```bash
baton agents          # which are installed
baton launch gemini   # refreshes the handoff, starts the agent with it
```

Launch commands live in `config.json` under `"agents"` (`{prompt}` is replaced by the handoff instruction). Adjust them if your agent's flags differ.

## Flow B: free web AI (copy-paste agent loop)

```bash
baton pack                       # prompt copied to clipboard (also .baton/prompt.md)
# paste into ChatGPT / Claude / Gemini / Grok, copy the full reply
baton apply --clip               # shows the plan, asks, backs up, writes files
baton run                        # runs test_cmd; failures go into the next pack
baton pack                       # AI now sees the error; repeat
baton undo                       # revert the last apply
```

Useful flags:

- `--task "add pagination to /users"`: set the task (default: next pending todo)
- `--files internal/api,cmd/server/main.go`: choose files (default: git-changed + session-edited files)
- `--split 30000`: split into parts for chats with paste limits
- `--cmd review`: reuse a Claude custom command from `.claude/commands/review.md`
- `baton fixprompt`: when some blocks fail, ask the AI to resend just those

### Reply protocol

The prompt tells the AI to answer in blocks that `baton` can apply:

```
=== FILE: path/to/file.go ===
<whole file>
=== END FILE ===

=== EDIT: path/to/big.go ===
<<<<<<< SEARCH
<exact old lines>
=======
<new lines>
>>>>>>> REPLACE
=== END EDIT ===

=== DELETE: path/old.go ===
=== RUN: go test ./... ===
=== DONE ===
```

Markdown fences and bold markers around blocks are tolerated. Paths outside the project, `.git/` and `.baton/` are refused. If any block fails, nothing is written unless you pass `--force`. `RUN` lines are only shown as suggestions and are never executed automatically.

## Flow C: auto loop

```bash
# local and free
ollama pull qwen2.5-coder:7b
baton auto --provider ollama --test "go test ./..."

# free API tiers
export GEMINI_API_KEY=...      ; baton auto --provider gemini --model gemini-2.5-flash
export OPENROUTER_API_KEY=...  ; baton auto --provider openrouter --model <a free model id>
export GROQ_API_KEY=...        ; baton auto --provider groq --model <model id>

# any OpenAI-compatible server (LM Studio, vLLM…)
BATON_API_BASE=http://localhost:1234/v1 baton auto --provider custom --model my-model
```

It asks before each apply unless you pass `--yes`, stops when the model says `DONE` and the test passes, and caps the run at `--max` steps (default 5).

## Back to Claude Code

When Claude Code works again, tell it what happened in the meantime:

```bash
baton back            # writes .baton/BACK.md and copies it to the clipboard
```

`BACK.md` lists what changed since the handoff: files changed by `baton apply` (undone applies are left out), the fallback AI's last notes, the last `baton run` result, commits and a diff stat since the handoff commit, uncommitted files, and the task queue. Paste it into Claude Code, or tell Claude to read `.baton/BACK.md`.

Running `baton handoff` again keeps the original start point as long as the Claude Code session has had no new activity, so nothing done during the fallback drops out of `BACK.md`.

## Task queue

```bash
baton task add "Add rate limiting to login"
baton task list
baton task done 1
```

Pending tasks show up in the handoff and become the default task for `pack` and `auto`.

## Notes

- Session files are read from `~/.claude/projects/` (or `$CLAUDE_CONFIG_DIR`). That format is internal to Claude Code and can change. If parsing finds nothing, the handoff still works from git and the task queue.
- `.baton/` holds prompts, replies, backups and run logs, and is git-ignored by `init`.
- Free model tiers and model names change often, so check the provider's current list.

## License

MIT

# baton: project context

CLI tool (Go 1.24, stdlib only, no external deps) that lets a developer keep working when Claude Code hits its usage limit or the subscription ends mid-task.

## What it does

1. **Handoff**: parses the latest Claude Code session JSONL for the current project (`~/.claude/projects/<cwd with non-alnum → '-'>/*.jsonl`, or `$CLAUDE_CONFIG_DIR`). Extracts the first/recent user prompts, the latest TodoWrite list, the last assistant text, the last `is_error` tool_result, files from Edit/Write/MultiEdit/NotebookEdit and Bash commands. Adds git state and the task queue, then writes `.baton/HANDOFF.md` and `.baton/state.json`.
2. **Launch**: starts another CLI agent (opencode, gemini, qwen, codex, aider) with the handoff. Templates live in `config.json` under `agents`, with a `{prompt}` placeholder.
3. **Web-AI loop**: `pack` builds a prompt (protocol, project instructions, handoff, last failed run, file tree, files within a char budget, task), copies it to the clipboard and saves `.baton/prompt.md`. `apply` parses the reply's FILE / EDIT (SEARCH/REPLACE) / DELETE / RUN / DONE blocks, shows a plan, backs up to `.baton/backups/<ts>/` and writes. `undo` restores the last backup. `run` stores output in `.baton/last_run.json` so the next pack includes failures.
4. **Back to Claude Code**: `back` writes `.baton/BACK.md` with what happened since the handoff: net file changes from backups made since then, last reply notes, last run, git commits and diff stat since the handoff HEAD, task queue. `state.json` keeps `since` and `git_head`; a repeated `handoff` keeps them while the same Claude session has had no new activity (`session_updated` unchanged).
5. **Auto loop**: `auto` calls an OpenAI-compatible `/chat/completions` endpoint (provider presets: ollama, openrouter, gemini, groq, custom) and repeats pack → apply → test_cmd → retry until DONE or `--max`.

## Files

- `main.go`: command dispatch, usage, `status`
- `session.go`: Claude Code JSONL parsing (best-effort; the format is internal and may change)
- `handoff.go`: HANDOFF.md builder, `init` (AGENTS.md/GEMINI.md from CLAUDE.md, .gitignore)
- `pack.go`: reply protocol text, prompt builder, file selection, `--split`
- `back.go`: reverse handoff (`back`)
- `apply.go`: block parser, path safety, SEARCH/REPLACE with whitespace-tolerant fallback, transactional apply, backups, undo, fixprompt
- `run.go`, `launch.go`, `auto.go`, `config.go` (config + task queue), `util.go` (git, clipboard, tty confirm)

## Design rules (keep these)

- No external dependencies; it must build to one binary for Linux, macOS and Windows.
- Apply is all-or-nothing: if any block fails, write nothing unless `--force`.
- Never write outside the project root, or into `.git/` or `.baton/`.
- `RUN` blocks from the AI are only shown, never executed automatically.
- Confirmation is read from the TTY (`/dev/tty`, `CONIN$`), because stdin may carry the piped reply.
- Session parsing must degrade gracefully: no session means a handoff from git and tasks only.

## Status

Tested with a fake session and a demo Go repo: init, status, handoff, pack (incl. split and --cmd), apply (FILE, EDIT, fenced and bold markers), error cases (path traversal, missing SEARCH, cut-off reply), undo, run, task queue, launch with a fake agent, auto against a mock OpenAI server. Cross-builds for Windows and macOS pass.

Session parsing was checked against real session files (Claude Code 2.1.x on Windows, up to 117 MB). What the real format has: many bookkeeping line types without `cwd` (`session-owner`, `queue-operation`, `api-request`, ...), `ai-title` instead of `summary`, compaction summaries as `user` lines with `isCompactSummary`, `isSidechain` lines, and the shell tool named `PowerShell` on Windows. Unit tests: `apply_test.go`, `session_test.go` (fixture in `testdata/session.jsonl`).

**Not yet verified:**
- `TodoWrite` input in a real session: none of the checked sessions used it, so the `todos` shape is still assumed.
- Real Ollama, Gemini, OpenRouter or Groq calls.
- The opencode and aider launch flags in `defaultConfig()`.
- Clipboard on Windows and WSL.

## Next ideas

- Skip baton-generated AGENTS.md/GEMINI.md from default pack files.
- GitHub Actions release with goreleaser.

## Conventions

- Run `gofmt -w . && go vet ./... && go test ./...` before committing.
- Commit messages: short and clear, no AI references or Co-Authored-By lines.

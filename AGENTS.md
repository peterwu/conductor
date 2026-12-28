# AGENTS.md — conductor

Project-specific guidance for AI agents working in this repository.
Global rules (approval policy, test sandboxing) live in
~/.config/opencode/AGENTS.md and still apply.

## Project

Conductor is a small local Go provider/proxy for opencode that lets a
read-only orchestrator model direct free DeepSeek workers and checkers.
The full design lives in docs/DESIGN.md; read it before changing
behaviour.

## Language and dependencies

- Go, use standard library as much as possible to avoid third-party dependencies.
- Single binary. Module path: github.com/peterwu/conductor.

## Code style

- All source lines must be at most 80 characters wide, counting a
  tab as 4 spaces (visual column width). gofmt output is not
  exempt: wrap signatures, conditions, string literals, and comments
  to fit.
- Check with:
  `awk '{ l=$0; gsub(/\t/, "    ", l); if (length(l) > 80) print FILENAME ":" FNR }'`

## Conductor behaviour requirements

- Listen on 127.0.0.1:18686 only; plain HTTP.
- Reject non-loopback binds without a token; reject browser-Origin requests.
- Logs must never contain prompts.
- Never call DeepSeek directly (free tier requires opencode as client);
  return subagent tool calls for opencode to execute.

## Agents

- Primary agent is `conduct` — verb naming, matching opencode's built-in
  build and plan agents. Subagents: `worker` and `checker`.
- No default_agent in opencode config; the user picks the agent per session.

## Git

- Commit messages: type prefix (docs:, chore:, fix:, ...), lowercase
  imperative subject ≤72 chars, blank line, body wrapped at 80.
  Example: `docs: rename orchestrator agent to conduct`
- Never push unless explicitly asked.

## Builds and tests

- Always run builds/tests in a disposable sandbox; never mutate the real
  working tree or host caches.
- Use temp GOCACHE/GOMODCACHE/HOME under
  /private/var/folders/3v/yvf5ghcd1xb9v640jfkfk1q40000gn/T/opencode.

## Workflow

- Follow the phased plan in docs/DESIGN.md (Phase 0 is config-only).
- Show diffs and wait for approval before edits or commits.

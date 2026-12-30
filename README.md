# conductor

An LLM orchestrator for [opencode](https://opencode.ai): a small local
provider that lets a read-only orchestrator model direct DeepSeek
workers.

See [docs/DESIGN.md](docs/DESIGN.md) for the full design and
[docs/architecture.svg](docs/architecture.svg) for the diagram.

## How it works

opencode sends every chat request to conductor's base URL
(`http://127.0.0.1:18686/v1`) instead of directly to a model:

- Requests without the `subagent` tool (other agents, title
  generation, compaction) pass through to the upstream model
  untouched, streaming included.
- Requests with the `subagent` tool (the `conduct` agent) are
  forwarded upstream, and every `subagent` call in the response is
  checked against the rules in [docs/DESIGN.md](docs/DESIGN.md) —
  tool allowlist, worker/checker agent check, parallel-worker and
  review-round limits, duplicate-dispatch blocking, retry-once
  correction of malformed calls — before it reaches opencode.
- Compaction in opencode v2.7.0 injects a checkpoint listing the
  session's running subagent sessions; conductor reads those
  entries back, so running-worker tracking survives compaction.
  v2.6.7 conversations carry no checkpoint and behave identically.

conductor never calls DeepSeek itself: it relays `subagent` tool
calls and opencode executes them with the free DeepSeek models.

## Setting up opencode.json

Edit `~/.config/opencode/opencode.json`. Three pieces are needed: a
`conductor` provider, a `conduct` primary agent pinned to it, and
`worker`/`checker` subagents on the free DeepSeek model. A working
example:

```json
{
  "providers": {
    "conductor": {
      "name": "Conductor",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": {
        "baseURL": "http://127.0.0.1:18686/v1"
      },
      "models": {
        "local": {
          "modelID": "local",
          "name": "Qwen 4 35B A3B (Q4_K_M)",
          "capabilities": {
            "tools": true,
            "input": ["text", "image", "video"],
            "output": ["text"]
          },
          "limit": { "context": 65536, "output": 4096 }
        }
      }
    }
  },
  "agents": {
    "conduct": {
      "mode": "primary",
      "model": "conductor/local",
      "description": "Plans work, delegates to worker and checker, stays read-only",
      "system": "Plan the work, delegate edits to worker, have checker verify them, then summarise. You are read-only. Give every task a goal, files, constraints and verification steps.",
      "permissions": [
        { "action": "*", "resource": "*", "effect": "deny" },
        { "action": "read", "resource": "*", "effect": "allow" },
        { "action": "read", "resource": "*.env", "effect": "deny" },
        { "action": "glob", "resource": "*", "effect": "allow" },
        { "action": "grep", "resource": "*", "effect": "allow" },
        { "action": "subagent", "resource": "worker", "effect": "allow" },
        { "action": "subagent", "resource": "checker", "effect": "allow" }
      ]
    },
    "worker": {
      "mode": "subagent",
      "description": "Implements one well-defined task and reports back",
      "model": "opencode/deepseek-v4.1-flash-free",
      "permissions": [
        { "action": "subagent", "resource": "*", "effect": "deny" },
        { "action": "opencode_api", "resource": "*", "effect": "deny" },
        { "action": "shell", "resource": "*", "effect": "ask" }
      ]
    },
    "checker": {
      "mode": "subagent",
      "description": "Verifies finished work by reading diffs and running tests",
      "model": "opencode/deepseek-v4.1-flash-free",
      "permissions": [
        { "action": "edit", "resource": "*", "effect": "deny" },
        { "action": "subagent", "resource": "*", "effect": "deny" },
        { "action": "opencode_api", "resource": "*", "effect": "deny" },
        { "action": "shell", "resource": "*", "effect": "ask" },
        { "action": "shell", "resource": "git diff*", "effect": "allow" },
        { "action": "shell", "resource": "git status*", "effect": "allow" }
      ]
    }
  }
}
```

Notes on the pieces that matter:

- **Model key and ID**: the `models` entry under the `conductor`
  provider must use the same name as a profile in conductor.json
  (here `local`). opencode sends `conductor/local` as the model;
  conductor strips the provider prefix and looks up the profile.
  The `name` field is only the display label in the agent picker.
- **Pinning**: `"model": "conductor/local"` on the `conduct` agent
  keeps the orchestrator on conductor; without it the agent could be
  switched to a model that bypasses the checks.
- **Read-only orchestrator**: the `conduct` permissions deny
  everything, then allow reading, globbing, grepping and dispatching
  `worker`/`checker` subagents. `*.env` stays denied.
- **Worker and checker models**: `opencode/deepseek-v4.1-flash-free`
  is the free DeepSeek offer; opencode executes those subagent calls,
  conductor only polices them.
- **opencode_api deny**: opencode v2.7.0 added an `opencode_api`
  permission covering Code Mode `opencode://` API requests (creating
  sessions, submitting prompts, changing agents, interrupting), which
  shell permission rules don't govern. `worker` and `checker` deny it
  explicitly; `conduct` needs no change because its wildcard deny
  already covers it.
- **No default agent**: leave `default_agent` unset and pick the
  agent per session, so normal work is not forced through
  conductor.

## conductor.json

Config lives at `~/.config/conductor/conductor.json` (override with
`-config PATH`). A minimal example pointing at a local llama.cpp
router:

```json
{
  "listen": "127.0.0.1:18686",
  "profiles": {
    "local": {
      "base_url": "http://127.0.0.1:9931/v1",
      "model": "ggml-org/Qwen4-35B-A3B-GGUF:Q4_K_M"
    }
  }
}
```

Fields:

| Field | Meaning |
|---|---|
| `listen` | `host:port` to bind; defaults to `127.0.0.1:18686`. A non-loopback bind requires `token`. |
| `token` | Bearer token required for non-loopback binds. |
| `profiles` | One entry per model opencode may request; the key is the profile name opencode sees after the provider prefix. At least one is required. |
| `profiles.*.base_url` | OpenAI-compatible root, e.g. `http://127.0.0.1:9931/v1`. |
| `profiles.*.model` | Model ID sent upstream. Required. |
| `profiles.*.params` | Sampling parameters merged into forwarded requests (e.g. `temperature`, `top_p`, `top_k`). |
| `profiles.*.api_key_env` | Name of the environment variable holding an API key, for cloud profiles. |
| `limits.parallel_workers` | Max outstanding worker dispatches; defaults to 3. |
| `limits.review_rounds` | Max fix rounds per session; defaults to 3. |
| `fallback_models` | Optional list of `providerID/modelID` values the orchestrator may assign to subagents (e.g. a local model used when a free-tier model is rate-limited). Empty means all model overrides are stripped. |

Unknown fields are rejected at startup.

### Forcing the fallback model

Send `#fallback` on its own line to run every later `worker` and
`checker` call in the session on the first `fallback_models` entry.
Send `#fallback off` to go back.

## Install

Build and install with make (requires Go). The default location is
system-wide, so it needs sudo:

```sh
sudo make install      # installs to /usr/local/bin/conductor
```

For a per-user install instead:

```sh
make install PREFIX=$HOME/.local
```

Other targets: `make build` (compile only), `make test`, `make clean`.

## Running the service

conductor does not auto-start with opencode: opencode only makes HTTP
requests to the configured baseURL, so something else must keep the
server running.

### With llamactl

[llamactl](https://github.com/peterwu/utils) can manage conductor as a
service and is the recommended way:

```sh
# install the LaunchAgent (macOS) or systemd user unit (Linux)
llamactl conductor init
# start (no-op if already running)
llamactl conductor start
# service state and /healthz health check
llamactl conductor status
# stop
llamactl conductor stop
# restart
llamactl conductor restart
```

`init` writes a per-user LaunchAgent (label `local.conductor`) or
systemd user unit (`conductor.service`) and takes over an existing
manual install (unloads the old plist first). `init --config PATH`
records a non-default conductor.json location; the other actions read
the listen address from that config to health-check `/healthz`.

### Manual macOS LaunchAgent

The canonical plist is kept in the repo at
`deploy/local.conductor.plist` (edit the absolute paths if your
username or install location differs). To install it:

```sh
mkdir -p ~/Library/Logs/conductor
cp deploy/local.conductor.plist ~/Library/LaunchAgents/
launchctl load ~/Library/LaunchAgents/local.conductor.plist
```

The job starts on demand: launchd holds the port and launches
conductor on the first request. The plist sets the address, so keep
it in step with `listen` in conductor.json. Daily use:

```sh
# restart, e.g. after installing a new build
launchctl kickstart -k gui/$(id -u)/local.conductor

# check status (column 1 is the PID, "-" means not running;
# column 2 is the last exit status)
launchctl list | grep conductor

# stop (the next request starts it again)
launchctl kill SIGTERM gui/$(id -u)/local.conductor
launchctl unload ~/Library/LaunchAgents/local.conductor.plist

# logs (startup, per-request timings; never prompts)
tail -f ~/Library/Logs/conductor/conductor.log

# health check
curl -s http://127.0.0.1:18686/healthz
```

To uninstall: `launchctl unload` the plist and delete it from
`~/Library/LaunchAgents/`.

A stopped conductor starts again on the next request. To disable it,
unload the plist.

## State

conductor keeps one small JSON file per opencode session under
`$XDG_STATE_HOME/conductor/sessions/`, falling back to
`~/.local/state/conductor/sessions/`. It holds task titles, the
review-round high-water mark and correction budgets, so restarts and
compaction don't lose them. Save failures are logged, not fatal.
Logs never contain prompts, even at debug level.

## Testing

```sh
go test ./...
```

The replay and robustness tests exercise recorded opencode traffic.
To capture your own fixtures, run with `-record DIR`; the files
contain prompts and `testdata/recorded/` is gitignored. The tests
skip cleanly when the fixtures are absent.

## Status

Phases 0–3 are implemented and verified end-to-end on live traffic:
config-only passthrough, streaming proxy, orchestration rules, and
robustness (replay tests on recorded traffic, failed workers,
restarts, compaction, loading upstream). Phase 4 (a with/without
comparison on real tasks) is next.

## Layout

```text
main.go                 startup and shutdown
internal/config/        config loading and checks
internal/server/        /v1/models, /v1/chat/completions, streaming
internal/upstream/      calls to llama.cpp or a cloud model
internal/orchestrate/   the orchestration rules
internal/state/         per-session plan file
deploy/                 macOS LaunchAgent for running as a service
testdata/               recorded opencode requests
docs/                   design document and architecture diagram
```
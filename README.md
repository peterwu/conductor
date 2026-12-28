# conductor

An LLM orchestrator for [opencode](https://opencode.ai): a small local
provider that lets a read-only orchestrator model direct DeepSeek
workers.

See [docs/DESIGN.md](docs/DESIGN.md) for the full design and
[docs/architecture.svg](docs/architecture.svg) for the diagram.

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

## Status

Phase 2 (orchestration) is implemented. opencode talks to conductor at
`http://127.0.0.1:18686/v1` via the `conductor` provider in
`~/.config/opencode/opencode.json`; conductor forwards to the local
llama.cpp router and checks every `subagent` call against the rules in
[docs/DESIGN.md](docs/DESIGN.md) before it reaches opencode. Requests
without the `subagent` tool pass through untouched. Phases 0–2 are
verified end-to-end on live traffic; phase 3 (robustness) is next.

## Install

Build and install the binary (requires Go):

```sh
GOBIN=~/.local/bin go install .
```

Config lives at `~/.config/conductor/conductor.json`. A minimal
example pointing at a local llama.cpp router:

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

For capturing test fixtures, run with `-record DIR` to save every chat
request body to DIR. The files contain prompts; `testdata/recorded/` is
gitignored.

## Running the service (macOS)

conductor does not auto-start with opencode: opencode only makes HTTP
requests to the configured baseURL, so something else must keep the
server running. On macOS the supported way is a per-user LaunchAgent,
the same pattern as the llamactl router.

The canonical plist is kept in the repo at
`deploy/local.conductor.plist` (edit the absolute paths if your
username or install location differs). To install it:

```sh
mkdir -p ~/Library/Logs/conductor
cp deploy/local.conductor.plist ~/Library/LaunchAgents/
launchctl load ~/Library/LaunchAgents/local.conductor.plist
```

The job is on-demand (`RunAtLoad` is false), mirroring the router
plist. Daily use:

```sh
# start (also restarts a running instance)
launchctl kickstart -k gui/$(id -u)/local.conductor

# check status (column 1 is the PID, "-" means not running;
# column 2 is the last exit status)
launchctl list | grep conductor

# stop
launchctl kill SIGTERM gui/$(id -u)/local.conductor
launchctl unload ~/Library/LaunchAgents/local.conductor.plist

# logs (startup, per-request timings; never prompts)
tail -f ~/Library/Logs/conductor/conductor.log

# health check
curl -s http://127.0.0.1:18686/healthz
```

To uninstall: `launchctl unload` the plist and delete it from
`~/Library/LaunchAgents/`.

If you prefer conductor to run continuously (auto-start at login and
auto-restart on crash), set `RunAtLoad` and `KeepAlive` to `true` in
the plist and reload it.
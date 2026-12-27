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
testdata/               recorded opencode requests
docs/                   design document and architecture diagram
```

## Status

Design draft only; no code implemented yet.

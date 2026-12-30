# Conductor: LLM orchestrator for opencode

Status: Phases 0–3 are implemented and verified end-to-end, 27 December 2026.

Conductor is a small local provider that lets a read-only orchestrator model
direct DeepSeek workers inside opencode. The design is based on the opencode
v2.7.0 source and the llama.cpp docs as of December 2026.

Target machine: MacBook with M1 Max and 32 GB of memory.

## 1. Goals

- Keep using the opencode TUI or desktop app.
- Swap the orchestrator between local and cloud models with `/models`.
- Do the real work on the free DeepSeek V4.1 Flash model.
- Keep the orchestrator strictly read-only.
- Leave llama.cpp and model loading to `llamactl`.

## 2. Architecture

![Conductor architecture](architecture.svg)

| Component | Role |
|---|---|
| **opencode** | Runs all sessions, tools and permission prompts |
| **Conductor** (new) | Provider on `127.0.0.1:18686`; calls the orchestrator model and applies the rules in section 4 |
| **llama.cpp router** | Serves Qwen4 on port 9931, managed by `llamactl` |
| **OpenCode Zen** | Serves DeepSeek to the workers, called by opencode |

**Conductor never calls DeepSeek.** The opencode docs say "Free-tier chat models
require OpenCode", so a separate program can't use the free model. Instead,
Conductor returns `subagent` calls and opencode runs the workers. This also
keeps opencode's permission prompts and shows each worker as a child session.

| Agent | Model | Can do |
|---|---|---|
| `conduct` | Qwen4 or cloud | Read and search files, start the other two |
| `worker` | DeepSeek free | Edit files; shell commands ask you first |
| `checker` | DeepSeek free | Read files, view git diffs; other shell commands ask you first |

The checker exists because the orchestrator has no shell, so it can't run tests
or see a diff. It also means a worker doesn't check its own work.

## 3. How a request flows

1. You send a request with `conductor/local` selected.
2. Qwen4 reads what it needs and splits the work into tasks.
3. Conductor checks each `subagent` call and passes it to opencode.
4. opencode runs the workers in the background, and each one reports back in a
   `<background-result>` message.
5. When all reports are in, Qwen4 starts the checker.
6. Qwen4 sends fixes back to a worker, or gives you the final answer.

## 4. Conductor's rules

| Rule | Behaviour |
|---|---|
| **Tool allowlist** | Only `read`, `glob`, `grep` and `subagent` reach the model; calls to anything else are rejected |
| **Call checking** | Agent must be `worker` or `checker`; model overrides are removed unless the model is listed in the configured `fallback_models` allowlist; a malformed call is retried once |
| **Task format** | Each task states its goal, files, constraints and how to verify it |
| **Parallel work** | Up to 3 workers; tasks listing the same files run one after another |
| **Waiting** | A duplicate `subagent` call for an outstanding task is dropped with a corrective message; everything else passes through untouched |
| **Review limit** | At most 3 fix rounds per session, tracked across requests, then it reports what's unresolved |
| **Pass-through** | Requests without the `subagent` tool, such as titles and compaction, go straight to the model |

### State

Worker status is rebuilt from the conversation opencode sends each time.
opencode identifies the session in the `x-opencode-session-id` header. A small
private file per session holds task titles and round counts, so restarts and
compaction don't lose them. The files live in
`$XDG_STATE_HOME/conductor/sessions/`, falling back to
`~/.local/state/conductor/sessions/`. Save failures are logged, not fatal.

Compaction strips the background tool results, but since opencode
v2.7.0 it also injects a checkpoint into a user message listing the
session's direct subagent sessions. conductor reads those entries
back, so running sessions still count toward the parallel-worker
limit. Exact-prompt duplicate matching cannot apply to
checkpoint-only entries, which carry no prompt. The round limit and
correction budget survive via the session state, and conversations
without a checkpoint (v2.6.7 and earlier) behave exactly as before.

### Failures

| Problem | Response |
|---|---|
| Model loading or waking up | Keep the connection alive and wait |
| Router not running | Clear error suggesting `llamactl service start` |
| Worker fails or is cancelled | Count it as finished and let the orchestrator decide |
| Free limit reached | Report it; the orchestrator may re-dispatch on a `fallback_models` model (e.g. local), but never switch to a paid model automatically |
| Port already in use | Exit with a clear error |

### Security

- Conductor listens on this Mac only, over plain HTTP with no API key.
- It rejects requests that come from web pages, so a site open in the browser
  can't send it prompts.
- It refuses to start on a network address without a token.
- Logs contain timings, token counts and decisions, never prompts.

## 5. Configuration

### llama.cpp

Running `init` again stops the router and resets any custom options you don't
pass again. The longer idle time stops the model unloading while workers run.
It has to be set here because `llamactl` passes it on the command line, which
overrides `models.ini`.

```bash
llamactl service init --sleep-idle-seconds 1800
```

In `models.ini`, remove any `mmproj` or `spec-*` lines from this section. They
use memory this Mac can't easily spare.

```ini
[ggml-org/Qwen4-35B-A3B-GGUF:Q4_K_M]
ctx-size = 65536
parallel = 1
cache-ram = 2048
no-mmproj = true
```

```bash
llamactl service start
```

This build keeps about 19.9 GiB in memory. Another 10.7 GiB is a lookup table
that llama.cpp reads from SSD by default.

### Conductor (`conductor.json`)

```json
{
  "listen": "127.0.0.1:18686",
  "profiles": {
    "local": {
      "base_url": "http://127.0.0.1:9931/v1",
      "model": "ggml-org/Qwen4-35B-A3B-GGUF:Q4_K_M",
      "params": { "temperature": 1.0, "top_p": 0.95, "top_k": 20 }
    },
    "astra": {
      "base_url": "https://opencode.ai/inference/openai/v1",
      "model": "gpt-6.3-astra",
      "api_key_env": "ZEN_API_KEY"
    }
  },
  "limits": { "parallel_workers": 3, "review_rounds": 3 },
  "fallback_models": ["local/qwen4-35b-a3b"]
}
```

`astra` is optional and paid. Leave it out of both files until you want it.

### opencode (`~/.config/opencode/opencode.jsonc`)

No `/connect` step is needed. After saving this, run `/models` and pick
`conductor/local`.

```jsonc
{
  "$schema": "https://opencode.ai/config.json",
  "model": "conductor/local",
  "providers": {
    "conductor": {
      "name": "Conductor (local)",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": { "baseURL": "http://127.0.0.1:18686/v1" },
      "models": {
        "local": {
          "capabilities": { "tools": true, "input": ["text"], "output": ["text"] },
          "limit": { "context": 65536, "output": 8192 }
        },
        "astra": {
          "capabilities": { "tools": true, "input": ["text"], "output": ["text"] },
          "limit": { "context": 272000, "output": 32000 }
        }
      }
    }
  },
  "agents": {
    "conduct": {
      "mode": "primary",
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

Both `worker` and `checker` deny `opencode_api`, the permission
opencode v2.7.0 added for Code Mode `opencode://` API requests
(creating sessions, submitting prompts, changing agents,
interrupting). Those requests bypass shell permission restrictions, so
the shell rules alone don't cover them. The `conduct` agent needs no
change: its wildcard deny already covers `opencode_api`.

### Phase 0 variant (no Conductor)

Add this provider beside `conductor` under `providers`, and set the top-level
`model` to `llamacpp/qwen4`. The agents stay the same.

```json
{
  "llamacpp": {
    "name": "llama.cpp router",
    "package": "@opencode/ai/providers/openai-compatible",
    "settings": { "baseURL": "http://127.0.0.1:9931/v1" },
    "models": {
      "qwen4": {
        "modelID": "ggml-org/Qwen4-35B-A3B-GGUF:Q4_K_M",
        "capabilities": { "tools": true, "input": ["text"], "output": ["text"] },
        "limit": { "context": 65536, "output": 8192 }
      }
    }
  }
}
```

## 6. Code layout

Go, standard library only, built as one binary, started by hand or on demand by launchd.

```text
conductor/
  main.go                 startup and shutdown
  internal/config/        config loading and checks
  internal/server/        /v1/models, /v1/chat/completions, streaming
  internal/upstream/      calls to llama.cpp or a cloud model
  internal/orchestrate/   the rules in section 4
  internal/state/         per-session plan file
  testdata/               recorded opencode requests (gitignored)
```

## 7. Implementation plan

| Phase | Work | Done when |
|---|---|---|
| **0. Config only** | Point opencode straight at the router, using the same three agents | Qwen4 delegates a real task, and memory and speed are acceptable |
| **1. Pass-through** | Streaming, profiles, cancellation, slow model loads | It behaves like phase 0, and `/models` can switch profiles |
| **2. Orchestration** | All the rules in section 4 | A 3-worker task finishes with one checker pass |
| **3. Robustness** | Tests for bad calls, failed workers, restarts, compaction and sleep | All pass on recorded opencode traffic |
| **4. Comparison** | About 10 real tasks with and without Conductor | You can see whether it's worth keeping |

Phase 0 needs no code. If it works well enough, you can stop there.

## 8. Risks

- **Memory is tight.** After loading Qwen4, roughly 4 GiB is left for context.
  Try a 49152 context first, then switch to Qwen3.6-35B-A3B `UD-IQ4_XS` from
  `unsloth/Qwen3.6-35B-A3B-GGUF`, which needs about 3.4 GiB less.
- **Qwen4 may be slow or delegate poorly.** Phase 0 tests both.
- **The free DeepSeek offer is temporary.** Moving to the paid version is a
  one-line change per agent.
- **opencode's `subagent` format may change.** Pin the version and rerun the
  recorded tests before upgrading.
- **Approved shell commands can change files,** even from the checker.
- **Workers send code to the cloud.** If this Mac holds company code, check that
  your employer allows it.

## 9. Sources

- opencode models and free tier: https://opencode.ai/docs/console/models/
- opencode providers: https://opencode.ai/docs/providers/
- opencode source: https://github.com/anomalyco/opencode (v2.7.0)
- llama.cpp server:
  https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md
- Qwen4 build: https://huggingface.co/ggml-org/Qwen4-35B-A3B-GGUF
- Qwen4 memory guide: https://unsloth.ai/docs/models/qwen4


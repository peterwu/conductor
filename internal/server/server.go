// Package server implements the OpenAI-compatible HTTP API that opencode
// talks to: /v1/models, /v1/chat/completions and streaming, plus the
// loopback-only security checks from the design (Origin rejection,
// token required on non-loopback binds).
package server
# Ashline Python SDK — WIP

The thin, metadata-only Python SDK probe. It will wrap official LLM SDK clients, propagate attribution context via `contextvars`, and emit events conforming to [`schema/event.v1.json`](../../schema/event.v1.json) to local JSONL or `stdout` with zero prompt/response capture and zero outbound network calls by default.

Implementation is tracked for Phase 1.

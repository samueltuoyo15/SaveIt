# Contributing to SaveIt

Thank you for wanting to contribute to SaveIt! We keep this codebase small, fast, and easy to maintain. Please read these rules before opening a Pull Request.

## Engineering Standards (No Slop)

1. **Get Approval Before Building New Features:** For any new feature, open an issue (or comment on an existing one) and wait for a green light before writing a PR. Unapproved feature PRs may be closed to keep the UI and codebase lean. Bug fixes and existing claimed issues are always welcome.
2. **Zero AI Slop / Zero Bloat:** Do not submit giant, auto-generated PRs, unused abstractions, wrapper-only helpers, or redundant fallbacks. Every line you add must earn its keep.
3. **Blazingly Fast & Memory-Safe:** SaveIt runs inside a tight container budget. Avoid heavy dependencies, keep frontend assets vanilla and minimal, and never load large payloads or spawn unbounded background processes.
4. **Clean, Well-Documented Code:**
   - Keep files focused and modular.
   - Add concise docstrings/comments explaining *why* non-obvious code exists (never comment every obvious line).
   - If your change alters architecture, caching, or runtime behavior, add or update an ADR in `docs/adr/`.
   - Do **not** use em-dashes anywhere in code, comments, or docs.
5. **Focused Tests Only:** Add targeted tests for real logic and edge cases (`go test ./...` must pass). No throwaway smoke-test slop.
6. **Small, Focused PRs:** One feature or fix per PR, with a clear description of what changed and how you verified it.

## Looking for Contributors: Chrome Extension

We are actively looking for someone to build an optimized, lightweight Manifest V3 Chromium extension for SaveIt (pure Vanilla JS, zero bundler bloat). Check out [Issue #2](https://github.com/samueltuoyo15/SaveIt/issues/2) to claim it!

## Local Setup

```bash
git clone https://github.com/samueltuoyo15/SaveIt.git
cd SaveIt
go test ./...
go run ./cmd/server/main.go
```

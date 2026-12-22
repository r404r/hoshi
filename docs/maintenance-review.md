# Maintenance Review

## Implemented

- Web conversation organization lives in `internal/webchat/organization.go`. Reads return detached snapshots, failed persistence does not commit in-memory changes, and HTTP handlers report persistence errors.
- Tool permissions are explicit: `chat`, `readonly` (default), and `full`. Full access is not a sandbox. Write, edit, and shell are only advertised and dispatched in full mode.
- Mutating tool calls run in model order. Failed tools retain diagnostic output; shell failures and cancellation return errors.
- Detached web service control verifies process identity before signaling. Missing service state is harmless. Windows uses process termination rather than unsupported interrupt signaling.

## Verification

- `go test ./...`
- `go test -race ./...`
- `go vet ./...`
- Windows amd64 and macOS arm64 builds with CGO disabled.
- Real-browser smoke test: page initialization and folder creation with isolated conversation state; isolated PTY smoke test observed the top notification area and harness menu.
- Regression tests cover detached organization snapshots, concurrent organization access, failed saves, serial tool execution, retained diagnostics, and refusal to signal an unrelated process.

Cross-compilation does not replace execution on Windows or macOS. Browser smoke testing does not constitute full responsive or visual acceptance testing.

## Remaining Work

- Web chat is bundled: the page is embedded in the binary and `/web` is built in.
- Isolated PTY confirmed notification rendering and the harness menu; complete visual acceptance during resize, selection and Vim browsing remains.
- Project-scoped Pi session discovery handles nested sessions and preserves ordinary flat IDs; regression tests reject escaping paths and symlinks. Continue checking real nested sessions when available.
- Run detached-service lifecycle tests on Windows and macOS. Identity checks deliberately refuse to stop a process they cannot verify.

Existing issue worktrees remain intact. This review does not mark their issues closed or imply a release has been published.

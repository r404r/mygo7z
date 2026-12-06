# Core task API for the desktop

Create one service with `core.Open(ctx, stateDir, limits)`. This locates the
bundled engine and checks its version. Use a dedicated application state
directory. Startup reports cleaned task IDs and blocked recovery issues.
For a validated record, the issue identifies the destination and staging
directory. A conflict on a particular file can also identify that file
and its backup. Blocked recovery retains the available files for inspection.
The state directory holds an exclusive process lock until `Close`.
Use `core.NewService` with a fake engine in Core tests.

Application startup checks the SHA-256 of the engine files beside the
resolved application executable before running `7z i`. Link with
`-X github.com/r404r/mygo7z/internal/engine.bundleSHA256=<hex>[,<hex>]`
using the final files, with lowercase hex and no spaces. Windows uses
the digest of `7z.exe` followed by the digest of `7z.dll`. Linux and
macOS use the digest of `7zz`. For signing, hash the signed engine bytes
before linking the app. The app uses the digests linked into its own
binary. Missing or invalid linked digests block startup before the probe.
Use `errors.Is` with `ErrEngineUnavailable`, `ErrEngineDigests`,
`ErrEngineIntegrity`, or `ErrEngineVersion` to classify startup errors.

The T0 development script `sh scripts/build-t0.sh [GOOS GOARCH]` injects
the digests of the binaries it installs. A plain `go build ./cmd/app`
compiles but cannot start archive tasks without linked digests. Tests and
development tools that supply their own bundle directory can call
`engine.OpenBundle(ctx, dir)`, which checks file presence and the
version banner. This explicit API is used by the interop corpus.

`Submit(ctx, Request)` takes a copy of the operation choices and queues one
of `List`, `Compress`, `Extract`, or `Test`. The context controls the task's
lifetime. Read `task.Snapshot()` from an appropriate UI timer to see its
state and latest progress. A percent of -1 means progress is unavailable.
`Snapshot.CurrentFile` may name a file from a verified compression or
extraction progress frame. It is cleared when only a percentage is known
and when the task leaves the running state. Show percentage alone if it
is empty. Integrity tests and listings can also have no current file.
`Done()` closes with a terminal result. `Wait(ctx)` reads the outcome from
any goroutine; its context can stop waiting independently.

One worker processes jobs in submission order. States are `Queued`,
`Running`, `Finalizing`, `Succeeded`, `Warning`, `Failed`, `Canceled` and
`TimedOut`. The default execution deadline starts when a task runs and
is 30 minutes. Pass a positive `Request.Timeout` to override it. Progress
from the subprocess is best effort.

`Cancel()` reports whether cancellation was accepted. A canceled queued
task completes immediately. For running tasks, wait for the terminal
outcome before treating cleanup as complete. During publication, cancel
returns false so the service can finish an atomic move or roll back.
Opening, rendering and returning to a usable desktop state are T4 tests.

Use `Outcome.State`, `Problem` and `Published` for messaging. A compression
warning carries the native exit code and available diagnostics, with
`Published == false`. `UnprocessedFiles` contains the explicitly selected
names that can be verified from counted engine warning blocks.
`UnprocessedFilesComplete` is true when all rows can be accounted for.
Unknown or obscured names and truncated output leave it false, even if
some file names are available. Structured paths that would disclose a
password are omitted. A password problem means the engine indicated a
password prompt or failure to decrypt. A damaged encrypted archive can
produce the same outcome. Treat archive entries as application data.
Use the returned diagnostic records for display or logs. They include
the task's engine version on the enclosing outcome, stage, exit code,
bounded redacted text and a truncation flag.

Set archive replacement explicitly. Extraction defaults to keeping
existing files. To ask for a soft size or count limit override, submit
again with `ConfirmBudget` set after the user confirms. Every attempt
repeats preflight and checks the current hard limits and available space.
Default soft limits are 2 GiB and 10,000 entries and default hard limits
are 8 GiB and 100,000 entries. These starting values leave room for ordinary
PoC fixtures and a 1 GiB workload. T5 should review them against its corpus.

Publication uses hard links and no-replace moves on the output volume.
A detected lack of hard-link support returns `HardLinksUnsupported`.
Archive replacement uses a same-volume rename. Extraction validates a
private snapshot and its staged output before recording destination paths,
backups and file identities. Publication starts only after the task log
and a separate pending record have been saved. Records larger than 128 MiB
return `RecoveryRecordTooLarge` before any destination change.

On restart, recovery rolls back an incomplete publication whose recorded
paths and file evidence still agree. A completed publication is kept.
If the task log is missing, the pending record reports the blocked task and
locates its workspace when ownership can be verified. Recovery then leaves
the destination and backups as found. The pending record is retired after
workspace cleanup, before removing the main log. Unknown evidence or later
edits block automatic recovery. Recovery can resume after a second
application interruption. Keep the destination and staging directories
idle during publication and recovery. Power-loss durability and native
Windows/macOS filesystem behavior require separate tests.

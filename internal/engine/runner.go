package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Version is the engine version pinned by the packaging manifest.
const Version = "26.06"

const defaultTimeout = 30 * time.Minute

var (
	ErrBundle  = errors.New("bundled 7-Zip engine is unavailable")
	ErrVersion = errors.New("bundled 7-Zip version check failed")
	ErrStart   = errors.New("could not start 7-Zip")
	ErrOutput  = errors.New("could not finish reading 7-Zip output")
)

var versionLine = regexp.MustCompile(`(?m)^7-Zip(?: \([a-z]+\))? ([0-9]+\.[0-9]+(?:\.[0-9]+)*)(?:[ \t\r\n]|$)`)

// Runner runs the version-checked engine next to the application executable.
type Runner struct {
	path    string
	timeout time.Duration
	tarSize int64 // When nonzero, read only the prepared TAR of this size.
}

// WithTimeout returns a copy whose individual engine invocations have the given
// deadline. A nonpositive value selects the default finite deadline.
func (r *Runner) WithTimeout(timeout time.Duration) *Runner {
	copy := *r
	copy.timeout = timeout
	return &copy
}

// Open locates and verifies the engine in the running application's bundle.
func Open(ctx context.Context) (*Runner, error) {
	app, err := os.Executable()
	if err != nil {
		return nil, ErrBundle
	}
	app, err = filepath.EvalSymlinks(app)
	if err != nil {
		return nil, ErrBundle
	}
	return OpenBundle(ctx, filepath.Dir(app))
}

// OpenBundle verifies the engine in an explicitly supplied bundle directory.
func OpenBundle(ctx context.Context, directory string) (*Runner, error) {
	name, err := engineName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, err
	}
	directory, err = pathArgument(directory)
	if err != nil {
		return nil, ErrBundle
	}
	r := &Runner{path: filepath.Join(directory, name)}
	if !isRegular(r.path) || (name == "7z.exe" && !isRegular(filepath.Join(directory, "7z.dll"))) {
		return nil, ErrBundle
	}

	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := r.run(probe, []string{"i", "-sccUTF-8", "-bso1", "-bse2", "-bsp0"}, "", Password{}, nil, nil)
	if err != nil {
		return nil, errors.Join(ErrVersion, err)
	}
	match := versionLine.FindStringSubmatch(result.Output)
	if len(match) != 2 {
		return nil, fmt.Errorf("%w: expected a 7-Zip %s banner", ErrVersion, Version)
	}
	if match[1] != Version {
		return nil, fmt.Errorf("%w: expected %s, found %s", ErrVersion, Version, match[1])
	}
	return r, nil
}

func engineName(goos, goarch string) (string, error) {
	switch goos + "/" + goarch {
	case "windows/amd64":
		return "7z.exe", nil
	case "linux/arm64", "darwin/arm64":
		return "7zz", nil
	default:
		return "", fmt.Errorf("%w for %s/%s", ErrBundle, goos, goarch)
	}
}

func isRegular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// Status is the outcome reported by 7-Zip or by the process adapter.
type Status uint8

const (
	StatusFailed Status = iota
	StatusSuccess
	StatusWarning
	StatusFatal
	StatusInvalidArguments
	StatusOutOfMemory
	StatusCanceled
	StatusTimedOut
)

func (s Status) String() string {
	switch s {
	case StatusSuccess:
		return "success"
	case StatusWarning:
		return "completed with warnings"
	case StatusFatal:
		return "fatal error"
	case StatusInvalidArguments:
		return "invalid arguments"
	case StatusOutOfMemory:
		return "out of memory"
	case StatusCanceled:
		return "canceled"
	case StatusTimedOut:
		return "timed out"
	default:
		return "failed"
	}
}

func statusForExitCode(code int) Status {
	switch code {
	case 0:
		return StatusSuccess
	case 1:
		return StatusWarning
	case 2:
		return StatusFatal
	case 7:
		return StatusInvalidArguments
	case 8:
		return StatusOutOfMemory
	case 255:
		return StatusCanceled
	default:
		return StatusFailed
	}
}

// Result contains redacted engine text. ExitCode is the child process exit
// code, or -1 if unavailable. Status includes failures in the adapter, such
// as an incomplete listing after a successful child exit.
// A truncated result contains only the start of its command output or diagnostics.
type Result struct {
	ExitCode                 int
	Status                   Status
	Output                   string
	Diagnostics              string
	Truncated                bool
	Failure                  FailureKind
	UnprocessedFiles         []string
	UnprocessedFilesComplete bool
}

// FailureKind records a known engine failure without making UI parse text.
type FailureKind uint8

const (
	FailureUnknown FailureKind = iota
	FailurePassword
	FailureSpace
)

func failureKind(code int, output, diagnostics string) FailureKind {
	if code == 255 && strings.Contains(output, "\nEnter password:") {
		return FailurePassword
	}
	if code == 2 {
		systemError := false
		for line := range strings.Lines(diagnostics) {
			line = strings.TrimSpace(line)
			switch line {
			case "Cannot open encrypted archive. Wrong password?":
				return FailurePassword
			case "No space left on device", "There is not enough space on the disk.":
				if systemError {
					return FailureSpace
				}
			default:
				if strings.HasPrefix(line, "ERROR: Data Error in encrypted file. Wrong password? :") ||
					strings.HasPrefix(line, "ERROR: CRC Failed in encrypted file. Wrong password? :") ||
					(strings.HasPrefix(line, "ERROR: ") && strings.HasSuffix(line, " : Cannot open encrypted archive. Wrong password?")) {
					return FailurePassword
				}
			}
			if line != "" {
				systemError = line == "System ERROR:"
			}
		}
	}
	return FailureUnknown
}

// ExitError identifies an engine-reported nonzero exit, including warnings.
type ExitError struct {
	Code   int
	Status Status
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("7-Zip %s (exit %d)", e.Status, e.Code)
}

// ProgressFunc receives a percentage on a worker separate from the engine pipes.
// A slow consumer may miss frames. An in-flight callback may finish after the
// operation returns, so callbacks should return promptly.
type ProgressFunc func(percent int)

// ProgressUpdate reports the same percentage and an optional verified file.
type ProgressUpdate struct {
	Percent     int
	CurrentFile string
}

type ProgressUpdateFunc func(ProgressUpdate)

type runObservation struct {
	progress     ProgressUpdateFunc
	fileAction   string
	files        map[string]struct{}
	warningPaths map[string]struct{}
	binaryOutput io.Writer // Only for a byte stream on stdout, with no console text.
}

func (r *Runner) run(ctx context.Context, args []string, dir string, password Password, progress ProgressFunc, stdout *limitedOutput) (Result, error) {
	return r.runObserved(ctx, args, dir, password, progress, stdout, runObservation{})
}

func (r *Runner) runObserved(ctx context.Context, args []string, dir string, password Password, progress ProgressFunc, stdout *limitedOutput, observe runObservation) (Result, error) {
	result := Result{ExitCode: -1, Status: StatusFailed}
	if r == nil || r.path == "" {
		return result, ErrBundle
	}
	if stdout == nil {
		stdout = &limitedOutput{limit: consoleLimit}
	}
	timeout := r.timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var consumer ProgressUpdateFunc
	if progress != nil || observe.progress != nil {
		consumer = func(update ProgressUpdate) {
			if observe.progress != nil {
				observe.progress(update)
			}
			if progress != nil {
				progress(update.Percent)
			}
		}
	}
	publish, finish := progressRelay(consumer)
	stderr := diagnosticOutput{output: limitedOutput{limit: consoleLimit}, reportProgress: publish}
	if observe.progress != nil && len(observe.files) != 0 {
		stderr.currentFile = func(tail string) string {
			name := progressFile(tail, observe.fileAction)
			if _, verified := observe.files[name]; verified {
				return password.PublicFileName(name)
			}
			return ""
		}
	}

	cmd := exec.CommandContext(ctx, r.path, args...)
	cmd.Dir = dir
	// A nil Stdin connects the child to the null device.
	cmd.Stdout = stdout
	if observe.binaryOutput != nil {
		cmd.Stdout = observe.binaryOutput
	}
	cmd.Stderr = &stderr
	cmd.WaitDelay = 200 * time.Millisecond
	err := runCommand(cmd)
	stderr.flush()
	finish()

	result.Output = password.redact(stdout.text())
	result.Diagnostics = password.redact(stderr.output.text())
	result.Truncated = stdout.truncated || stderr.output.truncated
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	if err == nil {
		result.Status = StatusSuccess
		return result, nil
	}
	if cause := ctx.Err(); cause != nil {
		result.Status = StatusCanceled
		if errors.Is(cause, context.DeadlineExceeded) {
			result.Status = StatusTimedOut
		}
		return result, cause
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		result.Failure = failureKind(result.ExitCode, stdout.text(), stderr.output.text())
		result.Status = statusForExitCode(result.ExitCode)
		if result.Status == StatusWarning && observe.warningPaths != nil {
			result.UnprocessedFiles, result.UnprocessedFilesComplete = warningFiles(
				stdout.text(), result.Truncated, observe.warningPaths, password,
			)
		}
		return result, &ExitError{Code: result.ExitCode, Status: result.Status}
	}
	if cmd.ProcessState == nil {
		return result, ErrStart
	}
	return result, ErrOutput
}

// Password keeps the password value out of formatted options and results.
type Password struct {
	value string
}

// NewPassword prepares a password for an engine request.
func NewPassword(value string) Password {
	return Password{value: value}
}

func (Password) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "[REDACTED]")
}

func (p Password) redact(text string) string {
	if p.value == "" {
		return text
	}
	quoted := strconv.Quote(p.value)
	return strings.NewReplacer(
		"-p"+p.value, "[REDACTED]",
		"-p"+quoted, "[REDACTED]",
		p.value, "[REDACTED]",
		quoted[1:len(quoted)-1], "[REDACTED]",
	).Replace(text)
}

package ui

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/r404r/mygo7z/internal/core"
)

type promptKind int

const (
	promptNone promptKind = iota
	promptOverwrite
	promptBudget
)

type actionResult int

const (
	actionRejected actionResult = iota
	actionPrompt
	actionSubmitted
)

const (
	keepExistingLabel = "Keep existing files"
	replaceLabel      = "Replace existing files"
	renameNewLabel    = "Rename extracted files"
	renameOldLabel    = "Rename existing files"
)

func operationName(op core.Operation) string {
	switch op {
	case core.List:
		return "List"
	case core.Compress:
		return "Compress"
	case core.Extract:
		return "Extract"
	case core.Test:
		return "Test"
	default:
		return "Task"
	}
}

func problemText(problem core.Problem) string {
	switch problem {
	case core.InvalidRequest:
		return "The request is not valid."
	case core.EngineFailure:
		return "The archive engine reported a failure."
	case core.PasswordIssue:
		return "The password was not accepted, or the encrypted data is damaged."
	case core.UnsafeArchive:
		return "The archive was rejected before files were written."
	case core.QuotaExceeded:
		return "The archive is larger than the allowed limit."
	case core.ConfirmationNeeded:
		return "This archive is larger than the usual limit."
	case core.InsufficientSpace:
		return "There is not enough free space. No files were published."
	case core.TargetExists:
		return "An existing file was kept."
	case core.PublicationFailed:
		return "The result could not be saved."
	case core.HardLinksUnsupported:
		return "This volume does not support the required file links. Existing files were kept."
	case core.RecoveryRecordTooLarge:
		return "The recovery record is too large. No files were changed."
	case core.RecoveryNeeded:
		return "Recovery is needed. Saved files were kept for inspection."
	default:
		return "The task failed."
	}
}

func recoveryStateText(state string) string {
	switch state {
	case "unverified_record":
		return "The recovery record could not be verified."
	case "publication_evidence_changed":
		return "Files changed after the interrupted save."
	case "rollback_incomplete":
		return "Rollback did not finish."
	case "":
		return ""
	default:
		return "Recovery needs inspection."
	}
}

// describeTask renders a non-terminal snapshot. current is empty until
// progressDetails supplies a file name.
func describeTask(snap core.Snapshot, current string, cancelAsked, accepted bool) string {
	name := operationName(snap.Operation)
	if cancelAsked && !accepted {
		return name + " is finishing. Cancellation was not accepted."
	}
	if cancelAsked {
		return name + " is canceling. Waiting for cleanup."
	}
	switch snap.State {
	case core.Queued:
		return name + " is queued."
	case core.Finalizing:
		return name + " is finishing."
	case core.Running:
		if current != "" {
			if snap.Percent < 0 {
				return fmt.Sprintf("%s is working on %s. Progress is unavailable.", name, oneLine(current))
			}
			return fmt.Sprintf("%s is working on %s. %d%%.", name, oneLine(current), snap.Percent)
		}
		if snap.Percent < 0 {
			return name + " is working. Progress is unavailable."
		}
		return fmt.Sprintf("%s is working. %d%%.", name, snap.Percent)
	default:
		return name + " is working. Progress is unavailable."
	}
}

// describeOutcome renders a terminal result. Known files are listed even when
// complete is false; that wording says the list was not fully reported.
func describeOutcome(out core.Outcome, files []string, complete bool) (string, []string) {
	name := operationName(out.Operation)
	switch out.State {
	case core.Succeeded:
		switch out.Operation {
		case core.Compress:
			return name + " succeeded. The archive was saved.", nil
		case core.Extract:
			return name + " succeeded. Files were saved.", nil
		case core.Test:
			return name + " succeeded. The archive is intact.", nil
		case core.List:
			if len(out.Entries) == 0 {
				return name + " succeeded. The archive has no entries.", nil
			}
			return name + " succeeded.", nil
		default:
			return name + " succeeded.", nil
		}
	case core.Warning:
		status := name + " completed with warnings."
		if !out.Published {
			status += " Nothing was published."
		}
		lines := fileLines(files)
		if !complete {
			return status + " The list of unprocessed files was not fully reported.", lines
		}
		if len(lines) == 0 {
			return status + " Every selected file was processed.", nil
		}
		return status + fmt.Sprintf(" %d files were not processed.", len(lines)), lines
	case core.Failed:
		return name + " failed. " + problemText(out.Problem), nil
	case core.Canceled:
		return name + " canceled. Cleanup is complete.", nil
	case core.TimedOut:
		return name + " timed out. Cleanup is complete.", nil
	default:
		return name + " finished.", nil
	}
}

func fileLines(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	lines := make([]string, len(files))
	for i, file := range files {
		lines[i] = oneLine(file)
	}
	return lines
}

func startupReport(recovery core.Recovery, openErr error) (status string, lines []string, blocked bool) {
	if openErr == nil {
		switch len(recovery.Cleaned) {
		case 0:
			return "Ready.", nil, false
		case 1:
			status = "Recovered 1 interrupted task."
		default:
			status = fmt.Sprintf("Recovered %d interrupted tasks.", len(recovery.Cleaned))
		}
		for _, id := range recovery.Cleaned {
			lines = append(lines, "Task "+id)
		}
		return status, lines, false
	}
	if len(recovery.Issues) == 0 && len(recovery.Blocked) == 0 {
		return "Archive tasks could not start.", nil, true
	}
	status = "Recovery is blocked. Archive tasks are unavailable."
	if len(recovery.Issues) == 0 {
		for _, id := range recovery.Blocked {
			lines = append(lines, "Task "+id)
		}
		return status, lines, true
	}
	for _, issue := range recovery.Issues {
		if issue.ID != "" {
			lines = append(lines, "Task "+issue.ID)
		}
		if text := recoveryStateText(issue.State); text != "" {
			lines = append(lines, text)
		}
		if issue.Destination != "" {
			lines = append(lines, "Destination: "+issue.Destination)
		}
		if issue.Workspace != "" {
			lines = append(lines, "Workspace: "+issue.Workspace)
		}
		if issue.Target != "" {
			lines = append(lines, "Target: "+issue.Target)
		}
		if issue.Backup != "" {
			lines = append(lines, "Backup: "+issue.Backup)
		}
	}
	return status, lines, true
}

func submitStatus(err error) string {
	if errors.Is(err, core.ErrBusy) || errors.Is(err, core.ErrClosed) {
		return "Archive tasks are unavailable."
	}
	return "The request is not valid."
}

func overwriteBody(overwrite core.Overwrite) (title, body string) {
	switch overwrite {
	case core.Replace:
		return "Replace existing files?", "Existing files with the same names will be replaced. The app cannot undo that."
	case core.RenameIncoming:
		return "Rename extracted files?", "Extracted files will take a new name when a file already exists."
	case core.RenameExisting:
		return "Rename existing files?", "Existing files will be renamed when an extracted file uses the same name."
	default:
		return "Keep existing files?", "Existing files stay in place."
	}
}

func validPassword(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsAny(value, "\x00\b\r\n")
}

func validLevel(level int) bool {
	switch level {
	case 0, 1, 3, 5, 7, 9:
		return true
	default:
		return false
	}
}

func formatSize(size *uint64) string {
	if size == nil {
		return "—"
	}
	raw := strconv.FormatUint(*size, 10)
	if len(raw) <= 3 {
		return raw
	}
	pad := len(raw) % 3
	if pad == 0 {
		pad = 3
	}
	var b strings.Builder
	b.WriteString(raw[:pad])
	for i := pad; i < len(raw); i += 3 {
		b.WriteByte(',')
		b.WriteString(raw[i : i+3])
	}
	return b.String()
}

func oneLine(value string) string {
	value = strings.ReplaceAll(value, "\r", " ")
	return strings.ReplaceAll(value, "\n", " ")
}

func rowsFrom(entries []core.Entry) []Row {
	rows := make([]Row, len(entries))
	for i, entry := range entries {
		modified := ""
		if entry.Properties != nil {
			modified = oneLine(entry.Properties["Modified"])
		}
		if modified == "" {
			modified = "—"
		}
		rows[i] = Row{
			Name:     oneLine(entry.Path),
			Size:     formatSize(entry.Size),
			Packed:   formatSize(entry.PackedSize),
			Modified: modified,
		}
	}
	return rows
}

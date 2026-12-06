package ui

import "github.com/r404r/mygo7z/internal/core"

// progressDetails is the only UI reader for Snapshot.CurrentFile,
// Outcome.UnprocessedFiles, and Outcome.UnprocessedFilesComplete.
// An empty current file means the snapshot has only a percentage, or none.
// files is a detached copy and may be partial. complete is false when Core
// could not account for every unprocessed path.
func progressDetails(snap core.Snapshot, out *core.Outcome) (current string, files []string, complete bool) {
	if out != nil {
		return "", append([]string(nil), out.UnprocessedFiles...), out.UnprocessedFilesComplete
	}
	return snap.CurrentFile, nil, false
}

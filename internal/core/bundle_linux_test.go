//go:build linux && arm64

package core

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/r404r/mygo7z/internal/engine"
)

// Compile this test binary with the application linker contract and place
// it beside its engine. core.Open takes the normal application startup path.
func TestT6LinkedBundle(t *testing.T) {
	mode := os.Getenv("MYGO7Z_TEST_LINKED_BUNDLE")
	if mode == "" {
		t.Skip("requires an isolated linked test binary beside its engine")
	}
	want := map[string]error{
		"native": nil, "missing": ErrEngineUnavailable, "modified": ErrEngineIntegrity,
		"version": ErrEngineVersion, "no-digests": ErrEngineDigests,
	}
	expected, ok := want[mode]
	if !ok {
		t.Fatalf("unknown linked test case %q", mode)
	}
	dir := t.TempDir()
	service, _, err := Open(t.Context(), filepath.Join(dir, "state"), Limits{})
	if !errors.Is(err, expected) || (service == nil) != (expected != nil) {
		t.Fatalf("core.Open returned %v, expected %v", err, expected)
	}
	t.Logf("linked application startup: %s, outcome=%v", mode, err)
	if expected != nil {
		return
	}
	defer service.Close()

	const input = "已校验 🌱.txt"
	const payload = "native linked bundle round trip"
	writeFile(t, filepath.Join(dir, input), payload)
	archive := filepath.Join(dir, "out.7z")
	dest := filepath.Join(dir, "extracted")
	for _, request := range []Request{
		{Operation: Compress, Archive: archive, SourceDir: dir, Inputs: []string{input}},
		{Operation: List, Archive: archive},
		{Operation: Test, Archive: archive},
		{Operation: Extract, Archive: archive, Destination: dest},
	} {
		out := wait(t, submit(t, service, request))
		if out.State != Succeeded || out.EngineVersion != engine.Version {
			t.Fatalf("%s using linked bundle: %#v", request.Operation, out)
		}
	}
	if contents(t, filepath.Join(dest, input)) != payload {
		t.Fatal("linked bundle did not reproduce the input bytes")
	}
	t.Log("linked native 7-Zip 26.06 passed create, list, test and extract")
}

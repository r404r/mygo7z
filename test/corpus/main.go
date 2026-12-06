// Command corpus generates and independently checks the T5 synthetic inputs.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/r404r/mygo7z/internal/core"
	"github.com/r404r/mygo7z/internal/engine"
)

//go:embed cases.json
var recipe []byte

const samplePassword = "mygo7z-t5-fixture-only"

type caseSpec struct {
	ID        string            `json:"id"`
	Inbound   string            `json:"inbound"`
	Outbound  string            `json:"outbound"`
	Method    string            `json:"method"`
	Solid     string            `json:"solid"`
	Encrypted bool              `json:"encrypted"`
	Volume    string            `json:"volume"`
	Items     map[string]string `json:"items"`
}

func (c caseSpec) password() string {
	if c.Encrypted {
		return samplePassword
	}
	return ""
}

type direction struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type caseResult struct {
	ID              string          `json:"id"`
	InboundFormat   string          `json:"inboundFormat"`
	OutboundFormat  string          `json:"outboundFormat"`
	SourceFiles     int             `json:"sourceFiles"`
	SourceDirs      int             `json:"sourceDirectories"`
	SourceBytes     int64           `json:"sourceBytes"`
	InboundProfile  archiveProfile  `json:"inboundProfile"`
	InnerProfile    *archiveProfile `json:"innerProfile,omitempty"`
	OutboundProfile archiveProfile  `json:"outboundProfile"`
	VolumeFiles     []treeEntry     `json:"volumeFiles,omitempty"`
	HeaderProtected bool            `json:"headerProtected,omitempty"`
	Fixture         direction       `json:"fixture"`
	Inbound         direction       `json:"officialToCore"`
	Outbound        direction       `json:"coreToOfficial"`
}

func verdict(err error) direction {
	if err != nil {
		return direction{Status: "FAIL", Detail: err.Error()}
	}
	return direction{Status: "PASS"}
}

func main() {
	args := os.Args[1:]
	switch {
	case len(args) == 2 && args[0] == "large":
		result, err := generateLarge(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		json.NewEncoder(os.Stdout).Encode(result)
	case len(args) >= 3 && args[0] == "run":
		status, err := runSuite(args[1], args[2], args[3:])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(status)
	default:
		fmt.Fprintln(os.Stderr, "Usage: corpus run BUNDLE NEW_OUTPUT_DIR [CASE_ID...] | corpus large NEW_FILE")
		os.Exit(2)
	}
}

func runSuite(bundle, output string, ids []string) (int, error) {
	var specs []caseSpec
	if err := json.Unmarshal(recipe, &specs); err != nil {
		return 2, err
	}
	missing := slices.Clone(ids)
	for _, spec := range specs {
		missing = slices.DeleteFunc(missing, func(id string) bool { return id == spec.ID })
	}
	if len(missing) != 0 {
		return 2, fmt.Errorf("unknown cases: %v", missing)
	}
	output, err := filepath.Abs(output)
	if err != nil {
		return 2, err
	}
	bundle, err = filepath.Abs(bundle)
	if err != nil {
		return 2, err
	}
	runner, err := engine.OpenBundle(context.Background(), bundle)
	if err != nil {
		return 2, err
	}
	binary := "7zz"
	if runtime.GOOS == "windows" {
		binary = "7z.exe"
	}
	executable := filepath.Join(bundle, binary)
	size, checksum, err := fileHash(executable)
	if err != nil {
		return 2, err
	}
	if err := os.Mkdir(output, 0o700); err != nil {
		return 2, fmt.Errorf("create a new run directory: %w", err)
	}
	environment := struct {
		Platform string     `json:"platform"`
		Go       string     `json:"go"`
		Version  string     `json:"engineVersion"`
		Binary   treeEntry  `json:"engineBinary"`
		Recipe   []caseSpec `json:"recipe"`
	}{runtime.GOOS + "/" + runtime.GOARCH, runtime.Version(), engine.Version,
		treeEntry{executable, "file", size, checksum}, specs}
	if err := writeJSON(filepath.Join(output, "environment.json"), environment); err != nil {
		return 2, err
	}
	var results []caseResult
	officialPassed, inboundPassed, outboundPassed := 0, 0, 0
	for _, spec := range specs {
		if len(ids) != 0 && !slices.Contains(ids, spec.ID) {
			continue
		}
		result := runCase(spec, runner, executable, filepath.Join(output, spec.ID))
		results = append(results, result)
		if result.Fixture.Status == "PASS" {
			officialPassed++
		}
		if result.Inbound.Status == "PASS" {
			inboundPassed++
		}
		if result.Outbound.Status == "PASS" {
			outboundPassed++
		}
		fmt.Printf("%s\t%s\t%s\t%s\t%s\t%s\n", result.ID, result.InboundFormat, result.OutboundFormat,
			result.Fixture.Status, result.Inbound.Status, result.Outbound.Status)
	}
	if err := writeJSON(filepath.Join(output, "results.json"), results); err != nil {
		return 2, err
	}
	fmt.Printf("cases=%d official-controls=%d inbound-pass=%d outbound-pass=%d\n",
		len(results), officialPassed, inboundPassed, outboundPassed)
	if inboundPassed != len(results) || outboundPassed != len(results) {
		return 1, fmt.Errorf("interop has failures, see %s", filepath.Join(output, "results.json"))
	}
	return 0, nil
}

func runCase(spec caseSpec, runner *engine.Runner, executable, root string) caseResult {
	result := caseResult{ID: spec.ID, InboundFormat: spec.Inbound, OutboundFormat: spec.Outbound,
		Inbound: direction{Status: "NOT_RUN"}, Outbound: direction{Status: "NOT_RUN"}}
	c := nativeCLI{engine: executable, evidence: filepath.Join(root, "evidence")}
	failFixture := func(err error) caseResult {
		result.Fixture = verdict(err)
		return result
	}
	if err := os.MkdirAll(c.evidence, 0o700); err != nil {
		return failFixture(err)
	}
	source := filepath.Join(root, "source")
	if err := makeSource(spec, source); err != nil {
		return failFixture(err)
	}
	expected, err := readTree(source)
	if err != nil {
		return failFixture(err)
	}
	if err := writeJSON(filepath.Join(c.evidence, "source-tree.json"), expected); err != nil {
		return failFixture(err)
	}
	for _, e := range expected {
		if e.Kind == "directory" {
			result.SourceDirs++
		} else {
			result.SourceFiles++
			result.SourceBytes += e.Bytes
		}
	}
	children, err := os.ReadDir(source)
	if err != nil {
		return failFixture(err)
	}
	var inputs []string
	for _, child := range children {
		inputs = append(inputs, child.Name())
	}

	archive, inner, fixtureErr := c.makeInbound(spec, source, inputs)
	if fixtureErr == nil {
		fixtureErr = c.verifyInbound(spec, archive, inner, &result, expected)
	}
	result.Fixture = verdict(fixtureErr)
	service, report, err := core.NewService(runner, filepath.Join(root, "core-state"), core.Limits{})
	if err != nil {
		detail := fmt.Errorf("open Core service: %w, recovery: %+v", err, report)
		if fixtureErr == nil {
			result.Inbound = verdict(detail)
		}
		result.Outbound = verdict(detail)
		return result
	}
	defer service.Close()
	password := core.NewPassword(spec.password())
	if fixtureErr == nil {
		dest := filepath.Join(root, "core-extracted")
		req := core.Request{Operation: core.Extract, Archive: archive, Destination: dest, Password: password}
		outcomeErr := runCore(service, req, filepath.Join(c.evidence, "core-extract.json"), spec.Encrypted)
		treeErr := verifyTree(dest, expected, filepath.Join(c.evidence, "core-extracted-tree.json"))
		result.Inbound = verdict(errors.Join(outcomeErr, treeErr))
	}
	result.Outbound = verdict(runOutbound(spec, expected, inputs, source, c, service, &result))
	return result
}

func runOutbound(spec caseSpec, expected []treeEntry, inputs []string, source string, c nativeCLI, service *core.Service, result *caseResult) error {
	root := filepath.Dir(c.evidence)
	archive := filepath.Join(root, "core."+spec.Outbound)
	req := core.Request{Operation: core.Compress,
		Archive: archive, SourceDir: source, Inputs: inputs, Format: core.Format(spec.Outbound),
		EncryptHeaders: spec.Encrypted, Password: core.NewPassword(spec.password())}
	if err := runCore(service, req, filepath.Join(c.evidence, "core-compress.json"), spec.Encrypted); err != nil {
		return err
	}
	profile, err := c.inspect("core-outbound-list", archive, spec.password())
	result.OutboundProfile = profile
	if err != nil {
		return err
	}
	if !slices.Contains(profile.Types, spec.Outbound) {
		return fmt.Errorf("Core output type %s not found in %+v", spec.Outbound, profile)
	}
	dest := filepath.Join(root, "official-extracted")
	if err := c.testAndExtract("core-outbound", archive, dest, spec.password()); err != nil {
		return err
	}
	return verifyTree(dest, expected, filepath.Join(c.evidence, "official-extracted-tree.json"))
}

type coreCall struct {
	Operation       core.Operation    `json:"operation"`
	Archive         string            `json:"archive"`
	SourceDir       string            `json:"sourceDirectory,omitempty"`
	Inputs          []string          `json:"inputs,omitempty"`
	Destination     string            `json:"destination,omitempty"`
	Format          core.Format       `json:"requestedFormat,omitempty"`
	FixturePassword bool              `json:"fixturePassword"`
	EncryptHeaders  bool              `json:"encryptHeaders,omitempty"`
	State           core.State        `json:"state"`
	Problem         core.Problem      `json:"problem,omitempty"`
	Published       bool              `json:"published"`
	Diagnostics     []core.Diagnostic `json:"diagnostics,omitempty"`
	Error           string            `json:"error,omitempty"`
}

func runCore(service *core.Service, req core.Request, evidence string, fixturePassword bool) error {
	req.Timeout = time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), req.Timeout+time.Second)
	defer cancel()
	var outcome core.Outcome
	task, err := service.Submit(ctx, req)
	if err == nil {
		outcome, err = task.Wait(ctx)
	}
	if err == nil && (outcome.State != core.Succeeded || !outcome.Published) {
		var steps []string
		for _, d := range outcome.Diagnostics {
			steps = append(steps, fmt.Sprintf("%s=%d", d.Stage, d.ExitCode))
		}
		err = fmt.Errorf("Core %s returned %s/%s published=%t (%s)",
			req.Operation, outcome.State, outcome.Problem, outcome.Published, strings.Join(steps, ", "))
	}
	d := coreCall{Operation: req.Operation, Archive: req.Archive, SourceDir: req.SourceDir,
		Inputs: req.Inputs, Destination: req.Destination, Format: req.Format,
		FixturePassword: fixturePassword, EncryptHeaders: req.EncryptHeaders,
		State: outcome.State, Problem: outcome.Problem, Published: outcome.Published, Diagnostics: outcome.Diagnostics}
	if err != nil {
		d.Error = err.Error()
	}
	return errors.Join(err, writeJSON(evidence, d))
}

package main

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type nativeCLI struct{ engine, evidence string }

type cliResult struct {
	Directory string   `json:"directory"`
	Engine    string   `json:"engine"`
	Arguments []string `json:"arguments"`
	ExitCode  int      `json:"exitCode"`
}

type archiveProfile struct {
	Types    []string  `json:"types"`
	Methods  []string  `json:"methods,omitempty"`
	Solid    []string  `json:"solid,omitempty"`
	ZIPNames []zipName `json:"zipNames,omitempty"`
	GzipCM   *uint8    `json:"gzipCompressionMethodByte,omitempty"`
}

type zipName struct {
	Path   string `json:"path"`
	UTF8   bool   `json:"utf8Flag"`
	Method uint16 `json:"methodCode"`
}

func (c nativeCLI) run(label, dir, op, password string, args ...string) ([]byte, int, error) {
	switches := []string{op, "-y", "-sccUTF-8", "-scsUTF-8", "-spd", "-bso1", "-bse2", "-bsp0"}
	if password != "" {
		switches = append(switches, "-p"+password)
	}
	switches = append(switches, args...)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.engine, switches...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	exit := -1
	if cmd.ProcessState != nil {
		exit = cmd.ProcessState.ExitCode()
	}
	arguments := slices.Clone(switches)
	if password != "" {
		arguments[8] = "-p[fixture-password]"
	}
	record := cliResult{Directory: dir, Engine: c.engine, Arguments: arguments, ExitCode: exit}
	prefix := filepath.Join(c.evidence, label)
	if err := writeJSON(prefix+".command.json", record); err != nil {
		return nil, exit, err
	}
	if err := os.WriteFile(prefix+".stdout", out, 0o600); err != nil {
		return nil, exit, err
	}
	if err := os.WriteFile(prefix+".stderr", []byte(stderr.String()), 0o600); err != nil {
		return nil, exit, err
	}
	if runErr != nil {
		return out, exit, fmt.Errorf("official %s failed with exit %d, see %s.stderr: %w", label, exit, prefix, runErr)
	}
	return out, exit, nil
}

func (c nativeCLI) inspect(label, archive, password string) (archiveProfile, error) {
	out, _, err := c.run(label, "", "l", password, "-slt", "--", archive)
	if err != nil {
		return archiveProfile{}, err
	}
	var profile archiveProfile
	for line := range strings.Lines(string(out)) {
		key, value, ok := strings.Cut(strings.TrimRight(line, "\r\n"), " = ")
		if !ok {
			continue
		}
		switch key {
		case "Type":
			addUnique(&profile.Types, value)
		case "Method":
			for _, method := range strings.Fields(value) {
				addUnique(&profile.Methods, method)
			}
		case "Solid":
			addUnique(&profile.Solid, value)
		}
	}
	if slices.Contains(profile.Types, "gzip") {
		file, err := os.Open(archive)
		if err != nil {
			return profile, err
		}
		var fixed [3]byte
		_, err = io.ReadFull(file, fixed[:])
		file.Close()
		if err != nil || fixed[0] != 0x1f || fixed[1] != 0x8b || fixed[2] != 8 {
			return profile, fmt.Errorf("invalid GZIP Deflate header in %s: %x (%v)", archive, fixed, err)
		}
		profile.GzipCM = &fixed[2]
		addUnique(&profile.Methods, "Deflate")
	}
	if slices.Contains(profile.Types, "zip") {
		reader, err := zip.OpenReader(archive)
		if err != nil {
			return profile, err
		}
		defer reader.Close()
		for _, f := range reader.File {
			profile.ZIPNames = append(profile.ZIPNames, zipName{f.Name, f.Flags&(1<<11) != 0, f.Method})
		}
	}
	return profile, nil
}

func addUnique(values *[]string, value string) {
	if !slices.Contains(*values, value) {
		*values = append(*values, value)
	}
}

func (p archiveProfile) methodIs(want string) bool {
	for _, method := range p.Methods {
		name, _, _ := strings.Cut(method, ":")
		if strings.EqualFold(name, want) {
			return true
		}
	}
	return false
}

func (c nativeCLI) makeInbound(spec caseSpec, source string, inputs []string) (archive, inner string, err error) {
	parent := filepath.Dir(source)
	archive = filepath.Join(parent, "official."+spec.Inbound)
	flags := []string{"-t" + spec.Inbound}
	switch spec.Inbound {
	case "7z":
		flags = append(flags, "-m0="+spec.Method, "-ms="+spec.Solid)
		if spec.Encrypted {
			flags = append(flags, "-mhe=on")
		}
		if spec.Volume != "" {
			flags = append(flags, "-v"+spec.Volume)
		}
	case "zip":
		flags = append(flags, "-mm="+spec.Method, "-mcu=on")
	case "tar.gz":
		inner = filepath.Join(parent, "payload.tar")
		args := append([]string{"-ttar", "--", inner}, inputs...)
		if _, _, err := c.run("official-create-inner", source, "a", "", args...); err != nil {
			return archive, inner, err
		}
		if err := os.Chtimes(inner, fixtureTime, fixtureTime); err != nil {
			return archive, inner, err
		}
		_, _, err = c.run("official-create", parent, "a", "", "-tgzip", "-mx=5", "--", archive, filepath.Base(inner))
		return archive, inner, err
	}
	args := append(append(flags, "--", archive), inputs...)
	_, _, err = c.run("official-create", source, "a", spec.password(), args...)
	if spec.Volume != "" {
		archive += ".001"
	}
	return archive, inner, err
}

func (c nativeCLI) testAndExtract(label, archive, dest, password string) error {
	if _, _, err := c.run(label+"-test", "", "t", password, "--", archive); err != nil {
		return err
	}
	_, _, err := c.run(label+"-extract", "", "x", password, "-o"+dest, "--", archive)
	return err
}

func (c nativeCLI) verifyInbound(spec caseSpec, archive, inner string, result *caseResult, expected []treeEntry) error {
	profile, err := c.inspect("official-inbound-list", archive, spec.password())
	result.InboundProfile = profile
	if err != nil {
		return err
	}
	format := spec.Inbound
	if format == "tar.gz" {
		format = "gzip"
	}
	if !slices.Contains(profile.Types, format) || (spec.Method != "" && !profile.methodIs(spec.Method)) {
		return fmt.Errorf("generated %s/%s not confirmed by listing: %+v", format, spec.Method, profile)
	}
	if spec.Solid != "" {
		sign := "-"
		if spec.Solid == "on" {
			sign = "+"
		}
		if !slices.Contains(profile.Solid, sign) {
			return fmt.Errorf("solid=%s not confirmed: %+v", spec.Solid, profile)
		}
	}
	if spec.Inbound == "zip" {
		for _, name := range profile.ZIPNames {
			if strings.ContainsFunc(name.Path, func(r rune) bool { return r > 127 }) && !name.UTF8 {
				return fmt.Errorf("non-ASCII ZIP path %q has no UTF-8 flag", name.Path)
			}
		}
	}
	if spec.Volume != "" {
		volumes, err := filepath.Glob(strings.TrimSuffix(archive, ".001") + ".[0-9][0-9][0-9]")
		if err != nil || len(volumes) < 2 {
			return fmt.Errorf("expected more than one volume: %v (%v)", volumes, err)
		}
		for _, volume := range volumes {
			size, sum, err := fileHash(volume)
			if err != nil {
				return err
			}
			result.VolumeFiles = append(result.VolumeFiles, treeEntry{filepath.Base(volume), "file", size, sum})
		}
	}
	if spec.Encrypted {
		_, code, listErr := c.run("official-inbound-list-no-password", "", "l", "", "-slt", "--", archive)
		if listErr == nil || (code != 2 && code != 255) {
			return fmt.Errorf("expected passwordless header listing to be refused, got %d: %v", code, listErr)
		}
		result.HeaderProtected = true
	}
	control := filepath.Join(filepath.Dir(c.evidence), "official-control")
	verifyArchive := archive
	if inner != "" {
		layer := filepath.Join(filepath.Dir(c.evidence), "gzip-layer")
		if err := c.testAndExtract("official-control-gzip", archive, layer, ""); err != nil {
			return err
		}
		size, digest, err := fileHash(inner)
		if err != nil {
			return err
		}
		want := []treeEntry{{filepath.Base(inner), "file", size, digest}}
		if err := verifyTree(layer, want, filepath.Join(c.evidence, "gzip-layer.json")); err != nil {
			return err
		}
		verifyArchive = filepath.Join(layer, filepath.Base(inner))
		layerProfile, err := c.inspect("official-inbound-tar-list", verifyArchive, "")
		if err != nil || !slices.Contains(layerProfile.Types, "tar") {
			return fmt.Errorf("inner TAR not verified: %+v (%v)", layerProfile, err)
		}
		result.InnerProfile = &layerProfile
	}
	if err := c.testAndExtract("official-control", verifyArchive, control, spec.password()); err != nil {
		return err
	}
	return verifyTree(control, expected, filepath.Join(c.evidence, "official-control-tree.json"))
}

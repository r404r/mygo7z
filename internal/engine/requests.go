package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	ErrRequest  = errors.New("invalid 7-Zip request")
	ErrListFile = errors.New("could not prepare the 7-Zip input list")
)

type Format string

const (
	Format7z  Format = "7z"
	FormatZIP Format = "zip"
)

// AddOptions names the selected paths relative to SourceDir. Their relative
// layout is retained in the archive. A nil Level selects level 5.
type AddOptions struct {
	SourceDir      string
	Inputs         []string
	ExcludePaths   []string
	ListDirectory  string
	Format         Format
	Level          *int
	Password       Password
	EncryptHeaders bool
	OnProgress     ProgressUpdateFunc
}

type Overwrite string

const (
	OverwriteSkip      Overwrite = "s"
	OverwriteReplace   Overwrite = "a"
	OverwriteRenameNew Overwrite = "u"
	OverwriteRenameOld Overwrite = "t"
)

type ExtractOptions struct {
	Destination string
	Overwrite   Overwrite
	Password    Password
	OnProgress  ProgressUpdateFunc
	// ProgressFiles contains exact file names already verified against the archive.
	ProgressFiles []Selection
}

// Add writes directly to archive. A caller that needs atomic publication
// supplies its own temporary archive path and handles publication.
func (r *Runner) Add(ctx context.Context, archive string, options AddOptions, progress ProgressFunc) (Result, error) {
	extra, err := addSwitches(options)
	if err != nil {
		return failed(err)
	}
	source, err := pathArgument(options.SourceDir)
	if err != nil {
		return failed(err)
	}
	args, err := commandArgs("a", archive, options.Password, extra...)
	if err != nil {
		return failed(err)
	}
	list, err := writeNames(options.Inputs, true, options.ListDirectory)
	if err != nil {
		return failed(err)
	}
	defer os.Remove(list)
	files, warningPaths := addObservedPaths(source, options.Inputs, options.OnProgress != nil)
	observe := runObservation{
		progress: options.OnProgress, fileAction: "+", files: files, warningPaths: warningPaths,
	}
	return r.runObserved(ctx, append(args, "@"+list), source, options.Password, progress, nil, observe)
}

func addSwitches(options AddOptions) ([]string, error) {
	format := options.Format
	if format == "" {
		format = Format7z
	}
	level := 5
	if options.Level != nil {
		level = *options.Level
	}
	switch level {
	case 0, 1, 3, 5, 7, 9:
	default:
		return nil, fmt.Errorf("%w: unsupported compression level", ErrRequest)
	}
	switch format {
	case Format7z, FormatZIP:
	default:
		return nil, fmt.Errorf("%w: unsupported archive format", ErrRequest)
	}
	switches := []string{"-t" + string(format), "-mx=" + strconv.Itoa(level), "-sae"}
	if format == Format7z && level != 0 {
		switches = append(switches, "-m0=lzma2")
	}
	if options.EncryptHeaders {
		if format != Format7z || options.Password.value == "" {
			return nil, fmt.Errorf("%w: header encryption requires a 7z archive and a password", ErrRequest)
		}
		switches = append(switches, "-mhe=on")
	}
	for _, name := range options.ExcludePaths {
		if !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, "\x00\r\n") {
			return nil, ErrRequest
		}
		switches = append(switches, "-x!"+name)
	}
	return switches, nil
}

// List reads the complete technical listing for one archive.
func (r *Runner) List(ctx context.Context, archive string, password Password) ([]Entry, Result, error) {
	return r.list(ctx, archive, password, nil)
}

func (r *Runner) list(ctx context.Context, archive string, password Password, extra []string) ([]Entry, Result, error) {
	checkTar := r != nil && r.tarSize > 0 && len(extra) == 0
	switches := []string{"-slt"}
	if !checkTar {
		switches = append(switches, "-ba")
	}
	if r != nil && r.tarSize > 0 {
		switches = append(switches, "-ttar")
	}
	args, err := commandArgs("l", archive, password, switches...)
	if err != nil {
		result, err := failed(err)
		return nil, result, err
	}
	output := limitedOutput{limit: listingLimit}
	result, err := r.run(ctx, append(args, extra...), "", password, nil, &output)
	if err != nil {
		return nil, result, err
	}
	if output.truncated {
		result.Status = StatusFailed
		return nil, result, ErrListingLimit
	}
	if checkTar && !completeTarListing(output.data.Bytes(), r.tarSize) {
		result.Status = StatusFailed
		return nil, result, ErrUnsafeListing
	}
	entries, err := ParseSLT(bytes.NewReader(output.data.Bytes()))
	if err != nil {
		result.Status = StatusFailed
		return nil, result, err
	}
	return entries, result, nil
}

// Extract applies the caller's already chosen overwrite policy.
func (r *Runner) Extract(ctx context.Context, archive string, options ExtractOptions, progress ProgressFunc) (Result, error) {
	destination, err := pathArgument(options.Destination)
	if err != nil {
		return failed(err)
	}
	if strings.Contains(destination, "*") {
		return failed(fmt.Errorf("%w: output directory cannot contain a 7-Zip wildcard", ErrRequest))
	}
	switch options.Overwrite {
	case OverwriteSkip, OverwriteReplace, OverwriteRenameNew, OverwriteRenameOld:
	default:
		return failed(fmt.Errorf("%w: an overwrite policy is required", ErrRequest))
	}
	switches := []string{"-ao" + string(options.Overwrite), "-o" + destination}
	if r != nil && r.tarSize > 0 {
		switches = append(switches, "-ttar")
	}
	args, err := commandArgs("x", archive, options.Password, switches...)
	if err != nil {
		return failed(err)
	}
	observe := runObservation{progress: options.OnProgress, fileAction: "-"}
	if options.OnProgress != nil {
		observe.files = extractProgressFiles(options.ProgressFiles)
	}
	return r.runObserved(ctx, args, "", options.Password, progress, nil, observe)
}

// Test checks the archive's integrity using the supplied password if present.
func (r *Runner) Test(ctx context.Context, archive string, password Password, progress ProgressFunc) (Result, error) {
	args, err := commandArgs("t", archive, password)
	if err != nil {
		return failed(err)
	}
	return r.run(ctx, args, "", password, progress, nil)
}

func failed(err error) (Result, error) {
	return Result{ExitCode: -1, Status: StatusFailed}, err
}

func commandArgs(command, archive string, password Password, switches ...string) ([]string, error) {
	return archiveArgs(command, archive, password, append([]string{"-bso1", "-bse2", "-bsp2"}, switches...)...)
}

func archiveArgs(command, archive string, password Password, switches ...string) ([]string, error) {
	absolute, err := pathArgument(archive)
	if err != nil {
		return nil, err
	}
	if !utf8.ValidString(password.value) || strings.ContainsAny(password.value, "\x00\b\r\n") {
		return nil, fmt.Errorf("%w: password must be single-line UTF-8", ErrRequest)
	}
	args := []string{command, "-y", "-sccUTF-8", "-scsUTF-8", "-spd"}
	args = append(args, switches...)
	if password.value != "" {
		args = append(args, "-p"+password.value)
	}
	// 7-Zip requires the archive operand on the command line. Its absolute
	// path cannot be parsed as an @listfile or a dash-prefixed switch.
	return append(args, absolute), nil
}

func pathArgument(path string) (string, error) {
	if path == "" || !utf8.ValidString(path) || strings.ContainsAny(path, "\x00\r\n") {
		return "", fmt.Errorf("%w: expected a single-line UTF-8 path", ErrRequest)
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%w: cannot resolve an absolute path", ErrRequest)
	}
	return absolute, nil
}

func writeList(inputs []string) (string, error) {
	return writeNames(inputs, true, "")
}

func writeNames(inputs []string, clean bool, directory string) (string, error) {
	if len(inputs) == 0 {
		return "", fmt.Errorf("%w: no input paths", ErrRequest)
	}
	for _, path := range inputs {
		if !filepath.IsLocal(path) || !utf8.ValidString(path) || strings.ContainsAny(path, "\x00\r\n") {
			return "", fmt.Errorf("%w: input paths must be single-line UTF-8 paths relative to the source directory", ErrRequest)
		}
	}
	file, err := os.CreateTemp(directory, "mygo7z-input-*.utf8")
	if err != nil {
		return "", ErrListFile
	}
	defer func() {
		if err != nil {
			_ = file.Close()
			_ = os.Remove(file.Name())
		}
	}()
	for _, path := range inputs {
		// Keep trailing spaces by quoting each record. A leading "./" makes
		// 7-Zip drop directory prefixes from selected files, so clean it off.
		if clean {
			path = filepath.Clean(path)
		}
		_, err = fmt.Fprintf(file, "\"%s\"\n", path)
		if err != nil {
			return "", ErrListFile
		}
	}
	if err = file.Close(); err != nil {
		return "", ErrListFile
	}
	return file.Name(), nil
}

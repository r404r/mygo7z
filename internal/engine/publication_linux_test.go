package engine

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func TestPublicationReportsUnsupportedHardLinks(t *testing.T) {
	const helper = "MYGO7Z_NO_HARD_LINK_TEST"
	if os.Getenv(helper) == "" {
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), binary, "-test.v", "-test.run=^TestPublicationReportsUnsupportedHardLinks$")
		cmd.Env = append(os.Environ(), helper+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("injection child: %v\n%s", err, out)
		}
		t.Logf("injection child:\n%s", out)
		return
	}

	f := setupExtractRecovery(t, OverwriteReplace, true)
	archive, err := f.store.Begin(strings.Repeat("cd", 16), f.parent, ArchiveWork)
	if err != nil {
		t.Fatal(err)
	}
	recoveryWrite(t, filepath.Join(archive.Path(), "archive.partial"), "archive")
	// Only this test process has linkat return EOPNOTSUPP. File lookups,
	// journal writes, cleanup and process execution remain available.
	filters := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jf: 1, K: unix.SYS_LINKAT},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EOPNOTSUPP)},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW},
	}
	filter := unix.SockFprog{Len: uint16(len(filters)), Filter: &filters[0]}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	rv, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC,
		uintptr(unsafe.Pointer(&filter)))
	if errno != 0 || rv != 0 {
		t.Fatalf("inject unsupported hard links: result=%d, %v", rv, errno)
	}
	published, keep, err := f.plan.Publish()
	if published || keep || !errors.Is(err, ErrHardLinksUnsupported) {
		t.Fatalf("extract published=%v, keep=%v, err=%v", published, keep, err)
	}
	t.Logf("extraction rejected before target changes: %v", err)
	recoveryCheck(t, f.target("a.txt"), "old a")
	recoveryCheck(t, f.target("b.txt"), "old b")
	recoveryAbsent(t, f.target("dir"))
	if err := f.work.Close(); err != nil {
		t.Fatal(err)
	}
	recoveryAbsent(t, f.work.Path())

	published, err = archive.PublishArchive("archive.partial", "fresh.7z", nil)
	if published || !errors.Is(err, ErrHardLinksUnsupported) {
		t.Fatalf("compress published=%v, err=%v", published, err)
	}
	recoveryAbsent(t, filepath.Join(f.parent, "fresh.7z"))
	recoveryWrite(t, filepath.Join(f.parent, "existing.7z"), "old archive")
	old, err := os.Stat(filepath.Join(f.parent, "existing.7z"))
	if err != nil {
		t.Fatal(err)
	}
	published, err = archive.PublishArchive("archive.partial", "existing.7z", old)
	if !published || err != nil {
		t.Fatalf("archive replacement published=%v, err=%v", published, err)
	}
	recoveryCheck(t, filepath.Join(f.parent, "existing.7z"), "archive")
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
}

package generator

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"nordgen/internal/constants"
	"nordgen/internal/models"
	"nordgen/internal/ui"
)

func TestProcessUnavailableWorkingDirectory(t *testing.T) {
	g := NewGenerator(fakeServerClient{servers: []models.RawServer{rawServer("us1.example.com", 1, 0, 0, constants.GroupStandardID)}}, ui.NewConsoleManager(strings.NewReader(""), io.Discard))
	var want error = os.ErrNotExist
	if runtime.GOOS == "windows" {
		want = syscall.EINVAL
		g.workingDir = "invalid\x00directory"
	} else {
		cwd := t.TempDir()
		t.Chdir(cwd)
		if err := os.Remove(cwd); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := g.Process(t.Context(), parserKey(1), models.UserPreferences{DNS: "1.1.1.1"}); !errors.Is(err, want) {
		t.Fatalf("unavailable working directory error = %v", err)
	}
}

func TestProcessDirectoryResolutionFailure(t *testing.T) {
	out := &statusClearWriter{remaining: 2}
	g := terminalGenerator(out)
	defer g.consoleManager.StopStatus()
	want := errors.New("cannot resolve working directory")
	g.resolveDir = func(string) (string, error) { return "", want }

	path, err := g.Process(t.Context(), parserKey(1), models.UserPreferences{DNS: "1.1.1.1"})
	if path != "" || !errors.Is(err, want) || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Process() = %q, %v, want empty path and both resolution and terminal errors", path, err)
	}
}

func TestPrepareJobsRequiresPrivateRootAndValidTemplate(t *testing.T) {
	g := &Generator{}
	root := t.TempDir()
	prefs := models.UserPreferences{DNS: "1.1.1.1"}
	if jobs, err := g.prepareJobs(filepath.Join(root, "missing"), nil, parserKey(1), prefs); !errors.Is(err, os.ErrNotExist) || jobs != nil {
		t.Fatalf("missing root: jobs %d, error %v", len(jobs), err)
	}
	if jobs, err := g.prepareJobs(root, nil, "invalid", prefs); err == nil || !strings.Contains(err.Error(), "invalid private key") || jobs != nil {
		t.Fatalf("invalid key: jobs %d, error %v", len(jobs), err)
	}
}

func TestCommitOutputFailuresPreserveStaging(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "staging")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(base, "final")
	if err := commitOutput(t.Context(), root, target+"\x00"); err == nil || !strings.Contains(err.Error(), "inspect output destination") {
		t.Fatalf("inspection error = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := commitOutput(ctx, root, target); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error = %v", err)
	}
	if err := commitOutput(t.Context(), root, filepath.Join(base, "missing", "final")); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "commit output directory") {
		t.Fatalf("rename error = %v", err)
	}
	entries, err := os.ReadDir(base)
	if err != nil || len(entries) != 1 || entries[0].Name() != "staging" {
		t.Fatalf("staging entries %v, error %v", entries, err)
	}
}

func TestWriteFailureRemovesPartialFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.conf")
	if err := os.WriteFile(path, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	err = writeAndClose(file, []byte("remaining"))
	var cause *os.PathError
	if !errors.As(err, &cause) || cause.Op != "write" {
		t.Fatalf("writeAndClose() = %v", err)
	}
	if err := file.Close(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("file still open: %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial file still present: %v", err)
	}
}

type statusClearWriter struct{ remaining int }

func (writer *statusClearWriter) Write(p []byte) (int, error) {
	if bytes.Equal(p, []byte("\r\033[K")) {
		writer.remaining--
		if writer.remaining == 0 {
			return 0, io.ErrClosedPipe
		}
	}
	return len(p), nil
}

func terminalGenerator(out io.Writer) *Generator {
	return NewGenerator(fakeServerClient{servers: []models.RawServer{rawServer("us1.example.com", 1, 0, 0, constants.GroupStandardID)}}, ui.NewConsoleManager(strings.NewReader(""), ui.TerminalOutput{Writer: out, Width: 80}))
}

func TestProcessStopsOnTerminalFailure(t *testing.T) {
	for name, out := range map[string]io.Writer{
		"after fetch":                 &statusClearWriter{remaining: 1},
		"after processing":            &statusClearWriter{remaining: 2},
		"after preparing directories": &statusClearWriter{remaining: 3},
		"starting progress":           failingStatusWriter(" 0/2"),
		"finishing progress":          failingStatusWriter(" 2/2"),
	} {
		t.Run(name, func(t *testing.T) {
			g := terminalGenerator(out)
			g.workingDir = t.TempDir()
			if _, err := g.Process(t.Context(), parserKey(1), models.UserPreferences{DNS: "1.1.1.1"}); err == nil || !strings.Contains(err.Error(), "console output") {
				t.Fatalf("output error = %v", err)
			}
			if entries, err := os.ReadDir(g.workingDir); err != nil || len(entries) != 0 {
				t.Fatalf("pending entries %v, error %v", entries, err)
			}
		})
	}
}

func TestTrackProgressCancelsOnOutputFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := terminalGenerator(failingStatusWriter(" 1/2"))
		if !g.consoleManager.StartProgress(2, progressMessage) {
			t.Fatal("progress failed to start")
		}
		defer g.consoleManager.StopProgress()
		deadline, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		ctx, cancel := context.WithCancelCause(deadline)
		defer cancel(nil)
		var completed atomic.Int64
		completed.Store(1)
		g.trackProgress(ctx, cancel, &completed, 2)
		if err := context.Cause(ctx); err == nil || !strings.Contains(err.Error(), "write console output") {
			t.Fatalf("progress cancellation = %v", err)
		}
	})
}

func TestWriteJobsParallelReportsCompletion(t *testing.T) {
	var output bytes.Buffer
	g := terminalGenerator(&output)
	root := t.TempDir()
	jobs := make([]fileJob, 64)
	for i := range jobs {
		name := "server" + strconv.Itoa(i)
		jobs[i] = fileJob{path: filepath.Join(root, name+".conf"), content: []byte(name)}
	}
	if err := g.writeJobsParallel(t.Context(), root, jobs); err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		got, err := os.ReadFile(job.path)
		if err != nil || !bytes.Equal(got, job.content) {
			t.Fatalf("read %s: got %q, error %v", job.path, got, err)
		}
	}
	if !strings.Contains(output.String(), " 64/64") {
		t.Fatalf("final progress = %q", output.String())
	}
	if err := g.verifyCompletion(63, len(jobs)); err == nil || !strings.Contains(err.Error(), "stopped before completion") {
		t.Fatalf("partial batch error = %v", err)
	}
}

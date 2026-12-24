package ui

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"golang.org/x/term"

	"nordgen/internal/models"
)

func createTestInput(t *testing.T, content []byte) *os.File {
	t.Helper()

	input, err := os.CreateTemp(t.TempDir(), "input")
	if err != nil {
		t.Fatalf("CreateTemp() error = %v", err)
	}
	t.Cleanup(func() {
		if err := input.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})

	if _, err := input.Write(content); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if _, err := input.Seek(0, 0); err != nil {
		t.Fatalf("Seek() error = %v", err)
	}
	return input
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestPromptSecretNonTerminal(t *testing.T) {
	var output bytes.Buffer
	manager := NewConsoleManager(strings.NewReader("  secret-value  \n"), &output)

	value, err := manager.PromptSecret("Token")
	if err != nil {
		t.Fatalf("PromptSecret() error = %v", err)
	}
	if value != "secret-value" {
		t.Fatalf("PromptSecret() = %q", value)
	}
	if !strings.Contains(output.String(), "Token: ") {
		t.Fatalf("output = %q", output.String())
	}
}

func TestPromptSecretNonTerminalBoundaries(t *testing.T) {
	exact := strings.Repeat("a", maxTokenReadBytes)
	manager := NewConsoleManager(strings.NewReader(exact+"\n"), &bytes.Buffer{})
	value, err := manager.PromptSecret("Token")
	if err != nil || value != exact {
		t.Fatalf("PromptSecret(exact) = %d bytes, %v", len(value), err)
	}

	manager = NewConsoleManager(strings.NewReader(exact+"a\n"), &bytes.Buffer{})
	if _, err := manager.PromptSecret("Token"); !errors.Is(err, ErrInputTooLong) {
		t.Fatalf("PromptSecret(too long) error = %v", err)
	}
}

func TestPromptSecretAcceptsUnterminatedNonTerminalInput(t *testing.T) {
	manager := NewConsoleManager(strings.NewReader(" secret "), &bytes.Buffer{})
	value, err := manager.PromptSecret("Token")
	if err != nil || value != "secret" {
		t.Fatalf("PromptSecret() = %q, %v", value, err)
	}
}

func TestPromptPreferencesRepromptsInvalidValues(t *testing.T) {
	input := strings.Join([]string{
		"",
		"maybe",
		"yes",
		"bad",
		"70000",
		"15",
		"no",
		"",
	}, "\n")

	var output bytes.Buffer
	manager := NewConsoleManager(strings.NewReader(input), &output)
	defaults := models.UserPreferences{
		DNS:       "1.1.1.1",
		Keepalive: 25,
	}

	preferences, err := manager.PromptPreferences(defaults, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	if preferences.DNS != "1.1.1.1" ||
		!preferences.UseIP ||
		preferences.Keepalive != 15 ||
		preferences.ExcludeDedicated {
		t.Fatalf("PromptPreferences() = %+v", preferences)
	}
	if !strings.Contains(output.String(), "Enter yes or no") ||
		!strings.Contains(output.String(), "Enter a value between 0 and 65535") {
		t.Fatalf("output = %q", output.String())
	}
}

func TestPromptPreferencesRepromptsInvalidDNS(t *testing.T) {
	input := strings.NewReader("invalid\n2001:0db8::1\n")
	manager := NewConsoleManager(input, &bytes.Buffer{})

	preferences, err := manager.PromptPreferences(
		models.UserPreferences{
			DNS:       "1.1.1.1",
			Keepalive: 25,
		},
		map[string]bool{
			"use_ip":            true,
			"keepalive":         true,
			"exclude_dedicated": true,
		},
	)

	if err != nil {
		t.Fatal(err)
	}
	if preferences.DNS != "2001:db8::1" {
		t.Fatalf("DNS = %q", preferences.DNS)
	}
}

func TestNonTerminalStatusAndProgress(t *testing.T) {
	var output bytes.Buffer
	manager := NewConsoleManager(strings.NewReader(""), &output)

	manager.StartStatus("Working...")
	manager.StopStatus()
	if manager.StartProgress(10, "Writing") {
		t.Fatal("StartProgress() enabled non-terminal progress")
	}
	manager.UpdateProgress(5, 10, "Writing")
	manager.StopProgress()

	if output.String() != "Working...\n" {
		t.Fatalf("output = %q", output.String())
	}
}

func TestSummary(t *testing.T) {
	t.Setenv("COLUMNS", "80")
	var output bytes.Buffer
	manager := NewConsoleManager(strings.NewReader(""), &output)
	manager.Summary("configs", models.GenerationStats{Total: 2, Best: 1}, 1.25)

	text := output.String()
	for _, expected := range []string{
		"Output Directory:     configs",
		"Total Files Written:  3",
		"Standard:        2",
		"Optimized:       1",
		"1.25s",
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("summary missing %q", expected)
		}
	}
}

func TestPromptSecretRawTerminal(t *testing.T) {
	input := createTestInput(t, []byte{'a', 'b', 127, 'c', 'd', '\r'})

	var output bytes.Buffer
	manager := NewConsoleManager(input, &output)
	manager.inputTerminal = true
	restored := false
	manager.makeRaw = func(int) (*term.State, error) {
		return &term.State{}, nil
	}
	manager.restore = func(int, *term.State) error {
		restored = true
		return nil
	}

	value, err := manager.PromptSecret("Token")
	if err != nil {
		t.Fatalf("PromptSecret() error = %v", err)
	}
	if value != "acd" || !restored {
		t.Fatalf("PromptSecret() = %q, restored = %v", value, restored)
	}
	if !strings.Contains(output.String(), "**\b \b**") {
		t.Fatalf("output = %q", output.String())
	}
}

func TestPromptSecretRawTerminalBoundaries(t *testing.T) {
	exact := strings.Repeat("a", maxTokenReadBytes)
	input := createTestInput(t, []byte(exact+"\n"))
	manager := NewConsoleManager(input, &bytes.Buffer{})
	manager.inputTerminal = true
	manager.makeRaw = func(int) (*term.State, error) { return &term.State{}, nil }
	manager.restore = func(int, *term.State) error { return nil }
	value, err := manager.PromptSecret("Token")
	if err != nil || value != exact {
		t.Fatalf("PromptSecret(exact) = %d bytes, %v", len(value), err)
	}

	input = createTestInput(t, []byte(exact+"a"))
	manager = NewConsoleManager(input, &bytes.Buffer{})
	manager.inputTerminal = true
	manager.makeRaw = func(int) (*term.State, error) { return &term.State{}, nil }
	manager.restore = func(int, *term.State) error { return nil }
	if _, err := manager.PromptSecret("Token"); !errors.Is(err, ErrInputTooLong) {
		t.Fatalf("PromptSecret(too long) error = %v", err)
	}
}

func TestPromptSecretRawTerminalErrors(t *testing.T) {
	restoreFailure := errors.New("restore failed")
	tests := []struct {
		name       string
		input      []byte
		restoreErr error
		wantErr    error
	}{
		{name: "cancelled", input: []byte{3}, wantErr: ErrCancelled},
		{name: "empty read", input: nil, wantErr: io.EOF},
		{name: "restore", input: []byte("secret\n"), restoreErr: restoreFailure, wantErr: restoreFailure},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := createTestInput(t, test.input)
			manager := NewConsoleManager(input, &bytes.Buffer{})
			manager.inputTerminal = true
			manager.makeRaw = func(int) (*term.State, error) { return &term.State{}, nil }
			manager.restore = func(int, *term.State) error { return test.restoreErr }

			value, err := manager.PromptSecret("Token")
			if value != "" || !errors.Is(err, test.wantErr) {
				t.Fatalf("PromptSecret() error = %v, want %v", err, test.wantErr)
			}
		})
	}
}

func TestPromptSecretFailsClosedWhenRawModeFails(t *testing.T) {
	input := createTestInput(t, []byte(" secret \n"))
	manager := NewConsoleManager(input, &bytes.Buffer{})
	manager.inputTerminal = true
	manager.makeRaw = func(int) (*term.State, error) { return nil, errors.New("unsupported") }

	value, err := manager.PromptSecret("Token")
	if err == nil || value != "" || !strings.Contains(err.Error(), "enable masked terminal input") {
		t.Fatalf("PromptSecret() = %q, %v", value, err)
	}
}

func TestOutputErrorsAreSticky(t *testing.T) {
	manager := NewConsoleManager(strings.NewReader(""), failingWriter{})
	manager.Success("first")
	first := manager.Err()
	if first == nil {
		t.Fatal("Err() = nil")
	}
	manager.Info("second")
	if !errors.Is(manager.Err(), first) && manager.Err().Error() != first.Error() {
		t.Fatalf("Err() changed from %v to %v", first, manager.Err())
	}

	manager = NewConsoleManager(strings.NewReader("secret\n"), failingWriter{})
	if _, err := manager.PromptSecret("Token"); err == nil {
		t.Fatal("PromptSecret() ignored output failure")
	}
}

func TestTerminalPresentation(t *testing.T) {
	var output bytes.Buffer
	manager := NewConsoleManager(strings.NewReader("\n"), &output)
	manager.inputTerminal = true
	manager.outputTerminal = true

	manager.ClearScreen()
	manager.Header()
	manager.Success("Done")
	manager.ShowKey("key")
	manager.StartStatus("Working")
	manager.StartStatus("Ignored")
	manager.StopStatus()
	if !manager.StartProgress(2, "Writing") {
		t.Fatal("StartProgress() did not enable terminal progress")
	}
	if manager.StartProgress(2, "Writing") {
		t.Fatal("StartProgress() enabled duplicate progress")
	}
	manager.UpdateProgress(-1, 2, "Writing")
	manager.UpdateProgress(3, 2, "Writing")
	manager.StopProgress()
	manager.Wait()

	text := output.String()
	for _, expected := range []string{
		"\x1b[2J",
		"NordVPN Configuration Generator",
		"Done",
		"key",
		"Working",
		"2/2",
		"Press Enter to exit",
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("terminal output missing %q: %q", expected, text)
		}
	}
	if strings.Contains(text, "Ignored") {
		t.Fatalf("duplicate status was rendered: %q", text)
	}
}

func TestTerminalStatusProgressAndWaitHandleOutputFailure(t *testing.T) {
	manager := NewConsoleManager(strings.NewReader("\n"), failingWriter{})
	manager.inputTerminal = true
	manager.outputTerminal = true

	manager.StartStatus("Working")
	manager.StopStatus()
	if manager.StartProgress(1, "Writing") {
		t.Fatal("StartProgress() succeeded after output failure")
	}
	if manager.StartProgress(0, "Writing") {
		t.Fatal("StartProgress() accepted zero total")
	}
	manager.UpdateProgress(1, 1, "Writing")
	manager.StopProgress()
	manager.Wait()
	if manager.Err() == nil {
		t.Fatal("output failure was not retained")
	}
}

func TestPromptSecretRawTerminalBoundsControlInput(t *testing.T) {
	input := createTestInput(t, bytes.Repeat([]byte{0}, maxRawSecretReadBytes))
	manager := NewConsoleManager(input, &bytes.Buffer{})
	manager.inputTerminal = true
	manager.makeRaw = func(int) (*term.State, error) { return &term.State{}, nil }
	manager.restore = func(int, *term.State) error { return nil }

	if _, err := manager.PromptSecret("Token"); !errors.Is(err, ErrInputTooLong) {
		t.Fatalf("PromptSecret() error = %v", err)
	}
}

func TestPromptHelpersUseDefaults(t *testing.T) {
	manager := NewConsoleManager(strings.NewReader("\n"), &bytes.Buffer{})
	if value, err := manager.promptBool("Enabled?", true); !value || err != nil {
		t.Fatal("promptBool() did not use true default")
	}

	manager = NewConsoleManager(strings.NewReader("n\n"), &bytes.Buffer{})
	if value, err := manager.promptBool("Enabled?", true); value || err != nil {
		t.Fatal("promptBool() did not accept no")
	}

	manager = NewConsoleManager(strings.NewReader(""), &bytes.Buffer{})
	if value, err := manager.promptString("Value", "default", 4096); value != "" || err != nil {
		t.Fatal("promptString() did not use default after EOF")
	}
	if value, err := manager.promptInt("Number", 7, 0, 10); value != 7 || err != nil {
		t.Fatal("promptInt() did not use default after EOF")
	}
}

func TestPreferenceInputBoundaries(t *testing.T) {
	defaults := models.UserPreferences{DNS: "1.1.1.1", Keepalive: 25}
	var output bytes.Buffer
	manager := NewConsoleManager(strings.NewReader("\n"+strings.Repeat("x", 4113)+"15\nno\n"), &output)
	if _, err := manager.PromptPreferences(defaults, nil); err == nil || !strings.Contains(err.Error(), "without a line ending") || strings.Contains(output.String(), "PersistentKeepalive") {
		t.Fatalf("discard limit error = %v, output = %q", err, output.String())
	}
	manager = NewConsoleManager(strings.NewReader("\n"+strings.Repeat("x", 17)+"\n1_5\nyes\n"), &output)
	prefs, err := manager.PromptPreferences(defaults, nil)
	if err != nil || prefs.UseIP || prefs.Keepalive != 15 || !prefs.ExcludeDedicated {
		t.Fatalf("preferences = %+v, error = %v", prefs, err)
	}
	manager = NewConsoleManager(strings.NewReader("x"), failingWriter{})
	if _, err := manager.PromptPreferences(defaults, nil); err == nil {
		t.Fatal("prompt ignored output failure")
	}
}

func TestNarrowKeyAndLongLiteralPath(t *testing.T) {
	var output bytes.Buffer
	manager := NewConsoleManager(strings.NewReader(""), &output)
	manager.width = 32
	key := strings.Repeat("x", 43) + "="
	manager.ShowKey(key)
	if output.String() != key+"\n" {
		t.Fatalf("narrow key output = %q", output.String())
	}
	manager.width = 80
	output.Reset()
	manager.ShowKey(key)
	if !strings.Contains(output.String(), "│ "+key+" │") {
		t.Fatalf("key panel = %q", output.String())
	}
	output.Reset()
	manager.Summary("C:/[red]/"+strings.Repeat("λ", 97)+"/configs", models.GenerationStats{}, 1)
	if !strings.Contains(output.String(), "C:/[red]") || !strings.Contains(output.String(), "configs") || strings.Count(output.String(), "λ") != 97 {
		t.Fatalf("path output = %q", output.String())
	}
}

func BenchmarkProgress(b *testing.B) {
	manager := NewConsoleManager(strings.NewReader(""), io.Discard)
	manager.outputTerminal = true
	manager.StartProgress(100, "Writing")
	for b.Loop() {
		manager.UpdateProgress(45, 100, "Writing")
	}
	manager.StopProgress()
}

func TestConsoleOutputDetection(t *testing.T) {
	t.Setenv("COLUMNS", "invalid")
	manager := NewConsoleManager(strings.NewReader(""), createTestInput(t, nil))
	if manager.outputTerminal || manager.width != 80 {
		t.Fatalf("file output terminal = %t, width = %d", manager.outputTerminal, manager.width)
	}
	output := TerminalOutput{Writer: io.Discard, Width: 96}
	manager = NewConsoleManager(strings.NewReader(""), output)
	if !manager.outputTerminal || manager.width != 96 {
		t.Fatalf("terminal output enabled = %t, width = %d", manager.outputTerminal, manager.width)
	}
	t.Setenv("COLUMNS", "40")
	manager = NewConsoleManager(strings.NewReader(""), output)
	if manager.width != 40 {
		t.Fatalf("COLUMNS width = %d", manager.width)
	}
}

func TestPromptReadFailures(t *testing.T) {
	manager := NewConsoleManager(strings.NewReader(""), io.Discard)
	if value, err := manager.PromptSecret("Token"); value != "" || err == nil || err.Error() != "input ended before a value was read" {
		t.Fatalf("empty token input error = %v", err)
	}
	for _, prefix := range []string{"partial", strings.Repeat("x", maxTokenReadBytes+1)} {
		input := io.MultiReader(strings.NewReader(prefix), iotest.ErrReader(io.ErrClosedPipe))
		manager = NewConsoleManager(input, io.Discard)
		if value, err := manager.PromptSecret("Token"); value != "" || !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("token read error after %d bytes = %v", len(prefix), err)
		}
	}
	manager = NewConsoleManager(iotest.ErrReader(io.ErrClosedPipe), io.Discard)
	if _, err := manager.PromptPreferences(models.UserPreferences{}, map[string]bool{"dns": true, "use_ip": true}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("keepalive read error = %v", err)
	}
}

type stalledInput struct{}

func (stalledInput) Read([]byte) (int, error) { return 0, nil }

func TestMaskedReadNoProgress(t *testing.T) {
	manager := NewConsoleManager(stalledInput{}, io.Discard)
	if value, err := manager.readMasked(stalledInput{}); value != "" || !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("stalled input error = %v", err)
	}
}

type limitedOutput struct {
	bytes.Buffer
	remaining int
}

func (w *limitedOutput) Write(p []byte) (int, error) {
	if w.remaining == 0 {
		return 0, io.ErrClosedPipe
	}
	w.remaining--
	return w.Buffer.Write(p)
}

func TestPromptSecretOutputFailures(t *testing.T) {
	for _, test := range []struct {
		name     string
		input    string
		writes   int
		terminal bool
	}{
		{"redirected newline", "secret\n", 1, false},
		{"mask", "X\n", 1, true},
		{"backspace", "X\b\n", 2, true},
		{"terminal newline", "X\n", 2, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			output := &limitedOutput{remaining: test.writes}
			manager := NewConsoleManager(createTestInput(t, []byte(test.input)), output)
			manager.inputTerminal = test.terminal
			manager.makeRaw = func(int) (*term.State, error) { return &term.State{}, nil }
			restored := false
			manager.restore = func(int, *term.State) error { restored = true; return nil }
			value, err := manager.PromptSecret("Token")
			if value != "" || !errors.Is(err, io.ErrClosedPipe) || !errors.Is(manager.Err(), io.ErrClosedPipe) || restored != test.terminal {
				t.Fatalf("output failure = %v, retained = %v, restored = %t", err, manager.Err(), restored)
			}
			if strings.Contains(output.String(), "X") || strings.Contains(output.String(), "secret") {
				t.Fatal("secret echoed")
			}
		})
	}
}

func TestSpinnerStopsOnOutputFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		output := &limitedOutput{remaining: 2}
		manager := NewConsoleManager(strings.NewReader(""), TerminalOutput{Writer: output})
		manager.StartStatus("Loading")
		defer manager.StopStatus()
		select {
		case <-manager.spinnerExited:
		case <-time.After(time.Second):
			t.Fatal("spinner stayed active after a write failure")
		}
		if !errors.Is(manager.Err(), io.ErrClosedPipe) || strings.Count(output.String(), "Loading") != 2 {
			t.Fatalf("status output = %q, error = %v", output.String(), manager.Err())
		}
	})
}

func TestInitialProgressAndWaitWriteFailures(t *testing.T) {
	manager := NewConsoleManager(strings.NewReader(""), TerminalOutput{Writer: failingWriter{}})
	if manager.StartProgress(1, "Writing") || manager.progressActive.Load() || manager.Err() == nil {
		t.Fatal("progress remained active after initial output failure")
	}
	input := strings.NewReader("\n")
	manager = NewConsoleManager(input, failingWriter{})
	manager.inputTerminal = true
	manager.Wait()
	if manager.Err() == nil || input.Len() != 1 {
		t.Fatal("failed exit prompt should retain the error and leave input unread")
	}
}

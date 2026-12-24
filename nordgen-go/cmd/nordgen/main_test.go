package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nordgen/internal/client"
	"nordgen/internal/constants"
	"nordgen/internal/models"
	"nordgen/internal/ui"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "--nordgen-test-process" {
		os.Args = os.Args[1:]
		main()
	}
	os.Exit(m.Run())
}

func TestCLIProcess(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		arg    string
		status int
		want   string
	}{
		{"help", 0, "USAGE:"},
		{"generate", 1, "input ended before a value was read"},
		{"unknown", 2, "unknown command: unknown"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		cmd := exec.CommandContext(ctx, executable, "--nordgen-test-process", test.arg)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		output, err := cmd.Output()
		cancel()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != test.status || !bytes.Contains(output, []byte(test.want)) || stderr.Len() != 0 {
			t.Errorf("%s: state %v, error %v, stdout %q, stderr %q", test.arg, cmd.ProcessState, err, output, stderr.String())
		}
	}
}

type fakeNordAPI struct {
	key         string
	keyErr      error
	coordinates models.Coordinates
	geoErr      error
	servers     []models.RawServer
	serversErr  error
}

func (api fakeNordAPI) GetKey(context.Context, string) (string, error) {
	return api.key, api.keyErr
}

func (api fakeNordAPI) GetGeo(context.Context) (models.Coordinates, error) {
	return api.coordinates, api.geoErr
}

func (api fakeNordAPI) GetServers(context.Context) ([]models.RawServer, error) {
	return api.servers, api.serversErr
}

func mainTestKey(fill byte) string {
	value := make([]byte, 32)
	for index := range value {
		value[index] = fill
	}
	return base64.StdEncoding.EncodeToString(value)
}

func mainTestServer() models.RawServer {
	return models.RawServer{
		Hostname: "us1.example.com",
		Station:  "192.0.2.1",
		Load:     10,
		Locations: []models.RawLocation{{
			Latitude:  1,
			Longitude: 1,
			Country: models.RawCountry{
				Name: "Country",
				City: models.RawCity{Name: "City"},
			},
		}},
		Groups: []models.RawGroup{{Identifier: constants.GroupStandardID}},
		Technologies: []models.RawTechnology{{Metadata: []models.RawMetadata{{
			Name:  "public_key",
			Value: mainTestKey(2),
		}}}},
	}
}

func TestResolveCommand(t *testing.T) {
	tests := []struct {
		args        []string
		wantCommand string
		wantArgs    []string
		wantErr     bool
	}{
		{wantCommand: "generate"},
		{args: []string{"-t", "token"}, wantCommand: "generate", wantArgs: []string{"-t", "token"}},
		{args: []string{"generate", "-i"}, wantCommand: "generate", wantArgs: []string{"-i"}},
		{args: []string{"get-key", "-t", "token"}, wantCommand: "get-key", wantArgs: []string{"-t", "token"}},
		{args: []string{"help"}, wantCommand: "help"},
		{args: []string{"unknown"}, wantErr: true},
		{args: []string{"help", "extra"}, wantErr: true},
	}
	for _, test := range tests {
		command, args, err := resolveCommand(test.args)
		if (err != nil) != test.wantErr {
			t.Fatalf("resolveCommand(%v) error = %v", test.args, err)
		}
		if command != test.wantCommand || !reflect.DeepEqual(args, test.wantArgs) {
			t.Errorf("resolveCommand(%v) = %q, %v", test.args, command, args)
		}
	}
}

func TestParseGroupListsAndAttachedOptions(t *testing.T) {
	options, err := parseGenerateOptions([]string{"-g", "standard", "p2p", "-d", "1.1.1.1", "--group=onion", "-iek010", "-gSTANDARD"})
	want := []string{constants.GroupStandardID, constants.GroupP2PID, constants.GroupOnionID}
	if err != nil || !reflect.DeepEqual(options.prefs.Groups, want) || options.prefs.Keepalive != 10 || !options.prefs.ExcludeDedicated || !options.prefs.UseIP {
		t.Fatalf("options = %+v, error = %v", options, err)
	}
	if token, err := parseGetKeyOptions([]string{"-tabc"}); err != nil || token != "abc" {
		t.Fatalf("token = %q, err = %v", token, err)
	}
}

func TestUsageTokenRedaction(t *testing.T) {
	token := strings.Repeat("aB", 32)
	for _, args := range [][]string{{"--tokn", token}, {token}, {"get-key", "--tokn", token}, {"--group", token}, {"--unknown=" + token}, {"-k", token}, {"generate", "--", token + token}} {
		var output bytes.Buffer
		code := run(context.Background(), args, strings.NewReader(""), &output)
		if code != 2 || strings.Contains(output.String(), token) || !strings.Contains(output.String(), "[redacted]") {
			t.Errorf("usage code = %d, redaction failed", code)
		}
	}
}

func TestArgumentErrors(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--ip=false"}, "argument -i/--ip: ignored explicit argument 'false'"},
		{[]string{"-k", "0x10"}, "argument -k/--keepalive: invalid int value: '0x10'"},
		{[]string{"-g", "-i"}, "argument -g/--group: expected at least one argument"},
		{[]string{"-t", "--dns"}, "argument -t/--token: expected one argument"},
		{[]string{"-d"}, "argument -d/--dns: expected one argument"},
		{[]string{"-k"}, "argument -k/--keepalive: expected one argument"},
		{[]string{"--unknown", "extra"}, "unrecognized arguments: --unknown extra"},
		{[]string{"-iex=abc"}, "unrecognized arguments: -x=abc"},
		{[]string{"-g", "ONİON"}, "unknown server group \"ONİON\""},
		{[]string{"--"}, "unrecognized arguments: --"},
		{[]string{"-k", "-1"}, "keepalive must be between 0 and 65535 seconds"},
	} {
		if _, err := parseGenerateOptions(test.args); err == nil || err.Error() != test.want {
			t.Errorf("parseGenerateOptions(%v) = %v, want %s", test.args, err, test.want)
		}
	}
}

func TestCancellationOutputFailure(t *testing.T) {
	manager := ui.NewConsoleManager(strings.NewReader(""), mainFailingWriter{})
	if code := handleRuntimeError(manager, context.Canceled, false); code != 1 {
		t.Fatalf("cancellation with failed output = %d", code)
	}
}

func TestParseGenerateOptions(t *testing.T) {
	options, err := parseGenerateOptions([]string{"-t", strings.Repeat("a", 64), "-d", "1.1.1.1", "-k", "15", "-i", "-g", "standard", "p2p"})
	if err != nil {
		t.Fatalf("parseGenerateOptions() error = %v", err)
	}
	wantGroups := []string{constants.GroupStandardID, constants.GroupP2PID}
	if !reflect.DeepEqual(options.prefs.Groups, wantGroups) || options.prefs.Keepalive != 15 || !options.prefs.UseIP {
		t.Fatalf("options = %+v", options)
	}
	if !options.provided["token"] || !options.provided["group"] {
		t.Fatalf("provided = %v", options.provided)
	}
}

func TestParseGenerateOptionsRejectsInvalidInput(t *testing.T) {
	tests := [][]string{
		{"-g", "unknown"},
		{"-e", "-g", "dedicated"},
		{"-d", "not-an-ip"},
		{"-k", "65536"},
		{"unexpected"},
		{"-g"},
	}
	for _, args := range tests {
		if _, err := parseGenerateOptions(args); err == nil {
			t.Errorf("parseGenerateOptions(%v) succeeded", args)
		}
	}
}

func TestValidateToken(t *testing.T) {
	valid := strings.Repeat("aB", 32)
	if actual, err := validateToken(" " + valid + " "); err != nil || actual != valid {
		t.Fatalf("validateToken() = %q, %v", actual, err)
	}
	for _, value := range []string{"", strings.Repeat("a", 63), strings.Repeat("g", 64)} {
		if _, err := validateToken(value); err == nil {
			t.Errorf("validateToken(%q) succeeded", value)
		}
	}
}

func TestResolvePrivateKey(t *testing.T) {
	token := strings.Repeat("a", 64)
	manager := ui.NewConsoleManager(strings.NewReader(""), &bytes.Buffer{})
	key, err := resolvePrivateKey(context.Background(), manager, fakeNordAPI{key: mainTestKey(1)}, token)
	if err != nil || key != mainTestKey(1) {
		t.Fatalf("resolvePrivateKey() = %q, %v", key, err)
	}
	_, err = resolvePrivateKey(context.Background(), manager, fakeNordAPI{keyErr: fmtError(client.ErrUnauthorized)}, token)
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("resolvePrivateKey() error = %v", err)
	}
	_, err = resolvePrivateKey(context.Background(), manager, fakeNordAPI{key: "invalid"}, token)
	if err == nil || !strings.Contains(err.Error(), "invalid private key") {
		t.Fatalf("resolvePrivateKey() error = %v", err)
	}
}

func fmtError(err error) error {
	return errors.Join(errors.New("request failed"), err)
}

func TestRunHelpUnknownAndInvalidToken(t *testing.T) {
	var output bytes.Buffer
	if code := run(context.Background(), []string{"help"}, strings.NewReader(""), &output); code != 0 {
		t.Fatalf("help exit code = %d", code)
	}
	if !strings.Contains(output.String(), "USAGE:") {
		t.Fatalf("help output = %q", output.String())
	}

	output.Reset()
	if code := run(context.Background(), []string{"unknown"}, strings.NewReader(""), &output); code != 2 {
		t.Fatalf("unknown exit code = %d", code)
	}

	output.Reset()
	if code := run(context.Background(), []string{"get-key", "-t", "bad"}, strings.NewReader(""), &output); code != 1 {
		t.Fatalf("invalid token exit code = %d", code)
	}
	if !strings.Contains(output.String(), "64 hexadecimal") {
		t.Fatalf("invalid token output = %q", output.String())
	}
}

func TestRunGenerate(t *testing.T) {
	workingDir := t.TempDir()
	previousDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error = %v", err)
	}
	if err := os.Chdir(workingDir); err != nil {
		t.Fatalf("Chdir() error = %v", err)
	}
	defer func() { _ = os.Chdir(previousDir) }()

	var output bytes.Buffer
	manager := ui.NewConsoleManager(strings.NewReader(""), &output)
	options := generateOptions{
		token:    strings.Repeat("a", 64),
		prefs:    models.UserPreferences{DNS: "1.1.1.1", Keepalive: 25},
		provided: map[string]bool{"token": true},
	}
	code := runGenerate(context.Background(), manager, fakeNordAPI{
		key:         mainTestKey(1),
		coordinates: models.Coordinates{},
		servers:     []models.RawServer{mainTestServer()},
	}, options)
	if code != 0 {
		t.Fatalf("runGenerate() exit code = %d, output = %q", code, output.String())
	}
	matches, err := filepath.Glob(filepath.Join(workingDir, "nordvpn_configs_*"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("generated directories = %v, error = %v", matches, err)
	}
}

func TestOptionHelpers(t *testing.T) {
	if !containsHelp([]string{"generate", "--help"}) || containsHelp([]string{"generate"}) {
		t.Fatal("containsHelp() returned an unexpected result")
	}

	token := strings.Repeat("a", 64)
	parsed, err := parseGetKeyOptions([]string{"--token", token})
	if err != nil || parsed != token {
		t.Fatalf("parseGetKeyOptions() = %q, %v", parsed, err)
	}
	for _, args := range [][]string{{"--unknown"}, {"extra"}} {
		if _, err := parseGetKeyOptions(args); err == nil {
			t.Fatalf("parseGetKeyOptions(%v) succeeded", args)
		}
	}

	groups, err := normalizeGroups([]string{" Standard ", "standard", "P2P"})
	if err != nil || !reflect.DeepEqual(groups, []string{constants.GroupStandardID, constants.GroupP2PID}) {
		t.Fatalf("normalizeGroups() = %v, %v", groups, err)
	}
	if err := validateGroupConflict(models.UserPreferences{Groups: []string{constants.GroupStandardID}}); err != nil {
		t.Fatalf("validateGroupConflict() error = %v", err)
	}
	if err := validateGroupConflict(models.UserPreferences{Groups: []string{constants.GroupDedicatedID}, ExcludeDedicated: true}); err == nil {
		t.Fatal("validateGroupConflict() accepted conflicting options")
	}
}

func TestResolvePrivateKeyPromptAndTransportFailure(t *testing.T) {
	token := strings.Repeat("a", 64)
	var output bytes.Buffer
	manager := ui.NewConsoleManager(strings.NewReader(token+"\n"), &output)
	key, err := resolvePrivateKey(context.Background(), manager, fakeNordAPI{key: mainTestKey(1)}, "")
	if err != nil || key != mainTestKey(1) {
		t.Fatalf("resolvePrivateKey() = %q, %v", key, err)
	}

	manager = ui.NewConsoleManager(strings.NewReader(""), &bytes.Buffer{})
	_, err = resolvePrivateKey(context.Background(), manager, fakeNordAPI{keyErr: errors.New("network unavailable")}, token)
	if err == nil || !strings.Contains(err.Error(), "retrieve NordLynx") || strings.Contains(err.Error(), "rejected") {
		t.Fatalf("resolvePrivateKey() error = %v", err)
	}
}

func TestRunGetKeyAndRuntimeErrors(t *testing.T) {
	token := strings.Repeat("a", 64)
	var output bytes.Buffer
	manager := ui.NewConsoleManager(strings.NewReader(""), &output)
	if code := runGetKey(context.Background(), manager, fakeNordAPI{key: mainTestKey(1)}, token); code != 0 {
		t.Fatalf("runGetKey() exit code = %d", code)
	}
	if !strings.Contains(output.String(), mainTestKey(1)) {
		t.Fatalf("runGetKey() output = %q", output.String())
	}

	output.Reset()
	manager = ui.NewConsoleManager(strings.NewReader(""), &output)
	if code := handleRuntimeError(manager, context.Canceled, false); code != 130 {
		t.Fatalf("handleRuntimeError(cancelled) = %d", code)
	}
	if code := handleRuntimeError(manager, errors.New("failed"), false); code != 1 {
		t.Fatalf("handleRuntimeError(failed) = %d", code)
	}
}

func TestRunGenerateInteractiveAndFailures(t *testing.T) {
	workingDir := t.TempDir()
	previousDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd() error = %v", err)
	}
	if err := os.Chdir(workingDir); err != nil {
		t.Fatalf("Chdir() error = %v", err)
	}
	defer func() { _ = os.Chdir(previousDir) }()

	token := strings.Repeat("a", 64)
	input := strings.NewReader(token + "\n\n\n\n\n")
	manager := ui.NewConsoleManager(input, &bytes.Buffer{})
	options := generateOptions{
		prefs:    models.UserPreferences{DNS: defaultDNS, Keepalive: 25},
		provided: map[string]bool{},
	}
	code := runGenerate(context.Background(), manager, fakeNordAPI{
		key:         mainTestKey(1),
		coordinates: models.Coordinates{},
		servers:     []models.RawServer{mainTestServer()},
	}, options)
	if code != 0 {
		t.Fatalf("runGenerate(interactive) exit code = %d", code)
	}

	manager = ui.NewConsoleManager(strings.NewReader(""), &bytes.Buffer{})
	invalid := generateOptions{
		token:    token,
		prefs:    models.UserPreferences{DNS: "invalid", Keepalive: 25},
		provided: map[string]bool{"token": true},
	}
	if code := runGenerate(context.Background(), manager, fakeNordAPI{key: mainTestKey(1)}, invalid); code != 1 {
		t.Fatalf("runGenerate(invalid preferences) exit code = %d", code)
	}

	failed := generateOptions{
		token:    token,
		prefs:    models.UserPreferences{DNS: defaultDNS, Keepalive: 25},
		provided: map[string]bool{"token": true},
	}
	if code := runGenerate(context.Background(), manager, fakeNordAPI{key: mainTestKey(1), serversErr: errors.New("failed")}, failed); code != 1 {
		t.Fatalf("runGenerate(fetch failure) exit code = %d", code)
	}
}

type mainFailingWriter struct{}

func (mainFailingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

type mainPatternFailWriter struct {
	reject string
	skip   int
	buffer bytes.Buffer
}

func (writer *mainPatternFailWriter) Write(value []byte) (int, error) {
	if strings.Contains(string(value), writer.reject) {
		if writer.skip == 0 {
			return 0, errors.New("write failed")
		}
		writer.skip--
	}
	return writer.buffer.Write(value)
}

func TestRunAndCommandsRejectOutputFailure(t *testing.T) {
	for _, args := range [][]string{
		{"help"},
		{"unknown"},
		{"get-key", "--unknown"},
		{"generate", "--unknown"},
		{"generate"},
	} {
		if code := run(context.Background(), args, strings.NewReader(""), mainFailingWriter{}); code != 1 {
			t.Errorf("run(%v) exit code = %d, want 1", args, code)
		}
	}

	manager := ui.NewConsoleManager(strings.NewReader(""), mainFailingWriter{})
	if code := runGetKey(context.Background(), manager, fakeNordAPI{key: mainTestKey(1)}, strings.Repeat("a", 64)); code != 1 {
		t.Fatalf("runGetKey() exit code = %d, want 1", code)
	}
}

func TestValidationDisplayFailure(t *testing.T) {
	for _, test := range []struct {
		reject string
		skip   int
	}{
		{"\r\033[K", 1},
		{"Token validated", 0},
	} {
		writer := &mainPatternFailWriter{reject: test.reject, skip: test.skip}
		manager := ui.NewConsoleManager(strings.NewReader(""), ui.TerminalOutput{Writer: writer, Width: 80})
		key, err := resolvePrivateKey(t.Context(), manager, fakeNordAPI{key: mainTestKey(1)}, strings.Repeat("a", 64))
		if key != "" || err == nil || manager.Err() == nil || !errors.Is(err, manager.Err()) {
			t.Errorf("display failure at %q: key returned %t, error %v", test.reject, key != "", err)
		}
	}
}

func TestGenerateAbortsWhenClearingPreferencesFails(t *testing.T) {
	t.Chdir(t.TempDir())
	writer := &mainPatternFailWriter{reject: "\033[2J", skip: 1}
	manager := ui.NewConsoleManager(strings.NewReader(strings.Repeat("a", 64)+"\n\n\n\n\n"), ui.TerminalOutput{Writer: writer, Width: 80})
	options := generateOptions{prefs: models.UserPreferences{DNS: defaultDNS, Keepalive: 25}}
	api := fakeNordAPI{key: mainTestKey(1), servers: []models.RawServer{mainTestServer()}}
	code := runGenerate(t.Context(), manager, api, options)
	if code != 1 || manager.Err() == nil || !strings.Contains(writer.buffer.String(), "Exclude dedicated IP servers?") {
		t.Fatalf("exit %d, error %v, output %q", code, manager.Err(), writer.buffer.String())
	}
	if files, err := os.ReadDir("."); err != nil || len(files) != 0 {
		t.Fatalf("unexpected output %v, error %v", files, err)
	}
}

func TestRunCoversCommandParseFailures(t *testing.T) {
	for _, test := range []struct {
		args []string
		want int
	}{
		{args: []string{"help", "extra"}, want: 2},
		{args: []string{"get-key", "--unknown"}, want: 2},
		{args: []string{"generate", "--unknown"}, want: 2},
	} {
		if code := run(context.Background(), test.args, strings.NewReader(""), &bytes.Buffer{}); code != test.want {
			t.Errorf("run(%v) exit code = %d, want %d", test.args, code, test.want)
		}
	}
}

func TestResolvePrivateKeyRejectsOutputFailure(t *testing.T) {
	manager := ui.NewConsoleManager(strings.NewReader(""), mainFailingWriter{})
	_, err := resolvePrivateKey(
		context.Background(),
		manager,
		fakeNordAPI{key: mainTestKey(1)},
		strings.Repeat("a", 64),
	)
	if err == nil || !strings.Contains(err.Error(), "write console output") {
		t.Fatalf("resolvePrivateKey() error = %v", err)
	}
}

func TestRunGenerateStopsAfterPromptOutputFailure(t *testing.T) {
	writer := &mainPatternFailWriter{reject: "Configuration Options"}
	manager := ui.NewConsoleManager(strings.NewReader("\n\n\n\n"), writer)
	options := generateOptions{
		token:    strings.Repeat("a", 64),
		prefs:    models.UserPreferences{DNS: defaultDNS, Keepalive: 25},
		provided: map[string]bool{},
	}
	code := runGenerate(context.Background(), manager, fakeNordAPI{key: mainTestKey(1)}, options)
	if code != 1 {
		t.Fatalf("runGenerate() exit code = %d, want 1", code)
	}
	if manager.Err() == nil {
		t.Fatal("console output error was not retained")
	}
}

func TestSuccessfulExitReportsStoredOutputFailure(t *testing.T) {
	manager := ui.NewConsoleManager(strings.NewReader(""), mainFailingWriter{})
	manager.Success("done")
	if code := successfulExit(manager); code != 1 {
		t.Fatalf("successfulExit() = %d, want 1", code)
	}

	manager = ui.NewConsoleManager(strings.NewReader(""), &bytes.Buffer{})
	if code := successfulExit(manager); code != 0 {
		t.Fatalf("successfulExit() = %d, want 0", code)
	}
}

func BenchmarkParseGenerateOptions(b *testing.B) {
	args := []string{"-t", strings.Repeat("a", 64), "-g", "standard", "p2p", "-k", "25", "-i", "-e", "-d", "1.1.1.1"}
	for b.Loop() {
		if _, err := parseGenerateOptions(args); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateToken(b *testing.B) {
	token := strings.Repeat("a", 64)
	for b.Loop() {
		if _, err := validateToken(token); err != nil {
			b.Fatal(err)
		}
	}
}

package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"nordgen/internal/models"
	"nordgen/internal/textutil"
	"nordgen/internal/wireguard"

	"golang.org/x/term"
)

const (
	maskChar              = '*'
	maxTokenReadBytes     = 1024
	maxRawSecretReadBytes = maxTokenReadBytes * 4
	maxLineDiscardBytes   = 4096
)

var (
	ErrCancelled    = errors.New("operation cancelled")
	ErrInputTooLong = errors.New("input exceeded maximum length")
)

type TerminalOutput struct {
	io.Writer
	Width int
}

type ConsoleManager struct {
	reader         *bufio.Reader
	inputFile      *os.File
	output         io.Writer
	inputTerminal  bool
	outputTerminal bool
	width          int
	outputMutex    sync.Mutex
	outputErr      error
	spinnerActive  atomic.Bool
	spinnerStop    chan struct{}
	spinnerExited  chan struct{}
	progressActive atomic.Bool
	progressMutex  sync.Mutex
	makeRaw        func(int) (*term.State, error)
	restore        func(int, *term.State) error
}

func NewConsoleManager(input io.Reader, output io.Writer) *ConsoleManager {
	manager := &ConsoleManager{
		reader:  bufio.NewReader(input),
		output:  output,
		makeRaw: term.MakeRaw,
		restore: term.Restore,
	}
	if inputFile, ok := input.(*os.File); ok {
		manager.inputFile = inputFile
		manager.inputTerminal = term.IsTerminal(int(inputFile.Fd()))
	}
	switch stream := output.(type) {
	case *os.File:
		fd := int(stream.Fd())
		var err error
		manager.width, _, err = term.GetSize(fd)
		manager.outputTerminal = err == nil || term.IsTerminal(fd)
	case TerminalOutput:
		manager.outputTerminal = true
		manager.width = stream.Width
	}
	if width, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && width > 0 {
		manager.width = width
	} else if manager.width <= 0 {
		manager.width = 80
	}
	return manager
}

func (c *ConsoleManager) applyColor(code, text string) string {
	if !c.outputTerminal {
		return text
	}
	return "\033[" + code + "m" + text + "\033[0m"
}

func (c *ConsoleManager) writef(format string, values ...any) bool {
	c.outputMutex.Lock()
	defer c.outputMutex.Unlock()
	if c.outputErr != nil {
		return false
	}
	_, err := fmt.Fprintf(c.output, format, values...)
	if err != nil {
		c.outputErr = err
		return false
	}
	return true
}

func (c *ConsoleManager) Err() error {
	c.outputMutex.Lock()
	defer c.outputMutex.Unlock()
	return c.outputErr
}

func (c *ConsoleManager) joinOutputError(err error) error {
	return errors.Join(err, c.Err())
}

func (c *ConsoleManager) ClearScreen() {
	if c.outputTerminal {
		c.writef("\033[2J\033[H")
	}
}

func (c *ConsoleManager) Header() {
	c.writef("%s\n%s  %s  %s\n%s\n",
		c.applyColor("96", "┌───────────────────────────────────┐"),
		c.applyColor("96", "│"), c.applyColor("1;97", "NordVPN Configuration Generator"), c.applyColor("96", "│"),
		c.applyColor("96", "└───────────────────────────────────┘"))
}

func (c *ConsoleManager) PromptSecret(message string) (secret string, returnErr error) {
	if !c.writef("%s: ", c.applyColor("1;97", message)) {
		return "", c.Err()
	}
	if !c.inputTerminal || c.inputFile == nil {
		input, err := c.readLine(maxTokenReadBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return "", errors.New("input ended before a value was read")
			}
			return "", err
		}
		c.writef("\n")
		if err := c.Err(); err != nil {
			return "", err
		}
		return textutil.TrimSpace(input), nil
	}

	oldState, err := c.makeRaw(int(c.inputFile.Fd()))
	if err != nil {
		c.writef("\r\n")
		return "", c.joinOutputError(fmt.Errorf("enable masked terminal input: %w", err))
	}
	defer func() {
		restoreErr := c.restore(int(c.inputFile.Fd()), oldState)
		returnErr = errors.Join(returnErr, restoreErr, c.Err())
		if returnErr != nil {
			secret = ""
		}
	}()
	return c.readMasked(c.inputFile)
}

func (c *ConsoleManager) readMasked(input io.Reader) (string, error) {
	buffer := make([]byte, 0, 64)
	oneByte := make([]byte, 1)
	for totalRead := 0; totalRead < maxRawSecretReadBytes; totalRead++ {
		n, readErr := input.Read(oneByte)
		if n == 0 {
			if readErr != nil {
				c.writef("\r\n")
				return "", c.joinOutputError(readErr)
			}
			c.writef("\r\n")
			return "", c.joinOutputError(io.ErrNoProgress)
		}

		value := oneByte[0]
		switch value {
		case '\r', '\n':
			if !c.writef("\r\n") {
				return "", c.Err()
			}
			return textutil.TrimSpace(string(buffer)), nil
		case 3:
			c.writef("\r\n")
			return "", c.joinOutputError(ErrCancelled)
		case 127, 8:
			if len(buffer) > 0 {
				buffer = buffer[:len(buffer)-1]
				if !c.writef("\b \b") {
					return "", c.Err()
				}
			}
		default:
			if value < 32 {
				continue
			}
			if len(buffer) >= maxTokenReadBytes {
				c.writef("\r\n")
				return "", c.joinOutputError(ErrInputTooLong)
			}
			buffer = append(buffer, value)
			if !c.writef("%c", maskChar) {
				return "", c.Err()
			}
		}
	}
	c.writef("\r\n")
	return "", c.joinOutputError(ErrInputTooLong)
}

func (c *ConsoleManager) readLine(limit int) (string, error) {
	var builder strings.Builder
	builder.Grow(64)
	for count := 0; ; count++ {
		value, _, err := c.reader.ReadRune()
		if err == io.EOF {
			if count == 0 {
				return "", io.EOF
			}
			break
		}
		if err != nil {
			return "", err
		}
		if value == '\n' {
			break
		}
		if count >= limit {
			for range maxLineDiscardBytes {
				discarded, _, err := c.reader.ReadRune()
				if errors.Is(err, io.EOF) || discarded == '\n' {
					return "", ErrInputTooLong
				}
				if err != nil {
					return "", err
				}
			}
			return "", errors.New("input exceeded maximum length without a line ending")
		}
		builder.WriteRune(value)
	}
	return strings.TrimSuffix(builder.String(), "\r"), nil
}

func (c *ConsoleManager) PromptPreferences(prefs models.UserPreferences, provided map[string]bool) (models.UserPreferences, error) {
	if !provided["dns"] || !provided["use_ip"] || !provided["keepalive"] || !provided["exclude_dedicated"] {
		c.Info("Configuration Options (Enter for default)")
	}
	var err error
	if !provided["dns"] {
		prefs.DNS, err = c.promptAddress("DNS IP", prefs.DNS)
	}
	if err == nil && !provided["use_ip"] {
		prefs.UseIP, err = c.promptBool("Use IP for endpoints?", prefs.UseIP)
	}
	if err == nil && !provided["keepalive"] {
		prefs.Keepalive, err = c.promptInt("PersistentKeepalive", prefs.Keepalive, 0, models.MaxKeepalive)
	}
	if err == nil && !provided["exclude_dedicated"] {
		prefs.ExcludeDedicated, err = c.promptBool("Exclude dedicated IP servers?", prefs.ExcludeDedicated)
	}
	prefs.DNS = textutil.TrimSpace(prefs.DNS)
	return prefs, err
}

func (c *ConsoleManager) promptString(message, defaultValue string, limit int) (string, error) {
	if !c.writef("%s [%s]: ", c.applyColor("1;97", message), c.applyColor("37", defaultValue)) {
		return "", c.Err()
	}
	input, err := c.readLine(limit)
	if errors.Is(err, io.EOF) || errors.Is(err, ErrInputTooLong) {
		return "", nil
	}
	return textutil.TrimSpace(input), err
}

func (c *ConsoleManager) promptAddress(message, defaultValue string) (string, error) {
	for {
		value, err := c.promptString(message, defaultValue, 4096)
		if err != nil {
			return "", err
		}
		if value == "" {
			value = defaultValue
		}
		address, err := wireguard.ParseAddress(value)
		if err == nil {
			return address.String(), nil
		}
		c.Fail("Enter a valid IPv4 or IPv6 address")
	}
}

func (c *ConsoleManager) promptBool(message string, defaultValue bool) (bool, error) {
	defaultString := "y/N"
	if defaultValue {
		defaultString = "Y/n"
	}
	for {
		input, err := c.promptString(message, defaultString, 16)
		if err != nil {
			return false, err
		}
		switch strings.ToLower(input) {
		case "":
			return defaultValue, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		default:
			c.Fail("Enter yes or no")
		}
	}
}

func (c *ConsoleManager) promptInt(message string, defaultValue, minimum, maximum int) (int, error) {
	for {
		value, err := c.promptString(message, strconv.Itoa(defaultValue), 4096)
		if err != nil {
			return 0, err
		}
		if value == "" {
			return defaultValue, nil
		}
		if parsed, ok := textutil.ParseDecimal(value); ok && parsed >= minimum && parsed <= maximum {
			return parsed, nil
		}
		c.Fail(fmt.Sprintf("Enter a value between %d and %d", minimum, maximum))
	}
}

func (c *ConsoleManager) StartStatus(message string) {
	if !c.outputTerminal {
		c.writef("%s\n", message)
		return
	}
	if c.spinnerActive.Swap(true) {
		return
	}

	c.spinnerStop = make(chan struct{})
	c.spinnerExited = make(chan struct{})
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	if !c.writef("\r\033[K%s %s", c.applyColor("96", frames[0]), message) {
		c.spinnerActive.Store(false)
		c.spinnerStop = nil
		c.spinnerExited = nil
		return
	}

	go func() {
		defer close(c.spinnerExited)
		index := 1
		ticker := time.NewTicker(80 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-c.spinnerStop:
				c.writef("\r\033[K")
				return
			case <-ticker.C:
				if !c.writef("\r\033[K%s %s", c.applyColor("96", frames[index%len(frames)]), message) {
					return
				}
				index++
			}
		}
	}()
}

func (c *ConsoleManager) StopStatus() {
	if !c.outputTerminal || !c.spinnerActive.Swap(false) {
		return
	}
	if c.spinnerStop != nil {
		close(c.spinnerStop)
		if c.spinnerExited != nil {
			<-c.spinnerExited
		}
		c.spinnerStop = nil
		c.spinnerExited = nil
	}
}

func (c *ConsoleManager) StartProgress(total int, message string) bool {
	if !c.outputTerminal || total <= 0 || c.Err() != nil || c.progressActive.Swap(true) {
		return false
	}
	c.UpdateProgress(0, total, message)
	if c.Err() != nil {
		c.progressActive.Store(false)
		return false
	}
	return true
}

func (c *ConsoleManager) UpdateProgress(current, total int, message string) {
	if !c.outputTerminal || !c.progressActive.Load() || total <= 0 || c.Err() != nil {
		return
	}
	c.progressMutex.Lock()
	defer c.progressMutex.Unlock()
	if current < 0 {
		current = 0
	}
	if current > total {
		current = total
	}
	const filled = "██████████████████████████████"
	const empty = "░░░░░░░░░░░░░░░░░░░░░░░░░░░░░░"
	const width = len(filled) / len("█")
	completed := int(float64(current) * float64(width) / float64(total))
	c.writef("\r\033[K\033[96m→\033[0m %s [\033[92m%s\033[37m%s\033[0m] %d/%d", message, filled[:completed*len("█")], empty[completed*len("░"):], current, total)
}

func (c *ConsoleManager) StopProgress() {
	if c.outputTerminal && c.progressActive.Swap(false) {
		c.writef("\n")
	}
}

func (c *ConsoleManager) Success(message string) {
	c.writef("%s %s\n", c.applyColor("92", "✓"), message)
}

func (c *ConsoleManager) Fail(message string) {
	c.writef("%s %s\n", c.applyColor("91", "✗"), message)
}

func (c *ConsoleManager) Info(message string) {
	c.writef("%s %s\n", c.applyColor("96", "→"), message)
}

func (c *ConsoleManager) ShowKey(key string) {
	if len(key) != 44 || c.width < len(key)+4 {
		c.writef("%s\n", c.applyColor("1;92", key))
		return
	}
	c.writef("%s\n%s %s %s\n%s\n",
		c.applyColor("92", "┌──────────── NordLynx Private Key ────────────┐"),
		c.applyColor("92", "│"), c.applyColor("1;92", key), c.applyColor("92", "│"),
		c.applyColor("92", "└──────────────────────────────────────────────┘"))
}

func (c *ConsoleManager) Summary(outputPath string, stats models.GenerationStats, duration float64) {
	values := [...]string{
		outputPath,
		strconv.Itoa(stats.Total + stats.Best),
		strconv.Itoa(stats.Total),
		strconv.Itoa(stats.Best),
		fmt.Sprintf("%.2fs", duration),
	}
	labels := [...]string{"Output Directory:", "Total Files Written:", " ├── Standard:", " └── Optimized:", "Duration:"}
	const labelWidth = len("Total Files Written:  ")
	pathWidth := min(c.width-labelWidth-5, utf8.RuneCountInString(outputPath))
	width := max(len(values[1]), len(values[4]), pathWidth)
	padding := labelWidth + width + 2 - len(" Complete ")
	c.writef("%s\n", c.applyColor("92", "┌"+strings.Repeat("─", padding/2)+" Complete "+strings.Repeat("─", padding-padding/2)+"┐"))
	border := c.applyColor("92", "│")
	for i, value := range values {
		label := labels[i]
		for {
			end := 0
			for range width {
				if end == len(value) {
					break
				}
				_, n := utf8.DecodeRuneInString(value[end:])
				end += n
			}
			c.writef("%s %s%-*s %s\n", border, c.applyColor("96", fmt.Sprintf("%-*s", labelWidth, label)), width, value[:end], border)
			if end == len(value) {
				break
			}
			value = value[end:]
			label = ""
		}
	}
	c.writef("%s\n", c.applyColor("92", "└"+strings.Repeat("─", width+labelWidth+2)+"┘"))
}

func (c *ConsoleManager) Wait() {
	if !c.inputTerminal || c.Err() != nil {
		return
	}
	if !c.writef("%s", c.applyColor("37", "Press Enter to exit... ")) {
		return
	}
	_, _ = c.readLine(4096)
}

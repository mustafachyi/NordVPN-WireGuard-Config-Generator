package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"nordgen/internal/client"
	"nordgen/internal/generator"
	"nordgen/internal/models"
	"nordgen/internal/textutil"
	"nordgen/internal/ui"
	"nordgen/internal/wireguard"
)

const defaultDNS = "103.86.96.100"

type nordAPI interface {
	GetKey(context.Context, string) (string, error)
	GetGeo(context.Context) (models.Coordinates, error)
	GetServers(context.Context) ([]models.RawServer, error)
}

func main() {
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	stopInputWatcher := closeInputOnCancellation(ctx, os.Stdin)

	exitCode := run(ctx, os.Args[1:], os.Stdin, os.Stdout)

	stopInputWatcher()
	stopSignals()
	os.Exit(exitCode)
}

func closeInputOnCancellation(ctx context.Context, input io.Closer) func() {
	stop := make(chan struct{})
	exited := make(chan struct{})

	go func() {
		defer close(exited)
		select {
		case <-ctx.Done():
			_ = input.Close()
		case <-stop:
		}
	}()

	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			close(stop)
			<-exited
		})
	}
}

func run(ctx context.Context, args []string, input io.Reader, output io.Writer) int {
	command, commandArgs, err := resolveCommand(args)
	if containsHelp(args) || command == "help" {
		if err := printHelp(output); err != nil {
			return 1
		}
		return 0
	}

	consoleManager := ui.NewConsoleManager(input, output)
	if err != nil {
		consoleManager.Fail(redactTokens(err.Error()))
		if consoleManager.Err() != nil || printHelp(output) != nil {
			return 1
		}
		return 2
	}

	var options generateOptions
	if command == "get-key" {
		options.token, err = parseGetKeyOptions(commandArgs)
	} else {
		options, err = parseGenerateOptions(commandArgs)
	}
	if err != nil {
		consoleManager.Fail(redactTokens(err.Error()))
		if consoleManager.Err() != nil {
			return 1
		}
		return 2
	}

	nordClient := client.NewNordClient()
	defer nordClient.CloseIdleConnections()
	if command == "get-key" {
		return runGetKey(ctx, consoleManager, nordClient, options.token)
	}
	return runGenerate(ctx, consoleManager, nordClient, options)
}

func containsHelp(args []string) bool {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			return true
		}
	}
	return false
}

func resolveCommand(args []string) (string, []string, error) {
	if len(args) == 0 {
		return "generate", nil, nil
	}
	switch args[0] {
	case "help":
		if len(args) != 1 {
			return "", nil, fmt.Errorf("help does not accept arguments")
		}
		return "help", nil, nil
	case "get-key", "generate":
		return args[0], args[1:], nil
	default:
		if strings.HasPrefix(args[0], "-") {
			return "generate", args, nil
		}
		return "", nil, fmt.Errorf("unknown command: %s", args[0])
	}
}

func resolvePrivateKey(ctx context.Context, consoleManager *ui.ConsoleManager, nordClient nordAPI, token string) (string, error) {
	if textutil.TrimSpace(token) == "" {
		prompted, err := consoleManager.PromptSecret("NordVPN access token")
		if err != nil {
			if contextErr := ctx.Err(); contextErr != nil {
				return "", contextErr
			}
			return "", err
		}
		token = prompted
	}
	normalizedToken, err := validateToken(token)
	if err != nil {
		return "", err
	}

	consoleManager.StartStatus("Validating token...")
	if err := consoleManager.Err(); err != nil {
		consoleManager.StopStatus()
		return "", fmt.Errorf("write console output: %w", err)
	}
	key, err := nordClient.GetKey(ctx, normalizedToken)
	consoleManager.StopStatus()
	if outputErr := consoleManager.Err(); outputErr != nil {
		return "", fmt.Errorf("write console output: %w", outputErr)
	}
	if err != nil {
		if errors.Is(err, client.ErrUnauthorized) {
			return "", fmt.Errorf("token was rejected by NordVPN")
		}
		return "", fmt.Errorf("retrieve NordLynx private key: %w", err)
	}
	if err := wireguard.ValidateKey(key); err != nil {
		return "", fmt.Errorf("NordVPN returned an invalid private key: %w", err)
	}
	consoleManager.Success("Token validated")
	if err := consoleManager.Err(); err != nil {
		return "", fmt.Errorf("write console output: %w", err)
	}
	return key, nil
}

func runGetKey(ctx context.Context, consoleManager *ui.ConsoleManager, nordClient nordAPI, token string) int {
	interactive := textutil.TrimSpace(token) == ""
	consoleManager.Header()
	if err := consoleManager.Err(); err != nil {
		return 1
	}
	key, err := resolvePrivateKey(ctx, consoleManager, nordClient, token)
	if err != nil {
		return handleRuntimeError(consoleManager, err, interactive)
	}
	consoleManager.ShowKey(key)
	if interactive {
		consoleManager.Wait()
		if err := ctx.Err(); err != nil {
			return handleRuntimeError(consoleManager, err, false)
		}
	}
	return successfulExit(consoleManager)
}

func runGenerate(ctx context.Context, consoleManager *ui.ConsoleManager, nordClient nordAPI, options generateOptions) int {
	interactive := textutil.TrimSpace(options.token) == ""
	promptPreferences := len(options.provided) == 0

	consoleManager.Header()
	if err := consoleManager.Err(); err != nil {
		return 1
	}
	key, err := resolvePrivateKey(ctx, consoleManager, nordClient, options.token)
	if err != nil {
		return handleRuntimeError(consoleManager, err, interactive)
	}

	preferences := options.prefs
	if promptPreferences {
		consoleManager.ClearScreen()
		preferences, err = consoleManager.PromptPreferences(preferences, options.provided)
		if contextErr := ctx.Err(); contextErr != nil {
			return handleRuntimeError(consoleManager, contextErr, false)
		}
		if err != nil {
			return handleRuntimeError(consoleManager, err, interactive)
		}
		consoleManager.ClearScreen()
		if err := consoleManager.Err(); err != nil {
			return 1
		}
	}

	configurationGenerator := generator.NewGenerator(nordClient, consoleManager)
	startedAt := time.Now()
	outputPath, err := configurationGenerator.Process(ctx, key, preferences)
	if err != nil {
		return handleRuntimeError(consoleManager, err, interactive)
	}

	consoleManager.ClearScreen()
	consoleManager.Summary(outputPath, configurationGenerator.Stats, time.Since(startedAt).Seconds())
	if interactive {
		consoleManager.Wait()
		if err := ctx.Err(); err != nil {
			return handleRuntimeError(consoleManager, err, false)
		}
	}
	return successfulExit(consoleManager)
}

func handleRuntimeError(consoleManager *ui.ConsoleManager, err error, wait bool) int {
	if errors.Is(err, ui.ErrCancelled) || errors.Is(err, context.Canceled) {
		consoleManager.Fail("Operation cancelled")
		if consoleManager.Err() != nil {
			return 1
		}
		return 130
	}
	consoleManager.Fail(err.Error())
	if wait {
		consoleManager.Wait()
	}
	return 1
}

func successfulExit(consoleManager *ui.ConsoleManager) int {
	if consoleManager.Err() != nil {
		return 1
	}
	return 0
}

func printHelp(output io.Writer) error {
	_, err := io.WriteString(output, `USAGE:
  nordgen [options]
  nordgen generate [options]
  nordgen get-key [options]

COMMANDS:
  generate    Generate WireGuard configurations (default)
  get-key     Extract the NordLynx private key from a token
  help        Show this help message

GENERATE OPTIONS:
  -t, --token              NordVPN access token (prompts if omitted)
  -d, --dns                DNS server IP (default: 103.86.96.100)
  -i, --ip                 Use IP addresses instead of hostnames for endpoints
  -k, --keepalive          PersistentKeepalive in seconds, 0-65535 (default: 25)
  -e, --exclude-dedicated  Exclude servers in the dedicated IP group
  -g, --group              Server groups to include; repeat or use a space-separated list
                           Valid groups: standard, p2p, dedicated, onion, double

GET-KEY OPTIONS:
  -t, --token              NordVPN access token

EXAMPLES:
  nordgen -t <token>
  nordgen -d 1.1.1.1 -k 15 -g standard p2p
  nordgen get-key -t <token>

`)
	return err
}

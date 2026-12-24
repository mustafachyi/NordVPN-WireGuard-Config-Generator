package generator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"nordgen/internal/constants"
	"nordgen/internal/models"
	"nordgen/internal/ui"
	"nordgen/internal/wireguard"
)

const (
	fileNameMaxLength  = 15
	directoryMaxLength = 64
)

type serverClient interface {
	GetGeo(context.Context) (models.Coordinates, error)
	GetServers(context.Context) ([]models.RawServer, error)
}

type fileJob struct {
	path    string
	content []byte
}

type filePathAllocator struct {
	nextSuffix map[string]int
}

type Generator struct {
	client         serverClient
	consoleManager *ui.ConsoleManager
	Stats          models.GenerationStats
	workingDir     string
	resolveDir     func(string) (string, error)
	now            func() time.Time
}

func NewGenerator(client serverClient, consoleManager *ui.ConsoleManager) *Generator {
	return &Generator{
		client:         client,
		consoleManager: consoleManager,
		workingDir:     ".",
		resolveDir:     filepath.Abs,
		now:            time.Now,
	}
}

func sanitizePathSegment(segment string) string {
	return canonicalPathSegment(segment, 0)
}

func canonicalPathSegment(segment string, maximumBytes int) string {
	segment = lowerName(segment)
	segment = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.C, r) || unicode.IsSpace(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, segment)

	segment = truncateUTF8(segment, maximumBytes)
	segment = strings.TrimRight(segment, ". ")
	if segment == "" {
		return "unknown"
	}

	if isWindowsReservedName(segment) {
		segment = strings.TrimRight(truncateUTF8("_"+segment, maximumBytes), ". ")
	}
	return segment
}

func isWindowsReservedName(segment string) bool {
	base, _, _ := strings.Cut(segment, ".")
	switch base {
	case "con", "prn", "aux", "nul", "clock$", "conin$", "conout$":
		return true
	}
	if !strings.HasPrefix(base, "com") && !strings.HasPrefix(base, "lpt") {
		return false
	}
	digit, width := utf8.DecodeRuneInString(base[3:])
	if len(base) != 3+width {
		return false
	}
	switch digit {
	case '1', '2', '3', '4', '5', '6', '7', '8', '9', '¹', '²', '³':
		return true
	default:
		return false
	}
}

func truncateUTF8(value string, maximumBytes int) string {
	if maximumBytes <= 0 || len(value) <= maximumBytes {
		return value
	}
	for maximumBytes > 0 && !utf8.ValidString(value[:maximumBytes]) {
		maximumBytes--
	}
	return value[:maximumBytes]
}

func (g *Generator) Process(ctx context.Context, privateKey string, prefs models.UserPreferences) (string, error) {
	g.Stats = models.GenerationStats{}
	if err := prefs.Validate(); err != nil {
		return "", err
	}
	if err := validateGroups(prefs); err != nil {
		return "", err
	}
	if err := wireguard.ValidateKey(privateKey); err != nil {
		return "", fmt.Errorf("invalid private key: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	g.consoleManager.StartStatus("Fetching data...")
	if err := g.consoleError(); err != nil {
		g.consoleManager.StopStatus()
		return "", err
	}

	type geoResult struct {
		coordinates models.Coordinates
		err         error
	}
	requestContext, cancelRequests := context.WithCancel(ctx)
	geoChannel := make(chan geoResult, 1)
	go func() {
		coordinates, err := g.client.GetGeo(requestContext)
		geoChannel <- geoResult{coordinates: coordinates, err: err}
	}()
	servers, err := g.client.GetServers(requestContext)
	if err == nil && len(servers) == 0 {
		err = errors.New("server data was empty")
	}
	if err != nil {
		cancelRequests()
	}
	geo := <-geoChannel
	cancelRequests()
	g.consoleManager.StopStatus()
	if err := ctx.Err(); err != nil {
		return "", g.withConsoleError(err)
	}
	if err := g.withConsoleError(err); err != nil {
		return "", err
	}
	g.consoleManager.Success("Fetched server data")
	if err := g.consoleError(); err != nil {
		return "", err
	}

	var observer *models.Coordinates
	if geo.err == nil && validCoordinates(geo.coordinates.Latitude, geo.coordinates.Longitude) {
		observer = &geo.coordinates
	} else {
		g.consoleManager.Info("Location unavailable; optimizing equal-load servers by name")
		if err := g.consoleError(); err != nil {
			return "", err
		}
	}

	g.consoleManager.StartStatus("Processing dataset...")
	if err := g.consoleError(); err != nil {
		g.consoleManager.StopStatus()
		return "", err
	}
	parsed := parseServers(servers, observer, prefs.Groups, prefs.ExcludeDedicated, prefs.UseIP)
	if err := ctx.Err(); err != nil {
		g.consoleManager.StopStatus()
		return "", g.withConsoleError(err)
	}
	sort.Slice(parsed, func(i, j int) bool {
		return serverLess(parsed[i], parsed[j])
	})

	uniqueServers := parsed[:0]
	seenHostnames := make(map[string]struct{}, len(parsed))
	for _, server := range parsed {
		if _, exists := seenHostnames[server.Hostname]; exists {
			continue
		}
		seenHostnames[server.Hostname] = struct{}{}
		uniqueServers = append(uniqueServers, server)
	}
	if len(uniqueServers) == 0 {
		g.consoleManager.StopStatus()
		return "", g.withConsoleError(fmt.Errorf("no servers matched filters"))
	}

	workingDir, err := g.resolveDir(g.workingDir)
	if err != nil {
		g.consoleManager.StopStatus()
		return "", g.withConsoleError(err)
	}
	now := g.now()
	outputName := fmt.Sprintf("nordvpn_configs_%s_%09d", now.Format("20060102_150405"), now.Nanosecond())
	temporaryRoot, err := os.MkdirTemp(workingDir, ".nordgen-")
	if err != nil {
		g.consoleManager.StopStatus()
		return "", g.withConsoleError(fmt.Errorf("create temporary output directory: %w", err))
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(temporaryRoot)
		}
	}()
	jobs, err := g.prepareJobs(temporaryRoot, uniqueServers, privateKey, prefs)
	g.consoleManager.StopStatus()
	if err := g.withConsoleError(err); err != nil {
		return "", err
	}
	g.consoleManager.Success("Dataset processed")
	if err := g.consoleError(); err != nil {
		return "", err
	}

	if err := g.writeJobsParallel(ctx, temporaryRoot, jobs); err != nil {
		return "", err
	}
	finalPath := filepath.Join(workingDir, outputName)
	if err := commitOutput(ctx, temporaryRoot, finalPath); err != nil {
		return "", err
	}
	committed = true
	g.consoleManager.Success("Configuration files written")
	if err := g.consoleError(); err != nil {
		return "", err
	}
	return finalPath, nil
}

func (g *Generator) prepareJobs(root string, servers []models.Server, privateKey string, prefs models.UserPreferences) ([]fileJob, error) {
	if err := secureOutputRoot(root); err != nil {
		return nil, fmt.Errorf("secure temporary output directory: %w", err)
	}
	return g.buildJobs(root, servers, privateKey, prefs)
}

func commitOutput(ctx context.Context, root, destination string) error {
	if _, err := os.Lstat(destination); err == nil {
		return fmt.Errorf("commit output directory: destination already exists: %s", destination)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect output destination: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(root, destination); err != nil {
		return fmt.Errorf("commit output directory: %w", err)
	}
	return nil
}

func validateGroups(prefs models.UserPreferences) error {
	var seen constants.GroupSet
	for _, group := range prefs.Groups {
		mask := constants.GroupMask(group)
		if mask == 0 {
			return fmt.Errorf("unknown server group identifier %q", group)
		}
		if seen&mask != 0 {
			return fmt.Errorf("duplicate server group identifier %q", group)
		}
		seen |= mask
		if prefs.ExcludeDedicated && group == constants.GroupDedicatedID {
			return fmt.Errorf("cannot require the dedicated group while excluding dedicated servers")
		}
	}
	return nil
}

func serverLess(left, right models.Server) bool {
	if left.Load != right.Load {
		return left.Load < right.Load
	}
	if left.Distance != right.Distance {
		return left.Distance < right.Distance
	}
	if left.Hostname != right.Hostname {
		return left.Hostname < right.Hostname
	}
	if left.Combo != right.Combo {
		return left.Combo < right.Combo
	}
	if left.Country != right.Country {
		return left.Country < right.Country
	}
	if left.City != right.City {
		return left.City < right.City
	}
	if left.Station != right.Station {
		return left.Station < right.Station
	}
	return left.PublicKey < right.PublicKey
}

func newFilePathAllocator(capacity int) *filePathAllocator {
	return &filePathAllocator{nextSuffix: make(map[string]int, capacity)}
}

func (allocator *filePathAllocator) allocate(directory, nameRoot string) string {
	base := filepath.Join(directory, nameRoot+".conf")
	suffix := allocator.nextSuffix[base]
	if suffix == 0 {
		allocator.nextSuffix[base] = 1
		return base
	}
	for {
		candidate := filepath.Join(directory, nameRoot+"_"+strconv.Itoa(suffix)+".conf")
		suffix++
		if allocator.nextSuffix[candidate] == 0 {
			allocator.nextSuffix[candidate] = 1
			allocator.nextSuffix[base] = suffix
			return candidate
		}
	}
}

func (g *Generator) buildJobs(root string, servers []models.Server, privateKey string, prefs models.UserPreferences) ([]fileJob, error) {
	template, err := wireguard.NewConfigTemplate(privateKey, prefs.DNS, prefs.Keepalive)
	if err != nil {
		return nil, err
	}
	type location struct{ combo, country, city string }
	directories := make(map[location]string)
	allocator := newFilePathAllocator(len(servers))
	jobs := make([]fileJob, len(servers), 2*len(servers))
	best := jobs[len(servers):]
	for index, server := range servers {
		key := location{server.Combo, server.Country, server.City}
		directory, seen := directories[key]
		var bestDirectory string
		if !seen {
			directory = filepath.Join(
				canonicalPathSegment(key.combo, directoryMaxLength),
				canonicalPathSegment(key.country, directoryMaxLength),
				canonicalPathSegment(key.city, directoryMaxLength),
			)
			bestDirectory = filepath.Join(root, "best_configs", directory)
			directory = filepath.Join(root, "configs", directory)
			directories[key] = directory
		}
		name := canonicalPathSegment(server.Name, fileNameMaxLength)
		endpoint := server.Hostname
		if prefs.UseIP {
			endpoint = server.Station
		}
		content, err := template.Render(server.PublicKey, endpoint)
		if err != nil {
			return nil, fmt.Errorf("server %s: %w", server.Hostname, err)
		}
		if !seen {
			path := allocator.allocate(bestDirectory, name)
			best = append(best, fileJob{path: path, content: content})
		}
		jobs[index] = fileJob{path: allocator.allocate(directory, name), content: content}
	}
	g.Stats = models.GenerationStats{Total: len(jobs), Best: len(best)}
	return jobs[:len(jobs)+len(best)], nil
}

func (g *Generator) writeJobsParallel(ctx context.Context, root string, jobs []fileJob) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(jobs) == 0 {
		return g.consoleError()
	}

	g.consoleManager.StartStatus("Preparing file system...")
	if err := g.consoleError(); err != nil {
		g.consoleManager.StopStatus()
		return err
	}
	err := prepareDirectories(ctx, root, jobs)
	g.consoleManager.StopStatus()
	if err := g.withConsoleError(err); err != nil {
		return err
	}
	g.consoleManager.Success("File system prepared")
	if err := g.consoleError(); err != nil {
		return err
	}

	progressEnabled := g.consoleManager.StartProgress(len(jobs), progressMessage)
	if err := g.consoleError(); err != nil {
		return err
	}

	workerContext, cancel := context.WithCancelCause(ctx)
	var next, completed atomic.Int64
	var workers, progress sync.WaitGroup
	if progressEnabled {
		progress.Go(func() { g.trackProgress(workerContext, cancel, &completed, len(jobs)) })
	}

	workerCount := min(len(jobs), 32, runtime.GOMAXPROCS(0)*2)
	for range workerCount {
		workers.Go(func() {
			for workerContext.Err() == nil {
				index := next.Add(1) - 1
				if index >= int64(len(jobs)) {
					return
				}
				job := jobs[index]
				if err := writeFileExclusive(job.path, job.content); err != nil {
					cancel(fmt.Errorf("write configuration files: %w", err))
					return
				}
				completed.Add(1)
			}
		})
	}
	workers.Wait()
	err = context.Cause(workerContext)
	cancel(nil)
	progress.Wait()
	g.consoleManager.StopProgress()

	if err := ctx.Err(); err != nil {
		return err
	}
	if err != nil {
		return err
	}
	return g.verifyCompletion(int(completed.Load()), len(jobs))
}

const progressMessage = "Writing all configs"

func (g *Generator) trackProgress(ctx context.Context, cancel context.CancelCauseFunc, completed *atomic.Int64, total int) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			g.consoleManager.UpdateProgress(int(completed.Load()), total, progressMessage)
			if err := g.consoleError(); err != nil {
				cancel(err)
				return
			}
		case <-ctx.Done():
			g.consoleManager.UpdateProgress(int(completed.Load()), total, progressMessage)
			return
		}
	}
}

func (g *Generator) verifyCompletion(completed, total int) error {
	if err := g.consoleError(); err != nil {
		return err
	}
	if completed != total {
		return errors.New("configuration write stopped before completion")
	}
	return nil
}

func prepareDirectories(ctx context.Context, root string, jobs []fileJob) error {
	directories := make(map[string]struct{})
	ordered := make([]string, 0)
	for _, job := range jobs {
		parent := filepath.Dir(job.path)
		if _, exists := directories[parent]; exists {
			continue
		}
		relative, err := filepath.Rel(root, parent)
		if err != nil || !filepath.IsLocal(relative) {
			return fmt.Errorf("configuration path escapes output root: %s", parent)
		}
		for ; relative != "."; relative = filepath.Dir(relative) {
			directory := filepath.Join(root, relative)
			if _, exists := directories[directory]; exists {
				break
			}
			directories[directory] = struct{}{}
			ordered = append(ordered, directory)
		}
	}
	sort.Strings(ordered)
	for _, directory := range ordered {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := createDirectory(directory); err != nil {
			return fmt.Errorf("prepare output directories: %w", err)
		}
	}
	return nil
}

func writeFileExclusive(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	return writeAndClose(file, content)
}

func writeAndClose(file *os.File, content []byte) error {
	_, writeErr := file.Write(content)
	closeErr := file.Close()
	result := errors.Join(writeErr, closeErr)
	if result == nil {
		return nil
	}
	return errors.Join(result, os.Remove(file.Name()))
}

func (g *Generator) consoleError() error {
	if err := g.consoleManager.Err(); err != nil {
		return fmt.Errorf("write console output: %w", err)
	}
	return nil
}

func (g *Generator) withConsoleError(err error) error {
	return errors.Join(err, g.consoleError())
}

// Command ruspell provides a streaming CLI for Russian spellchecking, EN<->RU keyboard
// layout repair, 1->2 / 2->1 segmentation, JSON diagnostics, and ordered multi-worker TSV processing.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/DimaKorshikov/ruspeller"
)

const (
	defaultMaxLineBytes = 4 << 20 // 4 MiB per input line
	maxAllowedQueue     = 4096
	maxAllowedWorkers   = 256
)

var errLineTooLong = errors.New("input line exceeds --max-line-bytes limit")

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	case "version", "--version":
		fmt.Fprintf(stdout, "ruspell %s (abi=%d, model_schema=%d)\n",
			ruspell.Version, ruspell.ABIVersion, ruspell.ModelSchemaVersion)
		return 0
	case "info":
		return runInfo(args[1:], stdout, stderr)
	case "fix":
		return runFixOrLayout(args[1:], false, stdin, stdout, stderr)
	case "layout":
		return runFixOrLayout(args[1:], true, stdin, stdout, stderr)
	case "check":
		return runCheck(args[1:], stdin, stdout, stderr)
	case "tsv":
		return runTSV(args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "ruspell: unknown subcommand %q\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: ruspell <command> [flags] [text...]

Commands:
  fix      Fix keyboard layout, spelling typos, and split/merge errors (args or stdin)
  layout   Fix EN<->RU keyboard layout only (args or stdin)
  check    Inspect text and emit structured corrections (--json)
  tsv      Stream and process a TSV column in deterministic order (--workers N)
  info     Show engine version, contracts, and loaded model stats
  version  Show engine version and ABI/schema constants

Run "ruspell <command> -h" for command-specific flags.
`)
}

func loadEngineForCLI(modelDir string) (*ruspell.Engine, error) {
	if modelDir == "" || strings.EqualFold(modelDir, "none") {
		return ruspell.New(), nil
	}
	return ruspell.Load(modelDir)
}

func parseProfile(name string) (ruspell.Profile, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "safe":
		return ruspell.ProfileSafe, nil
	case "balanced":
		return ruspell.ProfileBalanced, nil
	default:
		return ruspell.ProfileSafe, fmt.Errorf("invalid --profile %q (expected safe or balanced)", name)
	}
}

// readLineLimited reads one line (stripping trailing \n or \r\n, while preserving a bare
// trailing \r at EOF) and enforces a strict byte limit on the line payload so unbounded
// streams without newlines cannot exhaust memory.
func readLineLimited(br *bufio.Reader, maxBytes int) (string, bool, error) {
	if maxBytes <= 0 {
		maxBytes = defaultMaxLineBytes
	}
	// Allow up to maxBytes + 2 raw bytes before stripping CRLF (without int overflow)
	// so a maxBytes-length line ending in "\r\n" across a 64 KiB ReadSlice boundary works.
	hardRawCap := math.MaxInt
	if maxBytes <= math.MaxInt-2 {
		hardRawCap = maxBytes + 2
	}
	var buf []byte
	hadLF := false
	for {
		frag, err := br.ReadSlice('\n')
		if len(frag) > hardRawCap-len(buf) {
			return "", false, fmt.Errorf("%w (%d bytes)", errLineTooLong, maxBytes)
		}
		buf = append(buf, frag...)
		if err == nil {
			hadLF = true
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(buf) == 0 {
				return "", false, io.EOF
			}
			break
		}
		return "", false, err
	}

	if hadLF {
		buf = bytes.TrimSuffix(buf, []byte{'\n'})
		buf = bytes.TrimSuffix(buf, []byte{'\r'})
	}
	if len(buf) > maxBytes {
		return "", false, fmt.Errorf("%w (%d bytes)", errLineTooLong, maxBytes)
	}
	if !utf8.Valid(buf) {
		return "", false, errors.New("input contains invalid UTF-8")
	}
	return string(buf), true, nil
}

func runInfo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("info", flag.ContinueOnError)
	fs.SetOutput(stderr)
	modelDir := fs.String("model", "model", "path to model directory (or 'none')")
	asJSON := fs.Bool("json", false, "output info as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	eng, err := loadEngineForCLI(*modelDir)
	if err != nil {
		fmt.Fprintf(stderr, "ruspell info: %v\n", err)
		return 1
	}
	st := eng.Stats()
	m := eng.Manifest()

	type infoPayload struct {
		Version            string            `json:"version"`
		ABIVersion         int               `json:"abi_version"`
		ModelSchemaVersion int               `json:"model_schema_version"`
		Stats              ruspell.Stats     `json:"stats"`
		Manifest           *ruspell.Manifest `json:"manifest,omitempty"`
	}
	payload := infoPayload{
		Version:            ruspell.Version,
		ABIVersion:         ruspell.ABIVersion,
		ModelSchemaVersion: ruspell.ModelSchemaVersion,
		Stats:              st,
		Manifest:           m,
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(payload); err != nil {
			fmt.Fprintf(stderr, "ruspell info: write stdout: %v\n", err)
			return 1
		}
		return 0
	}
	_, err = fmt.Fprintf(stdout,
		"ruspell %s (abi=%d, model_schema=%d)\nmodel_version=%s unigrams=%d valid_words=%d bigrams=%d delete_keys=%d\n",
		ruspell.Version, ruspell.ABIVersion, ruspell.ModelSchemaVersion,
		st.ModelVersion, st.Unigrams, st.ValidWords, st.Bigrams, st.DeleteKeys)
	if err != nil {
		fmt.Fprintf(stderr, "ruspell info: write stdout: %v\n", err)
		return 1
	}
	return 0
}

func runFixOrLayout(args []string, layoutOnly bool, stdin io.Reader, stdout, stderr io.Writer) int {
	cmdName := "fix"
	defaultModel := "model"
	if layoutOnly {
		cmdName = "layout"
		defaultModel = "none"
	}
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	modelDir := fs.String("model", defaultModel, "path to model directory (or 'none')")
	profileStr := fs.String("profile", "safe", "safe | balanced")
	noLayout := fs.Bool("no-layout", false, "disable EN<->RU keyboard layout repair")
	noBigrams := fs.Bool("no-bigrams", false, "disable contextual bigram scoring")
	noSeg := fs.Bool("no-seg", false, "disable 1->2 split and 2->1 merge")
	maxLine := fs.Int("max-line-bytes", defaultMaxLineBytes, "maximum allowed bytes per input line")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *maxLine <= 0 {
		fmt.Fprintf(stderr, "ruspell %s: --max-line-bytes must be positive\n", cmdName)
		return 2
	}
	prof, err := parseProfile(*profileStr)
	if err != nil {
		fmt.Fprintf(stderr, "ruspell %s: %v\n", cmdName, err)
		return 2
	}
	eng, err := loadEngineForCLI(*modelDir)
	if err != nil {
		fmt.Fprintf(stderr, "ruspell %s: %v\n", cmdName, err)
		return 1
	}
	opts := ruspell.Options{
		Profile:             prof,
		DisableLayout:       *noLayout,
		DisableBigrams:      *noBigrams,
		DisableSegmentation: *noSeg,
	}

	process := func(s string) string {
		if layoutOnly {
			return eng.FixLayout(s)
		}
		return eng.FixWithOptions(s, opts)
	}

	if fs.NArg() > 0 {
		text := strings.Join(fs.Args(), " ")
		if !utf8.ValidString(text) {
			fmt.Fprintf(stderr, "ruspell %s: input contains invalid UTF-8\n", cmdName)
			return 1
		}
		if _, err := io.WriteString(stdout, process(text)+"\n"); err != nil {
			fmt.Fprintf(stderr, "ruspell %s: write stdout: %v\n", cmdName, err)
			return 1
		}
		return 0
	}

	br := bufio.NewReaderSize(stdin, 64*1024)
	bw := bufio.NewWriterSize(stdout, 64*1024)
	for {
		line, ok, err := readLineLimited(br, *maxLine)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = bw.Flush()
			fmt.Fprintf(stderr, "ruspell %s: read stdin: %v\n", cmdName, err)
			return 1
		}
		if !ok {
			break
		}
		if _, err := bw.WriteString(process(line)); err != nil {
			fmt.Fprintf(stderr, "ruspell %s: write stdout: %v\n", cmdName, err)
			return 1
		}
		if err := bw.WriteByte('\n'); err != nil {
			fmt.Fprintf(stderr, "ruspell %s: write stdout: %v\n", cmdName, err)
			return 1
		}
	}
	if err := bw.Flush(); err != nil {
		fmt.Fprintf(stderr, "ruspell %s: flush stdout: %v\n", cmdName, err)
		return 1
	}
	return 0
}

func runCheck(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	modelDir := fs.String("model", "model", "path to model directory (or 'none')")
	profileStr := fs.String("profile", "safe", "safe | balanced")
	asJSON := fs.Bool("json", true, "emit structured JSON output")
	noLayout := fs.Bool("no-layout", false, "disable EN<->RU keyboard layout repair")
	noBigrams := fs.Bool("no-bigrams", false, "disable contextual bigram scoring")
	noSeg := fs.Bool("no-seg", false, "disable 1->2 split and 2->1 merge")
	findRepeats := fs.Bool("repeats", false, "detect consecutive duplicate words")
	maxLine := fs.Int("max-line-bytes", defaultMaxLineBytes, "maximum allowed bytes per input line")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *maxLine <= 0 {
		fmt.Fprintln(stderr, "ruspell check: --max-line-bytes must be positive")
		return 2
	}
	prof, err := parseProfile(*profileStr)
	if err != nil {
		fmt.Fprintf(stderr, "ruspell check: %v\n", err)
		return 2
	}
	eng, err := loadEngineForCLI(*modelDir)
	if err != nil {
		fmt.Fprintf(stderr, "ruspell check: %v\n", err)
		return 1
	}
	opts := ruspell.Options{
		Profile:             prof,
		DisableLayout:       *noLayout,
		DisableBigrams:      *noBigrams,
		DisableSegmentation: *noSeg,
		FindRepeatWords:     *findRepeats,
	}

	bw := bufio.NewWriterSize(stdout, 64*1024)
	enc := json.NewEncoder(bw)
	enc.SetEscapeHTML(false)

	emit := func(res ruspell.Result) error {
		if *asJSON {
			return enc.Encode(res)
		}
		if _, err := fmt.Fprintf(bw, "%s\n", res.Corrected); err != nil {
			return err
		}
		for _, c := range res.Corrections {
			if _, err := fmt.Fprintf(bw, "  [%s] %d:%d %q -> %q (conf=%.2f)\n",
				c.Kind, c.Row, c.Col, c.Word, c.Corrected, c.Confidence); err != nil {
				return err
			}
		}
		return nil
	}

	if fs.NArg() > 0 {
		text := strings.Join(fs.Args(), " ")
		if !utf8.ValidString(text) {
			fmt.Fprintln(stderr, "ruspell check: input contains invalid UTF-8")
			return 1
		}
		if err := emit(eng.CheckWithOptions(text, opts)); err != nil {
			fmt.Fprintf(stderr, "ruspell check: write stdout: %v\n", err)
			return 1
		}
		if err := bw.Flush(); err != nil {
			fmt.Fprintf(stderr, "ruspell check: flush stdout: %v\n", err)
			return 1
		}
		return 0
	}

	br := bufio.NewReaderSize(stdin, 64*1024)
	for {
		line, ok, err := readLineLimited(br, *maxLine)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = bw.Flush()
			fmt.Fprintf(stderr, "ruspell check: read stdin: %v\n", err)
			return 1
		}
		if !ok {
			break
		}
		if err := emit(eng.CheckWithOptions(line, opts)); err != nil {
			fmt.Fprintf(stderr, "ruspell check: write stdout: %v\n", err)
			return 1
		}
	}
	if err := bw.Flush(); err != nil {
		fmt.Fprintf(stderr, "ruspell check: flush stdout: %v\n", err)
		return 1
	}
	return 0
}

type tsvJob struct {
	seq  uint64
	line string
}

type tsvResult struct {
	seq  uint64
	line string
}

func processTSVLine(eng *ruspell.Engine, opts ruspell.Options, line string, col int, keepOrig bool) string {
	if line == "" {
		return ""
	}
	cols := strings.Split(line, "\t")
	if col < 0 || col >= len(cols) {
		if keepOrig {
			return line + "\t"
		}
		return line
	}
	fixed := eng.FixWithOptions(cols[col], opts)
	if keepOrig {
		return line + "\t" + fixed
	}
	cols[col] = fixed
	return strings.Join(cols, "\t")
}

func runTSV(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tsv", flag.ContinueOnError)
	fs.SetOutput(stderr)
	modelDir := fs.String("model", "model", "path to model directory (or 'none')")
	profileStr := fs.String("profile", "safe", "safe | balanced")
	col := fs.Int("col", 0, "0-based TSV column index to correct")
	workers := fs.Int("workers", runtime.GOMAXPROCS(0), "number of concurrent worker goroutines")
	keepOrig := fs.Bool("keep-orig", false, "append corrected text as a new column instead of replacing --col")
	noLayout := fs.Bool("no-layout", false, "disable EN<->RU keyboard layout repair")
	noBigrams := fs.Bool("no-bigrams", false, "disable contextual bigram scoring")
	noSeg := fs.Bool("no-seg", false, "disable 1->2 split and 2->1 merge")
	maxLine := fs.Int("max-line-bytes", defaultMaxLineBytes, "maximum allowed bytes per input line")
	maxQueue := fs.Int("max-queue", 0, "maximum in-flight lines across workers and reorder buffer (0 -> workers*4)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *col < 0 {
		fmt.Fprintln(stderr, "ruspell tsv: --col must be >= 0")
		return 2
	}
	if *workers < 1 || *workers > maxAllowedWorkers {
		fmt.Fprintf(stderr, "ruspell tsv: --workers must be in 1..%d\n", maxAllowedWorkers)
		return 2
	}
	if *maxLine <= 0 {
		fmt.Fprintln(stderr, "ruspell tsv: --max-line-bytes must be positive")
		return 2
	}
	if *maxQueue < 0 || *maxQueue > maxAllowedQueue {
		fmt.Fprintf(stderr, "ruspell tsv: --max-queue must be in 0..%d\n", maxAllowedQueue)
		return 2
	}
	prof, err := parseProfile(*profileStr)
	if err != nil {
		fmt.Fprintf(stderr, "ruspell tsv: %v\n", err)
		return 2
	}

	effectiveWorkers := *workers
	queueCap := *maxQueue
	if queueCap <= 0 {
		queueCap = effectiveWorkers * 4
		if queueCap > maxAllowedQueue {
			queueCap = maxAllowedQueue
		}
	} else if effectiveWorkers > queueCap {
		// Respect an explicitly smaller --max-queue by capping launched workers too.
		effectiveWorkers = queueCap
	}

	eng, err := loadEngineForCLI(*modelDir)
	if err != nil {
		fmt.Fprintf(stderr, "ruspell tsv: %v\n", err)
		return 1
	}
	opts := ruspell.Options{
		Profile:             prof,
		DisableLayout:       *noLayout,
		DisableBigrams:      *noBigrams,
		DisableSegmentation: *noSeg,
	}

	// Single-worker fast path (also used when --max-queue=1): zero channels, zero reorder overhead
	if effectiveWorkers == 1 {
		br := bufio.NewReaderSize(stdin, 64*1024)
		bw := bufio.NewWriterSize(stdout, 64*1024)
		for {
			line, ok, err := readLineLimited(br, *maxLine)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				_ = bw.Flush()
				fmt.Fprintf(stderr, "ruspell tsv: read stdin: %v\n", err)
				return 1
			}
			if !ok {
				break
			}
			if _, err := bw.WriteString(processTSVLine(eng, opts, line, *col, *keepOrig)); err != nil {
				fmt.Fprintf(stderr, "ruspell tsv: write stdout: %v\n", err)
				return 1
			}
			if err := bw.WriteByte('\n'); err != nil {
				fmt.Fprintf(stderr, "ruspell tsv: write stdout: %v\n", err)
				return 1
			}
		}
		if err := bw.Flush(); err != nil {
			fmt.Fprintf(stderr, "ruspell tsv: flush stdout: %v\n", err)
			return 1
		}
		return 0
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// windowSem strictly bounds total in-flight lines (jobs + workers + results + reorder map)
	// so out-of-order completion can never cause unbounded memory growth.
	windowSem := make(chan struct{}, queueCap)
	jobs := make(chan tsvJob, queueCap)
	results := make(chan tsvResult, queueCap)

	var readErrMu sync.Mutex
	var readErr error
	setReadErr := func(e error) {
		readErrMu.Lock()
		if readErr == nil {
			readErr = e
		}
		readErrMu.Unlock()
	}

	var readerWG sync.WaitGroup
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		defer close(jobs)
		br := bufio.NewReaderSize(stdin, 64*1024)
		var seq uint64
		for {
			select {
			case <-ctx.Done():
				return
			case windowSem <- struct{}{}:
			}
			line, ok, err := readLineLimited(br, *maxLine)
			if errors.Is(err, io.EOF) || !ok && err == nil {
				<-windowSem
				return
			}
			if err != nil {
				<-windowSem
				setReadErr(err)
				cancel()
				return
			}
			select {
			case jobs <- tsvJob{seq: seq, line: line}:
				seq++
			case <-ctx.Done():
				<-windowSem
				return
			}
		}
	}()

	var workersWG sync.WaitGroup
	workersWG.Add(effectiveWorkers)
	for w := 0; w < effectiveWorkers; w++ {
		go func() {
			defer workersWG.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job, ok := <-jobs:
					if !ok {
						return
					}
					out := processTSVLine(eng, opts, job.line, *col, *keepOrig)
					select {
					case results <- tsvResult{seq: job.seq, line: out}:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}

	go func() {
		workersWG.Wait()
		close(results)
	}()

	bw := bufio.NewWriterSize(stdout, 64*1024)
	pending := make(map[uint64]string, queueCap)
	var nextSeq uint64
	var writeErr error

	for res := range results {
		if writeErr != nil {
			continue
		}
		pending[res.seq] = res.line
		for {
			outLine, ready := pending[nextSeq]
			if !ready {
				break
			}
			delete(pending, nextSeq)
			nextSeq++
			<-windowSem
			if _, err := bw.WriteString(outLine); err != nil {
				writeErr = err
				cancel()
				break
			}
			if err := bw.WriteByte('\n'); err != nil {
				writeErr = err
				cancel()
				break
			}
		}
	}

	// Wait for all worker goroutines (they exit immediately when ctx is canceled).
	workersWG.Wait()

	if writeErr != nil {
		// Do NOT block indefinitely on readerWG.Wait() when stdout already broke while an
		// external stdin (e.g. an open pipe) is still waiting for the next line.
		// In CLI mode we own os.Stdin and close it before os.Exit(1); for an injected
		// io.Reader in in-process callers/tests, the caller owns closing the reader to
		// unblock the background reader goroutine.
		if stdin == os.Stdin {
			_ = os.Stdin.Close()
		}
		fmt.Fprintf(stderr, "ruspell tsv: write stdout: %v\n", writeErr)
		return 1
	}
	readerWG.Wait()
	readErrMu.Lock()
	rErr := readErr
	readErrMu.Unlock()
	if rErr != nil {
		_ = bw.Flush()
		fmt.Fprintf(stderr, "ruspell tsv: read stdin: %v\n", rErr)
		return 1
	}
	if err := bw.Flush(); err != nil {
		fmt.Fprintf(stderr, "ruspell tsv: flush stdout: %v\n", err)
		return 1
	}
	return 0
}

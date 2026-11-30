// Command eval_ruspell runs the real Go ruspell engine over a JSONL corpus and
// reports exact predictions, throughput, cold-start latency, and 3-tier memory
// statistics (disk size, live HeapAlloc/RSS after load, peak RSS).
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/DimaKorshikov/ruspeller"
)

type evalOutput struct {
	Mode          string   `json:"mode"`
	Profile       string   `json:"profile"`
	ModelVersion  string   `json:"model_version"`
	Unigrams      int      `json:"unigrams"`
	ValidWords    int      `json:"valid_words"`
	Bigrams       int      `json:"bigrams"`
	DeleteKeys    int      `json:"delete_keys"`
	DiskMB        float64  `json:"disk_mb"`
	LoadMS        float64  `json:"load_ms"`
	HeapAllocMB   float64  `json:"heap_alloc_mb"`
	HeapObjects   uint64   `json:"heap_objects"`
	LoadRSSMB     float64  `json:"load_rss_mb"`
	PeakRSSMB     float64  `json:"peak_rss_mb"`
	Sentences     int      `json:"sentences"`
	Words         int      `json:"words"`
	ElapsedMS     float64  `json:"elapsed_ms"`
	WordsPerSec   float64  `json:"words_per_sec"`
	Predictions   []string `json:"predictions"`
}

func readProcKB(field string) float64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, field+":") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				v, err := strconv.ParseFloat(fields[1], 64)
				if err == nil {
					return v / 1024.0
				}
			}
		}
	}
	return 0
}

func dirSizeMB(dir string) float64 {
	var total int64
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return float64(total) / (1024 * 1024)
}

func main() {
	modelDir := flag.String("model", "model", "path to model directory")
	profile := flag.String("profile", "safe", "safe | balanced")
	mode := flag.String("mode", "fix", "fix | layout")
	disableBigrams := flag.Bool("disable-bigrams", false, "disable contextual bigrams (for ablation)")
	disableRealWord := flag.Bool("disable-real-word-context", false, "disable real-word rare-form contextual disambiguation (for ablation)")
	disableSegmentation := flag.Bool("disable-segmentation", false, "disable 1->2 split and 2->1 merge (for ablation)")
	disableSplit := flag.Bool("disable-split", false, "disable 1->2 split and hyphenation (for ablation)")
	disableMerge := flag.Bool("disable-merge", false, "disable 2->1 and 3->1 merge (for ablation)")
	inputPath := flag.String("input", "", "JSON file containing array of strings")
	outPath := flag.String("output", "", "JSON output path")
	flag.Parse()

	if *inputPath == "" {
		fmt.Fprintln(os.Stderr, "--input is required")
		os.Exit(2)
	}

	rawIn, err := os.ReadFile(*inputPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read input: %v\n", err)
		os.Exit(1)
	}
	var texts []string
	if err := json.Unmarshal(rawIn, &texts); err != nil {
		fmt.Fprintf(os.Stderr, "parse input JSON: %v\n", err)
		os.Exit(1)
	}

	// Load engine and measure exact cold-start + steady-state memory
	t0 := time.Now()
	var eng *ruspell.Engine
	if *modelDir != "" && *modelDir != "none" {
		eng, err = ruspell.Load(*modelDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ruspell.Load(%q): %v\n", *modelDir, err)
			os.Exit(1)
		}
	} else {
		eng = ruspell.New()
	}
	loadMS := float64(time.Since(t0).Microseconds()) / 1000.0

	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	loadRSS := readProcKB("VmRSS")

	opts := ruspell.Options{
		Profile:                ruspell.ProfileSafe,
		DisableBigrams:         *disableBigrams,
		DisableRealWordContext: *disableRealWord,
		DisableSegmentation:    *disableSegmentation,
		DisableSplit:           *disableSplit,
		DisableMerge:           *disableMerge,
	}
	if *profile == "balanced" {
		opts.Profile = ruspell.ProfileBalanced
	}

	preds := make([]string, len(texts))
	wordCount := 0
	for _, t := range texts {
		wordCount += len(strings.Fields(t))
	}

	// Single-threaded timed pass for honest CPU throughput
	tRun := time.Now()
	if *mode == "layout" {
		for i, t := range texts {
			preds[i] = eng.FixLayout(t)
		}
	} else {
		for i, t := range texts {
			preds[i] = eng.FixWithOptions(t, opts)
		}
	}
	elapsedMS := float64(time.Since(tRun).Microseconds()) / 1000.0
	peakRSS := readProcKB("VmHWM")

	wps := 0.0
	if elapsedMS > 0 {
		wps = float64(wordCount) / (elapsedMS / 1000.0)
	}

	st := eng.Stats()
	res := evalOutput{
		Mode:         *mode,
		Profile:      *profile,
		ModelVersion: st.ModelVersion,
		Unigrams:     st.Unigrams,
		ValidWords:   st.ValidWords,
		Bigrams:      st.Bigrams,
		DeleteKeys:   st.DeleteKeys,
		DiskMB:       dirSizeMB(*modelDir),
		LoadMS:       loadMS,
		HeapAllocMB:  float64(ms.HeapAlloc) / (1024 * 1024),
		HeapObjects:  ms.HeapObjects,
		LoadRSSMB:    loadRSS,
		PeakRSSMB:    peakRSS,
		Sentences:    len(texts),
		Words:        wordCount,
		ElapsedMS:    elapsedMS,
		WordsPerSec:  wps,
		Predictions:  preds,
	}

	var w *bufio.Writer
	if *outPath != "" {
		f, err := os.Create(*outPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create output: %v\n", err)
			os.Exit(1)
		}
		defer f.Close()
		w = bufio.NewWriter(f)
	} else {
		w = bufio.NewWriter(os.Stdout)
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(res); err != nil {
		fmt.Fprintf(os.Stderr, "encode output: %v\n", err)
		os.Exit(1)
	}
	_ = w.Flush()
}

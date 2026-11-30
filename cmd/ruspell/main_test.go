package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DimaKorshikov/ruspeller"
)

func buildTinyTestModelDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	uni := "привет\t5000\nтелефон\t5000\nкупить\t5000\nмонитор\t3000\nобщем\t3000\nзнаю\t4000\nне\t100000\nватт\t200\nфотографий\t1000\nфотографии\t4000\nпоказ\t500\n"
	val := "ват\nкто-то\n"
	bi := "<num>\tватт\t200\nв\tобщем\t6000\nне\tзнаю\t6000\nпоказ\tфотографий\t500\n"
	if err := os.WriteFile(filepath.Join(dir, "unigrams.tsv"), []byte(uni), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "valid_words.tsv"), []byte(val), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bigrams.tsv"), []byte(bi), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCLIVersionAndInfo(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := run([]string{"version"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), ruspell.Version) {
		t.Fatalf("version failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	dir := buildTinyTestModelDir(t)
	out.Reset()
	errBuf.Reset()
	code = run([]string{"info", "--model", dir, "--json"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("info --json failed: code=%d err=%q", code, errBuf.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("info --json invalid JSON: %v\n%s", err, out.String())
	}
	if payload["version"] != ruspell.Version {
		t.Fatalf("unexpected info version: %v", payload["version"])
	}
}

func TestCLIFixLayoutAndCheckJSON(t *testing.T) {
	dir := buildTinyTestModelDir(t)

	// fix from args
	var out, errBuf bytes.Buffer
	code := run([]string{"fix", "--model", dir, "ghbdtn", "купитьтелефон", "лампа", "60", "ват"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("fix failed: code=%d err=%q", code, errBuf.String())
	}
	want := "привет купить телефон лампа 60 ватт\n"
	if out.String() != want {
		t.Fatalf("fix got %q, want %q", out.String(), want)
	}

	// layout from stdin (no model needed)
	out.Reset()
	errBuf.Reset()
	code = run([]string{"layout"}, strings.NewReader("ghbdtn vbh\nруддщ цщкдв\n"), &out, &errBuf)
	if code != 0 || out.String() != "привет мир\nhello world\n" {
		t.Fatalf("layout failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// check --json
	out.Reset()
	errBuf.Reset()
	code = run([]string{"check", "--json", "--model", dir, "показ фотографи и ктото"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("check --json failed: code=%d err=%q", code, errBuf.String())
	}
	var res ruspell.Result
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("check --json invalid JSON: %v", err)
	}
	if res.Corrected != "показ фотографий и кто-то" || !res.Changed || len(res.Corrections) != 2 {
		t.Fatalf("unexpected check result: %+v", res)
	}
}

func TestCLITSVDeterministicOrderWorkers1EqualsWorkers4(t *testing.T) {
	dir := buildTinyTestModelDir(t)

	var inBuf strings.Builder
	samples := []string{
		"купитьтелефон и манитор",
		"вообщем незнаю что делать",
		"лампа 60 ват и ктото",
		"показ фотографи",
		"ghbdtn, gj;fkeqcnf",
		"чистый текст без правок",
		"",
	}
	for i := 0; i < 400; i++ {
		s := samples[i%len(samples)]
		if s == "" {
			inBuf.WriteString("\n")
		} else {
			fmt.Fprintf(&inBuf, "row_%04d\t%s\tmeta_%d\n", i, s, i%7)
		}
	}
	input := inBuf.String()

	var out1, err1 bytes.Buffer
	code1 := run([]string{"tsv", "--model", dir, "--col", "1", "--workers", "1"}, strings.NewReader(input), &out1, &err1)
	if code1 != 0 {
		t.Fatalf("tsv workers=1 failed: code=%d err=%q", code1, err1.String())
	}

	var out4, err4 bytes.Buffer
	code4 := run([]string{"tsv", "--model", dir, "--col", "1", "--workers", "4", "--max-queue", "12"}, strings.NewReader(input), &out4, &err4)
	if code4 != 0 {
		t.Fatalf("tsv workers=4 failed: code=%d err=%q", code4, err4.String())
	}

	if out1.String() != out4.String() {
		t.Fatalf("tsv output mismatch between workers=1 (%d bytes) and workers=4 (%d bytes)",
			out1.Len(), out4.Len())
	}
	if !strings.Contains(out4.String(), "row_0000\tкупить телефон и монитор\tmeta_0\n") {
		t.Fatalf("expected repaired first row in TSV output, got prefix: %q", out4.String()[:min(120, out4.Len())])
	}

	// Verify --keep-orig appends corrected column
	var outKeep, errKeep bytes.Buffer
	codeKeep := run([]string{"tsv", "--model", dir, "--col", "1", "--workers", "2", "--keep-orig"},
		strings.NewReader("id1\tкупитьтелефон\n"), &outKeep, &errKeep)
	if codeKeep != 0 || outKeep.String() != "id1\tкупитьтелефон\tкупить телефон\n" {
		t.Fatalf("tsv --keep-orig failed: code=%d out=%q err=%q", codeKeep, outKeep.String(), errKeep.String())
	}
}

type failingWriter struct {
	failAfter int
	written   int
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.written >= f.failAfter {
		return 0, errors.New("broken pipe")
	}
	rem := f.failAfter - f.written
	if len(p) > rem {
		f.written += rem
		return rem, errors.New("broken pipe")
	}
	f.written += len(p)
	return len(p), nil
}

type failingReader struct {
	prefix []byte
	sent   bool
}

func (f *failingReader) Read(p []byte) (int, error) {
	if !f.sent {
		f.sent = true
		n := copy(p, f.prefix)
		return n, nil
	}
	return 0, errors.New("simulated read error")
}

func TestCLIErrorHandlingLimitsAndBrokenPipe(t *testing.T) {
	dir := buildTinyTestModelDir(t)

	// 1. Line length limit exceeded in fix & tsv (workers=4)
	longLine := strings.Repeat("а", 200) + "\n"
	var out, errBuf bytes.Buffer
	code := run([]string{"fix", "--model", dir, "--max-line-bytes", "64"}, strings.NewReader(longLine), &out, &errBuf)
	if code == 0 || !strings.Contains(errBuf.String(), "max-line-bytes") {
		t.Fatalf("expected max-line-bytes error in fix, got code=%d err=%q", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code = run([]string{"tsv", "--model", dir, "--workers", "4", "--max-line-bytes", "64"}, strings.NewReader("1\t"+longLine), &out, &errBuf)
	if code == 0 || !strings.Contains(errBuf.String(), "max-line-bytes") {
		t.Fatalf("expected max-line-bytes error in tsv, got code=%d err=%q", code, errBuf.String())
	}

	// 2. Read error in multi-worker tsv returns non-zero cleanly without hanging
	out.Reset()
	errBuf.Reset()
	fr := &failingReader{prefix: []byte("1\tкупитьтелефон\n")}
	code = run([]string{"tsv", "--model", dir, "--workers", "4"}, fr, &out, &errBuf)
	if code == 0 || !strings.Contains(errBuf.String(), "simulated read error") {
		t.Fatalf("expected read error in tsv, got code=%d err=%q", code, errBuf.String())
	}

	// 3. Closed stdout / broken pipe in multi-worker tsv exits cleanly without deadlock or panic
	// Use >64 KiB of input so bufio.Writer flushes mid-stream while workers are active!
	var many strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&many, "%04d\tкупитьтелефон и вообщем незнаю про лампа 60 ват\n", i)
	}
	fw := &failingWriter{failAfter: 16}
	errBuf.Reset()
	code = run([]string{"tsv", "--model", dir, "--workers", "4", "--max-queue", "8"}, strings.NewReader(many.String()), fw, &errBuf)
	if code == 0 || !strings.Contains(errBuf.String(), "broken pipe") {
		t.Fatalf("expected broken pipe error in tsv, got code=%d err=%q", code, errBuf.String())
	}

	// 4. Invalid UTF-8 rejected cleanly
	errBuf.Reset()
	code = run([]string{"fix", "--model", "none"}, bytes.NewReader([]byte{0xff, 0xfe, '\n'}), io.Discard, &errBuf)
	if code == 0 || !strings.Contains(errBuf.String(), "invalid UTF-8") {
		t.Fatalf("expected invalid UTF-8 error, got code=%d err=%q", code, errBuf.String())
	}

	// 5. Missing model directory returns non-zero
	errBuf.Reset()
	code = run([]string{"fix", "--model", filepath.Join(t.TempDir(), "missing"), "привет"}, strings.NewReader(""), io.Discard, &errBuf)
	if code == 0 {
		t.Fatalf("expected non-zero exit code for missing model directory")
	}

	// 6. Invalid --workers / --max-queue rejected BEFORE model loading (even with missing model dir)
	errBuf.Reset()
	code = run([]string{"tsv", "--model", filepath.Join(t.TempDir(), "missing"), "--workers", "9999"}, strings.NewReader(""), io.Discard, &errBuf)
	if code != 2 || !strings.Contains(errBuf.String(), "--workers") {
		t.Fatalf("expected exit 2 for huge --workers before load, got code=%d err=%q", code, errBuf.String())
	}
	errBuf.Reset()
	code = run([]string{"tsv", "--model", filepath.Join(t.TempDir(), "missing"), "--max-queue", "999999"}, strings.NewReader(""), io.Discard, &errBuf)
	if code != 2 || !strings.Contains(errBuf.String(), "--max-queue") {
		t.Fatalf("expected exit 2 for huge --max-queue before load, got code=%d err=%q", code, errBuf.String())
	}

	// 7. Explicit --max-queue smaller than --workers (e.g. --workers 4 --max-queue 1) works deterministically
	out.Reset()
	errBuf.Reset()
	code = run([]string{"tsv", "--model", dir, "--col", "1", "--workers", "4", "--max-queue", "1"},
		strings.NewReader("1\tкупитьтелефон\n2\tлампа 60 ват\n"), &out, &errBuf)
	if code != 0 || out.String() != "1\tкупить телефон\n2\tлампа 60 ватт\n" {
		t.Fatalf("--max-queue 1 failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}
}

func TestCLITSVBrokenPipeWithOpenPipeDoesNotHang(t *testing.T) {
	dir := buildTinyTestModelDir(t)
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()

	// Feed >64 KiB so bufio.Writer flushes and hits failingWriter, then keep pw OPEN
	// so reader goroutine blocks waiting for the next line!
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		line := "0001\tкупитьтелефон и вообщем незнаю про лампа 60 ват\n"
		for i := 0; i < 1500; i++ {
			if _, err := io.WriteString(pw, line); err != nil {
				return
			}
		}
		// Intentionally keep pw open until run() returns!
	}()

	fw := &failingWriter{failAfter: 16}
	var errBuf bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run([]string{"tsv", "--model", dir, "--workers", "4", "--max-queue", "8"}, pr, fw, &errBuf)
	}()

	select {
	case code := <-done:
		if code == 0 || !strings.Contains(errBuf.String(), "broken pipe") {
			t.Fatalf("expected broken pipe exit 1, got code=%d err=%q", code, errBuf.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runTSV hung on open stdin pipe after stdout broken pipe")
	}
	// Caller owns the injected pipe: closing it unblocks both reader and writer goroutines cleanly.
	_ = pr.Close()
	_ = pw.Close()
	select {
	case <-writerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("pipe writer goroutine did not exit after closing pipe")
	}
}

func TestReadLineLimitedCRLFAndEOFBoundaries(t *testing.T) {
	// 1. Exact 65535-byte payload + CRLF across the 64 KiB bufio boundary MUST succeed!
	payload := strings.Repeat("a", 65535)
	br := bufio.NewReaderSize(strings.NewReader(payload+"\r\nnext\n"), 64*1024)
	got, ok, err := readLineLimited(br, 65535)
	if err != nil || !ok || len(got) != 65535 {
		t.Fatalf("65535+CRLF failed: len=%d ok=%v err=%v", len(got), ok, err)
	}
	got2, ok, err := readLineLimited(br, 65535)
	if err != nil || !ok || got2 != "next" {
		t.Fatalf("second line after 65535+CRLF failed: got=%q ok=%v err=%v", got2, ok, err)
	}

	// 2. 65536-byte payload + LF with limit 65535 MUST fail!
	brOver := bufio.NewReaderSize(strings.NewReader(strings.Repeat("b", 65536)+"\n"), 64*1024)
	if _, _, err := readLineLimited(brOver, 65535); !errors.Is(err, errLineTooLong) {
		t.Fatalf("expected errLineTooLong for 65536+LF, got %v", err)
	}

	// 3. Bare trailing \r at EOF without \n MUST NOT be stripped as CRLF!
	brCR := bufio.NewReaderSize(strings.NewReader("abc\r"), 64)
	gotCR, ok, err := readLineLimited(brCR, 10)
	if err != nil || !ok || gotCR != "abc\r" {
		t.Fatalf("bare trailing CR at EOF should be preserved: got=%q ok=%v err=%v", gotCR, ok, err)
	}
	// And 5 bytes + bare \r at EOF (= 6 bytes payload) with limit 5 MUST fail!
	brCROver := bufio.NewReaderSize(strings.NewReader("abcde\r"), 64)
	if _, _, err := readLineLimited(brCROver, 5); !errors.Is(err, errLineTooLong) {
		t.Fatalf("expected errLineTooLong for 5+CR at EOF with limit 5, got %v", err)
	}

	// 4. math.MaxInt limit MUST NOT overflow (maxBytes + 2) and must read short lines cleanly!
	brMax := bufio.NewReaderSize(strings.NewReader("x\n"), 64)
	gotMax, ok, err := readLineLimited(brMax, math.MaxInt)
	if err != nil || !ok || gotMax != "x" {
		t.Fatalf("math.MaxInt limit failed on 1-byte line: got=%q ok=%v err=%v", gotMax, ok, err)
	}
}

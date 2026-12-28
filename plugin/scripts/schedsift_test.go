package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	examples = "../../examples/traces/"
	bad      = "../../tests/testdata/bad/"
)

func read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// runTool runs the CLI and returns exit code, stdout and stderr.
func runTool(t *testing.T, stdin []byte, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, bytes.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "trace.txt")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// mustRefuse checks that a file is refused with and without -fail.
func mustRefuse(t *testing.T, path string, want string) {
	t.Helper()
	for _, args := range [][]string{{path}, {"-fail", path}, {"-fail", "-cpus", "4", path}} {
		code, out, errs := runTool(t, nil, args...)
		if code != 2 || out != "" {
			t.Fatalf("%v: exit %d, stdout %q, stderr %q; want exit 2 and no stdout", args, code, out, errs)
		}
		if !strings.Contains(errs, "nothing was checked") || !strings.Contains(errs, want) {
			t.Fatalf("%v: stderr %q, want %q", args, errs, want)
		}
	}
}

func titles(r report) string {
	var b strings.Builder
	for _, f := range r.findings {
		b.WriteString(f.title + "\n")
	}
	return b.String()
}

func TestExamples(t *testing.T) {
	cases := []struct {
		file    string
		cpus    float64
		want    []string
		notWant []string
	}{
		{"cpu.txt", 4, []string{"GOMAXPROCS above the CPU limit: gomaxprocs=10", "Long GC stop-the-world pauses"}, nil},
		{"cpu.txt", 0, []string{"Long GC stop-the-world pauses"}, []string{"GOMAXPROCS above"}},
		{"cpu-gomaxprocs4.txt", 4, nil, []string{"GOMAXPROCS above", "Long GC"}},
		{"threads.txt", 0, []string{"OS threads piling up"}, []string{"CPU saturated"}},
		{"grow.txt", 0, []string{"Live heap grew"}, []string{"Heap held at a memory limit", "GC CPU high"}},
		{"cache-limit.txt", 0, []string{"Heap held at a memory limit", "Live heap grew"}, nil},
		{"gofmt.txt", 4, []string{"CPU saturated", "GC CPU high"}, []string{"GOMAXPROCS above"}},
		{"serve.txt", 4, nil, []string{"CPU", "GOMAXPROCS", "threads", "heap", "Heap", "pauses"}},
		{"recovered.txt", 4, nil, []string{"CPU", "GOMAXPROCS", "threads", "heap", "Heap", "pauses"}},
	}
	for _, c := range cases {
		tr, err := parse(c.file, read(t, examples+c.file))
		if err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		got := titles(analyze(tr, c.cpus))
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s -cpus %g: missing %q in\n%s", c.file, c.cpus, w, got)
			}
		}
		for _, w := range c.notWant {
			if strings.Contains(got, w) {
				t.Errorf("%s -cpus %g: unexpected %q in\n%s", c.file, c.cpus, w, got)
			}
		}
	}
}

func TestHealthyStaysQuiet(t *testing.T) {
	for _, f := range []string{"serve.txt", "recovered.txt"} {
		code, out, errs := runTool(t, nil, "-fail", "-cpus", "4", examples+f)
		if code != 0 || !strings.Contains(out, "No findings in the parts that were checked.") || errs != "" {
			t.Fatalf("%s: exit %d\n%s%s", f, code, out, errs)
		}
	}
}

func TestFailFlag(t *testing.T) {
	code, out, _ := runTool(t, nil, examples+"threads.txt")
	if code != 0 || !strings.Contains(out, "OS threads piling up") {
		t.Fatalf("without -fail: exit %d\n%s", code, out)
	}
	code, _, _ = runTool(t, nil, "-fail", examples+"threads.txt")
	if code != 1 {
		t.Fatalf("with -fail: exit %d, want 1", code)
	}
}

func TestStdin(t *testing.T) {
	code, out, _ := runTool(t, read(t, examples+"threads.txt"), "-")
	if code != 0 || !strings.Contains(out, "schedsift: standard input") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	code, out, errs := runTool(t, nil, "-")
	if code != 2 || out != "" || !strings.Contains(errs, "standard input is empty") {
		t.Fatalf("empty stdin: exit %d %q %q", code, out, errs)
	}
}

func TestCPUs(t *testing.T) {
	tr, err := parse("grow", read(t, "testdata/grow-go127.txt")) // gomaxprocs=4
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		cpus float64
		over bool
	}{{4, false}, {3.2, false}, {8, false}, {3, true}, {1, true}, {0.5, true}} {
		got := strings.Contains(titles(analyze(tr, c.cpus)), "GOMAXPROCS above")
		if got != c.over {
			t.Errorf("-cpus %g: finding %v, want %v", c.cpus, got, c.over)
		}
	}
	// Go's own minimum for a cgroup limit is 2.
	tr2, err := parse("detail", read(t, "testdata/detail-go127.txt")) // gomaxprocs=2
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(titles(analyze(tr2, 0.5)), "GOMAXPROCS above") {
		t.Error("gomaxprocs=2 with -cpus 0.5 reported, but Go itself uses 2")
	}
}

// Go 1.22 and Go 1.27 print the same lines apart from schedticks, and
// kubectl --timestamps prefixes must not change the result.
func TestFormats(t *testing.T) {
	for _, f := range []string{"grow-go122.txt", "grow-go127.txt", "timestamps.txt"} {
		tr, err := parse(f, read(t, "testdata/"+f))
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if len(tr.samples) < 10 || len(tr.cycles) < 10 {
			t.Fatalf("%s: %d samples, %d cycles", f, len(tr.samples), len(tr.cycles))
		}
		if got := titles(analyze(tr, 0)); !strings.Contains(got, "Live heap grew") {
			t.Errorf("%s: %s", f, got)
		}
	}
	a, _ := parse("x", read(t, "testdata/grow-go127.txt"))
	b, _ := parse("x", read(t, "testdata/timestamps.txt"))
	var ab, bb bytes.Buffer
	analyze(a, 2).write(&ab)
	analyze(b, 2).write(&bb)
	if ab.String() != bb.String() {
		t.Errorf("timestamps changed the report:\n%s\n---\n%s", ab.String(), bb.String())
	}
}

// dockerRecords wraps arbitrary chunks of real test traces, preserving
// record boundaries separately from the original text's line boundaries.
func dockerRecords(t *testing.T, chunks ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	for _, chunk := range chunks {
		err := encoder.Encode(map[string]string{
			"log": chunk, "stream": "stderr", "time": "2026-12-17T00:00:00Z",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out.Bytes()
}

func TestDockerJSON(t *testing.T) {
	plain := read(t, examples+"threads.txt")
	wrapped := read(t, examples+"threads-docker.jsonl")
	code, out, errs := runTool(t, plain, "-fail", "-")
	if code != 1 || errs != "" || !strings.Contains(out, "OS threads piling up") {
		t.Fatalf("plain trace: exit %d, stdout %q, stderr %q", code, out, errs)
	}
	minimal, err := json.Marshal(map[string]string{"log": string(plain)})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range [][]byte{
		wrapped,
		// Minimal records with only a log field also decode.
		minimal,
		// A physical Docker record need not be a complete trace line.
		dockerRecords(t, string(plain[:11]), string(plain[11:])),
		[]byte(string(plain) + `{"log":"application message"}` + "\n"),
	} {
		gotCode, gotOut, gotErrs := runTool(t, input, "-fail", "-")
		if gotCode != code || gotOut != out || gotErrs != errs {
			t.Fatalf("Docker trace: exit %d, stdout %q, stderr %q", gotCode, gotOut, gotErrs)
		}
	}
	for _, f := range []string{"serve.txt", "recovered.txt"} {
		input := dockerRecords(t, string(read(t, examples+f)))
		code, out, errs := runTool(t, input, "-fail", "-cpus", "4", "-")
		if code != 0 || errs != "" || !strings.Contains(out, "No findings in the parts that were checked.") {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", f, code, out, errs)
		}
	}
}

func TestRefusedDockerJSON(t *testing.T) {
	plain := read(t, examples+"threads.txt")
	wrapped := read(t, examples+"threads-docker.jsonl")
	// Avoid appending into the shared backing array of wrapped.
	appendRecord := func(record string) []byte { return []byte(string(wrapped) + record) }
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"crashed run", dockerRecords(t, string(read(t, bad+"crash.txt"))), "program crashed or failed"},
		{"mixed runs", dockerRecords(t, string(plain), string(plain)), "more than one process"},
		{"malformed record", appendRecord(`{"log":"cut`), "malformed or mixed Docker JSON log"},
		{"null log", appendRecord(`{"log":null}` + "\n"), "malformed or mixed Docker JSON log"},
		{"non-string log", appendRecord(`{"log":42}` + "\n"), "malformed or mixed Docker JSON log"},
		{"missing log", appendRecord(`{"stream":"stderr"}` + "\n"), "malformed or mixed Docker JSON log"},
		{"mixed plain after", appendRecord("ordinary text\n"), "malformed or mixed Docker JSON log"},
		{"mixed plain before", []byte("ordinary text\n" + string(wrapped)), "malformed or mixed Docker JSON log"},
		{"minimal mixed", []byte(`{"log":"message\n"}` + "\n" + string(plain)), "malformed or mixed Docker JSON log"},
		{"NUL in decoded text", dockerRecords(t, string(plain)+"\x00"), "not a text log"},
		{"cut decoded trace", dockerRecords(t, string(plain[:len(plain)-1])), "cut off"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mustRefuse(t, writeTemp(t, c.data), c.want)
		})
	}
}

func TestSchedDetail(t *testing.T) {
	for _, f := range []string{"detail-go122.txt", "detail-go127.txt"} {
		tr, err := parse(f, read(t, "testdata/"+f))
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, s := range tr.samples {
			if !s.detail || len(s.local) != s.gomaxprocs {
				t.Fatalf("%s line %d: detail %v, %d local queues for gomaxprocs=%d", f, s.line, s.detail, len(s.local), s.gomaxprocs)
			}
		}
		if got := titles(analyze(tr, 0)); !strings.Contains(got, "CPU saturated") {
			t.Errorf("%s: %s", f, got)
		}
	}
}

func TestRefusedFiles(t *testing.T) {
	mustRefuse(t, bad+"crash.txt", "the program crashed or failed (panic: assignment to entry in nil map)")
	mustRefuse(t, bad+"build-failed.txt", "Go build error")
	mustRefuse(t, bad+"go-run.txt", "more than one process")
	mustRefuse(t, bad+"cut.txt", "cut off")
	mustRefuse(t, filepath.Join(t.TempDir(), "missing.txt"), "no such file")
	mustRefuse(t, t.TempDir(), "")
}

func TestRefusedInputs(t *testing.T) {
	grow := read(t, "testdata/grow-go127.txt")
	growLines := strings.SplitAfter(string(grow), "\n")
	detail := read(t, "testdata/detail-go127.txt")
	rng := rand.New(rand.NewSource(1))
	random := make([]byte, 4096)
	rng.Read(random)
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(grow)
	zw.Close()

	// The last gc line of a trace, with a newline, but cut short: what a
	// program that exits while the runtime prints looks like.
	var lastGC int
	for i, l := range growLines {
		if strings.HasPrefix(l, "gc ") {
			lastGC = i
		}
	}
	exitCut := strings.Join(growLines[:lastGC], "") + growLines[lastGC][:40] + "\n"
	// Drop one gc line from the middle.
	var gap []string
	dropped := false
	for _, l := range growLines {
		if !dropped && strings.HasPrefix(l, "gc 5 ") {
			dropped = true
			continue
		}
		gap = append(gap, l)
	}
	// A scheddetail block with one P line missing.
	dl := strings.SplitAfter(string(detail), "\n")
	var missingP []string
	for i, l := range dl {
		if i > 0 && strings.HasPrefix(l, "  P1: ") {
			continue
		}
		missingP = append(missingP, l)
	}
	badSched := strings.Replace(string(grow), "idleprocs=", "idleprocs=99", 1)

	cases := []struct {
		name, data, want string
	}{
		{"empty", "", "is empty"},
		{"blank", " \n\n\t\n", "is empty"},
		{"random bytes", string(random), "not a text log"},
		{"NUL", "SCHED 0ms: \x00\n", "not a text log"},
		{"gzip", gz.String(), "not a text log"},
		{"text", "hello\nworld\n", "no SCHED or gc trace lines"},
		{"json", `{"Action":"pass","Package":"x"}` + "\n", "no SCHED or gc trace lines"},
		{"go test fail", "--- FAIL: TestX (0.00s)\n    x_test.go:5: boom\nFAIL\nFAIL\texample.com/x\t0.002s\nFAIL\n", "no SCHED or gc trace lines"},
		{"one sample", growLines[0], "needed"},
		{"two runs", string(grow) + string(grow), "more than one process"},
		{"exit cut", exitCut, "the last gc line is cut off"},
		{"gc gap", strings.Join(gap, ""), "1 gc lines are missing"},
		{"missing P line", strings.Join(missingP, ""), "scheddetail"},
		{"bad numbers", badSched, "malformed"},
		{"exit status", string(grow) + "exit status 1\n", "crashed or failed (exit status 1)"},
		{"fatal error", string(grow) + "fatal error: runtime: out of memory\n", "fatal error: runtime: out of memory"},
		{"killed", string(grow) + "signal: killed\n", "signal: killed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mustRefuse(t, writeTemp(t, []byte(c.data)), c.want)
		})
	}
}

// Every cut that ends partway through a trace line must be refused, and no
// cut may crash the parser.
func TestCutAtEveryByte(t *testing.T) {
	for _, f := range []string{"testdata/grow-go127.txt", "testdata/grow-go122.txt", "testdata/detail-go127.txt", examples + "threads.txt"} {
		data := read(t, f)
		for n := 1; n < len(data); n++ {
			cut := data[:n]
			_, err := parse("cut", cut)
			if data[n-1] == '\n' {
				continue // a shorter but complete log
			}
			lastLine := cut[bytes.LastIndexByte(cut, '\n')+1:]
			if err == nil && isTraceLine(string(lastLine)) {
				t.Fatalf("%s cut at %d bytes was accepted; last line %q", f, n, lastLine)
			}
			if err == nil && len(lastLine) > 0 && bytes.HasPrefix(lastLine, []byte("  ")) {
				t.Fatalf("%s cut at %d bytes inside a detail line was accepted", f, n)
			}
		}
	}
}

func TestDetailBlockCutAtLineBoundary(t *testing.T) {
	lines := strings.SplitAfter(string(read(t, "testdata/detail-go127.txt")), "\n")
	for n := 1; n <= len(lines); n++ {
		_, err := parse("cut", []byte(strings.Join(lines[:n], "")))
		last := lines[n-1]
		if strings.HasPrefix(last, "SCHED") || strings.HasPrefix(last, "  P0:") {
			if err == nil {
				t.Fatalf("cut after line %d (%q) accepted", n, strings.TrimSpace(last))
			}
		}
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"a", "b"}, {"-cpus", "-1", examples + "serve.txt"}, {"-cpus", "NaN", examples + "serve.txt"}, {"-nope", "x"}} {
		code, out, _ := runTool(t, nil, args...)
		if code != 2 || out != "" {
			t.Errorf("%v: exit %d, stdout %q", args, code, out)
		}
	}
	code, out, _ := runTool(t, nil, "-version")
	if code != 0 || out != "schedsift "+version+"\n" {
		t.Errorf("-version: %d %q", code, out)
	}
}

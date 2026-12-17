// Package tests runs schedsift end to end: it builds the tool and the
// made-up workload in examples/workload, runs the workload with
// GODEBUG=schedtrace,gctrace, and checks what schedsift reports, including
// runs it must refuse. It also runs every "$ " line in the README.
package tests

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var (
	tool     string
	workload string
	goBin    string
	baseEnv  []string
	tmpDir   string
)

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func TestMain(m *testing.M) {
	code := func() int {
		var err error
		tmpDir, err = os.MkdirTemp("", "schedsift-tests-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer os.RemoveAll(tmpDir)
		goBin = filepath.Join(runtime.GOROOT(), "bin", exe("go"))
		if _, err := os.Stat(goBin); err != nil {
			goBin = "go"
		}
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			switch k {
			case "GODEBUG", "GOMAXPROCS", "GOGC", "GOMEMLIMIT", "GOFLAGS", "GOTOOLCHAIN", "PATH":
				continue
			}
			baseEnv = append(baseEnv, kv)
		}
		path := filepath.Dir(goBin) + string(os.PathListSeparator) + os.Getenv("PATH")
		baseEnv = append(baseEnv, "PATH="+path, "GOTOOLCHAIN=local", "GOFLAGS=-mod=mod")
		tool = filepath.Join(tmpDir, exe("schedsift"))
		workload = filepath.Join(tmpDir, exe("workload"))
		for _, b := range [][]string{
			{"build", "-o", tool, "../plugin/scripts"},
			{"-C", "../examples/workload", "build", "-o", workload, "."},
		} {
			cmd := exec.Command(goBin, b...)
			cmd.Env = baseEnv
			if out, err := cmd.CombinedOutput(); err != nil {
				fmt.Fprintf(os.Stderr, "go %v: %v\n%s", b, err, out)
				return 1
			}
		}
		return m.Run()
	}()
	os.Exit(code)
}

// trace runs the workload with the given environment and returns the path
// of a file holding its standard error.
func trace(t *testing.T, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command(workload, args...)
	cmd.Env = append(append([]string{}, baseEnv...), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if _, ok := err.(*exec.ExitError); err != nil && !ok {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "trace.txt")
	if err := os.WriteFile(p, stderr.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

type result struct {
	code           int
	stdout, stderr string
}

func schedsift(t *testing.T, args ...string) result {
	t.Helper()
	cmd := exec.Command(tool, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return result{code, out.String(), errb.String()}
}

func must(t *testing.T, r result, code int, wants ...string) {
	t.Helper()
	if r.code != code {
		t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", r.code, code, r.stdout, r.stderr)
	}
	for _, w := range wants {
		if !strings.Contains(r.stdout+r.stderr, w) {
			t.Fatalf("missing %q\nstdout:\n%s\nstderr:\n%s", w, r.stdout, r.stderr)
		}
	}
}

const traceEnv = "GODEBUG=schedtrace=100,gctrace=1"

func TestHealthyServerStaysQuiet(t *testing.T) {
	p := trace(t, []string{traceEnv, "GOMAXPROCS=2"}, "-mode", "serve", "-d", "2s")
	r := schedsift(t, "-fail", "-cpus", "2", p)
	must(t, r, 0, "No findings in the parts that were checked.", "gomaxprocs=2")
}

func TestRecoveredPanicIsNotACrash(t *testing.T) {
	p := trace(t, []string{traceEnv, "GOMAXPROCS=2"}, "-mode", "recovered", "-d", "2s")
	data, _ := os.ReadFile(p)
	if !strings.Contains(string(data), "http: panic serving") {
		t.Fatalf("the workload didn't log a recovered panic:\n%s", data)
	}
	must(t, schedsift(t, "-fail", p), 0, "No findings")
}

func TestSaturated(t *testing.T) {
	p := trace(t, []string{traceEnv, "GOMAXPROCS=2"}, "-mode", "spin", "-d", "2s")
	must(t, schedsift(t, p), 0, "CPU saturated")
	must(t, schedsift(t, "-fail", p), 1, "CPU saturated")
}

func TestGOMAXPROCSAboveLimit(t *testing.T) {
	p := trace(t, []string{traceEnv, "GOMAXPROCS=8"}, "-mode", "serve", "-d", "1s")
	must(t, schedsift(t, "-fail", "-cpus", "2", p), 1, "GOMAXPROCS above the CPU limit: gomaxprocs=8 with a limit of 2 CPUs", "GOMAXPROCS=2")
	must(t, schedsift(t, "-fail", "-cpus", "8", p), 0, "No findings")
}

func TestThreads(t *testing.T) {
	p := trace(t, []string{traceEnv, "GOMAXPROCS=2"}, "-mode", "threads", "-d", "2s")
	must(t, schedsift(t, "-fail", p), 1, "OS threads piling up")
}

func TestLiveHeapGrowth(t *testing.T) {
	p := trace(t, []string{traceEnv, "GOMAXPROCS=2", "GOGC=25"}, "-mode", "grow", "-d", "3s")
	must(t, schedsift(t, "-fail", p), 1, "Live heap grew", "still growing")
}

func TestMemoryLimit(t *testing.T) {
	p := trace(t, []string{traceEnv, "GOMAXPROCS=2", "GOMEMLIMIT=150MiB"}, "-mode", "cache", "-d", "3s")
	must(t, schedsift(t, "-fail", p), 1, "Heap held at a memory limit")
}

func TestCrashIsRefused(t *testing.T) {
	p := trace(t, []string{traceEnv}, "-mode", "crash", "-d", "1s")
	for _, args := range [][]string{{p}, {"-fail", p}} {
		r := schedsift(t, args...)
		must(t, r, 2, "nothing was checked", "panic: assignment to entry in nil map")
		if r.stdout != "" {
			t.Fatalf("stdout: %s", r.stdout)
		}
	}
}

// GODEBUG on go run traces the go command and the compiler too.
func TestGoRunIsRefused(t *testing.T) {
	cmd := exec.Command(goBin, "-C", "../examples/workload", "run", ".", "-mode", "serve", "-d", "1s")
	cmd.Env = append(append([]string{}, baseEnv...), "GODEBUG=schedtrace=100", "GOCACHE="+filepath.Join(t.TempDir(), "cache"))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go run: %v\n%s", err, stderr.String())
	}
	p := filepath.Join(t.TempDir(), "trace.txt")
	os.WriteFile(p, stderr.Bytes(), 0o644)
	r := schedsift(t, "-fail", p)
	must(t, r, 2, "more than one process")
}

func TestBuildFailureIsRefused(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/broken\n\ngo 1.22\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {\n\tundefinedCall()\n}\n"), 0o644)
	for _, godebug := range []string{"GODEBUG=", "GODEBUG=schedtrace=100,gctrace=1"} {
		cmd := exec.Command(goBin, "run", ".")
		cmd.Dir = dir
		cmd.Env = append(append([]string{}, baseEnv...), godebug, "GOCACHE="+filepath.Join(t.TempDir(), "cache"))
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatal("the broken program built")
		}
		p := filepath.Join(t.TempDir(), "trace.txt")
		os.WriteFile(p, out, 0o644)
		r := schedsift(t, "-fail", p)
		if godebug == "GODEBUG=" {
			must(t, r, 2, "Go build error")
		} else {
			must(t, r, 2, "Go build error", "undefined: undefinedCall")
		}
	}
}

func TestGoTestOutputIsRefused(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/failing\n\ngo 1.22\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "x_test.go"), []byte("package x\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) { t.Fatal(\"boom\") }\n"), 0o644)
	cmd := exec.Command(goBin, "test", ".")
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, baseEnv...), "GOCACHE="+filepath.Join(t.TempDir(), "cache"))
	out, _ := cmd.CombinedOutput()
	p := filepath.Join(t.TempDir(), "trace.txt")
	os.WriteFile(p, out, 0o644)
	must(t, schedsift(t, "-fail", p), 2, "no SCHED or gc trace lines")
}

type readmeExample struct {
	line      int
	cmd, want string
}

func readmeExamples(t *testing.T) []readmeExample {
	data, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	var examples []readmeExample
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "    $ ") {
			continue
		}
		ex := readmeExample{line: i + 1, cmd: strings.TrimPrefix(lines[i], "    $ ")}
		var out []string
		j := i + 1
		for ; j < len(lines); j++ {
			l := lines[j]
			if strings.HasPrefix(l, "    $ ") || (l != "" && !strings.HasPrefix(l, "    ")) {
				break
			}
			out = append(out, strings.TrimPrefix(l, "    "))
		}
		for len(out) > 0 && out[len(out)-1] == "" {
			out = out[:len(out)-1]
		}
		ex.want = strings.Join(out, "\n")
		examples = append(examples, ex)
		i = j - 1
	}
	return examples
}

func TestReadmeExamples(t *testing.T) {
	examples := readmeExamples(t)
	if len(examples) < 5 {
		t.Fatalf("only %d README examples found", len(examples))
	}
	for _, ex := range examples {
		t.Run(fmt.Sprintf("line%d", ex.line), func(t *testing.T) {
			cmd := exec.Command("sh", "-c", ex.cmd)
			cmd.Dir = ".."
			cmd.Env = baseEnv
			out, _ := cmd.CombinedOutput()
			got := strings.TrimRight(string(out), "\n")
			if got != ex.want {
				t.Fatalf("README line %d: %s\n--- README\n%s\n--- actual\n%s", ex.line, ex.cmd, ex.want, got)
			}
		})
	}
}

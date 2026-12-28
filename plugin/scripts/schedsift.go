// Command schedsift reads the scheduler and GC trace lines a Go program
// prints with GODEBUG=schedtrace=1000,gctrace=1 and reports CPU saturation,
// GOMAXPROCS above a CPU limit, OS threads piling up, GC CPU cost, a heap
// held at a memory limit, live heap growth and long stop-the-world pauses.
//
// Input it can't trust (empty, not a trace, cut off, several processes mixed
// together, a crashed run or build errors) is refused with exit code 2.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const version = "0.1.0"

// Thresholds. docs/decisions/0003-thresholds.md explains each one.
const (
	minSamples        = 3    // SCHED samples needed to judge the scheduler
	minCycles         = 3    // GC cycles needed to judge the GC
	saturatedShare    = 0.25 // share of samples with every P busy and a queue
	threadSlack       = 20   // threads allowed above 2*gomaxprocs
	gcCPUPercent      = 10   // cumulative GC CPU percentage that is a finding
	limitHeadroom     = 1.25 // goal below live*limitHeadroom means a tight goal
	limitMinLiveMB    = 8    // below this, MB rounding hides the goal ratio
	growthCycles      = 10   // GC cycles needed to judge live heap growth
	growthFactor      = 2.0  // last quarter median vs first quarter median
	growthMinMB       = 16   // and at least this many MB more
	longPauseMS       = 10.0 // stop-the-world phase that is a finding
	maxEvidenceShown  = 3
	maxReasonableProc = 1 << 20
)

type sample struct {
	line        int
	ms          int64
	gomaxprocs  int
	idleprocs   int
	threads     int
	idlethreads int
	runqueue    int
	local       []int // per-P run queues
	detail      bool  // scheddetail=1 form
}

func (s sample) waiting() int {
	n := s.runqueue
	for _, v := range s.local {
		n += v
	}
	return n
}

type cycle struct {
	line       int
	n          int
	at         float64 // seconds since program start
	pct        int     // GC CPU percent since program start
	stw1, stw2 float64 // stop-the-world phases, ms of wall clock
	before     int
	after      int
	live       int
	goal       int
	procs      int
	forced     bool
}

type trace struct {
	name    string
	samples []sample
	cycles  []cycle
}

// errUntrusted marks input that must not be reported on.
type errUntrusted struct{ msg string }

func (e errUntrusted) Error() string { return e.msg }

func untrusted(format string, args ...any) error {
	return errUntrusted{fmt.Sprintf(format, args...)}
}

var (
	schedRe  = regexp.MustCompile(`(?:^|\s)SCHED (\d+)ms: (.*)$`)
	gcStart  = regexp.MustCompile(`(?:^|\s)gc \d+ @`)
	gcRe     = regexp.MustCompile(`(?:^|\s)gc (\d+) @(\d+\.\d+)s (\d+)%: (\d+(?:\.\d+)?)\+(\d+(?:\.\d+)?)\+(\d+(?:\.\d+)?) ms clock, (\d+(?:\.\d+)?)\+(\d+(?:\.\d+)?)/(\d+(?:\.\d+)?)/(\d+(?:\.\d+)?)\+(\d+(?:\.\d+)?) ms cpu, (\d+)->(\d+)->(\d+) MB, (\d+) MB goal(?:, (\d+) MB stacks, (\d+) MB globals)?, (\d+) P( \(forced\))?$`)
	detailRe = regexp.MustCompile(`(?:^|\s)([PMG])(\d+): (.*)$`)
	runqRe   = regexp.MustCompile(`(?:^| )runqsize=(\d+)(?: |$)`)
	// A goroutine traceback header, as printed after a panic or fatal error.
	tracebackRe = regexp.MustCompile(`(?:^|\s)goroutine \d+ (?:gp=\S+ m=\S+ mp=\S+ )?\[[^\]]+\]:$`)
	fatalRe     = regexp.MustCompile(`(?:^|\s)(fatal error: .*|SIG[A-Z]+: .*)$`)
	exitRe      = regexp.MustCompile(`^(exit status \d+|signal: [a-z ]+)$`)
	// The go command prints "# import/path" and then compiler errors.
	buildHeadRe = regexp.MustCompile(`^# \S+$`)
	buildErrRe  = regexp.MustCompile(`^\S+\.go:\d+:\d+: `)
)

// unwrapDockerLog detects newline-delimited Docker JSON log records and
// reconstructs the original text. Never silently skip an invalid record:
// losing one could hide a crash or invalidate the trace.
func unwrapDockerLog(name string, data []byte) ([]byte, error) {
	if !bytes.Contains(data, []byte("{")) {
		return data, nil
	}
	lines := bytes.Split(data, []byte("\n"))
	if len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	var decoded bytes.Buffer
	foundLog, dockerEnvelope, startsWithLog := false, false, false
	firstBad := 0
	for i, line := range lines {
		var record map[string]json.RawMessage
		if bytes.HasPrefix(bytes.TrimSpace(line), []byte("{")) && json.Unmarshal(line, &record) == nil {
			if raw, ok := record["log"]; ok {
				foundLog = true
				startsWithLog = startsWithLog || i == 0
				// Recognize Docker metadata in a mixed or damaged file. A
				// lone application JSON message with a log field in an
				// otherwise plain text trace is not a Docker envelope.
				_, stream := record["stream"]
				_, timestamp := record["time"]
				dockerEnvelope = dockerEnvelope || (stream && timestamp)
				var log *string
				if json.Unmarshal(raw, &log) == nil && log != nil {
					decoded.WriteString(*log)
					continue
				}
			}
		}
		if firstBad == 0 {
			firstBad = i + 1
		}
	}
	if !foundLog || (firstBad != 0 && !dockerEnvelope && !startsWithLog) {
		return data, nil
	}
	if firstBad != 0 {
		return nil, untrusted("%s: line %d: malformed or mixed Docker JSON log; every record must have a string log field", name, firstBad)
	}
	if len(bytes.TrimSpace(decoded.Bytes())) == 0 {
		return nil, untrusted("%s is empty", name)
	}
	if bytes.IndexByte(decoded.Bytes(), 0) >= 0 || !utf8.Valid(decoded.Bytes()) {
		return nil, untrusted("%s is not a text log", name)
	}
	return decoded.Bytes(), nil
}

// parse reads a log and returns the traces in it, or an errUntrusted.
func parse(name string, data []byte) (*trace, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, untrusted("%s is empty", name)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil, untrusted("%s is not a text log", name)
	}
	var err error
	data, err = unwrapDockerLog(name, data)
	if err != nil {
		return nil, err
	}
	t := &trace{name: name}
	lines := strings.Split(string(data), "\n")
	endsWithNewline := strings.HasSuffix(string(data), "\n")
	if endsWithNewline {
		lines = lines[:len(lines)-1]
	}

	var (
		inDetail    bool
		detailPs    int
		detailStart int
		lastTrace   int // line number of the last trace line
	)
	if err := failedRun(name, lines); err != nil {
		return nil, err
	}
	closeDetail := func() error {
		if inDetail {
			s := &t.samples[len(t.samples)-1]
			if detailPs != s.gomaxprocs {
				return untrusted("%s: line %d: the scheddetail block has %d P lines for gomaxprocs=%d, so it is cut off or mixed with other output", name, detailStart, detailPs, s.gomaxprocs)
			}
		}
		inDetail = false
		return nil
	}

	for i, raw := range lines {
		ln := i + 1
		line := strings.TrimRight(raw, "\r")
		if inDetail && ln == len(lines) && !endsWithNewline {
			return nil, untrusted("%s: line %d: the file ends partway through a scheddetail line, so it is cut off", name, ln)
		}
		if inDetail {
			if m := detailRe.FindStringSubmatch(line); m != nil && !schedRe.MatchString(line) {
				lastTrace = ln
				if m[1] == "P" {
					idx, _ := strconv.Atoi(m[2])
					q := runqRe.FindStringSubmatch(m[3])
					if idx != detailPs || q == nil || !strings.Contains(m[3], "timerslen=") {
						return nil, untrusted("%s: line %d: scheddetail P line is malformed or cut off", name, ln)
					}
					n, _ := strconv.Atoi(q[1])
					s := &t.samples[len(t.samples)-1]
					s.local = append(s.local, n)
					detailPs++
				}
				continue
			}
			if err := closeDetail(); err != nil {
				return nil, err
			}
		}
		if m := schedRe.FindStringSubmatch(line); m != nil {
			lastTrace = ln
			s, err := parseSched(m[1], m[2])
			if err != nil {
				return nil, untrusted("%s: line %d: SCHED line is malformed or cut off: %v", name, ln, err)
			}
			s.line = ln
			if n := len(t.samples); n > 0 {
				prev := t.samples[n-1]
				if s.ms <= prev.ms {
					return nil, untrusted("%s: line %d: SCHED time goes from %dms (line %d) to %dms, so the log holds more than one process or run. go run and go test trace the go command and compiler too: build the binary and run it alone, or split the log", name, ln, prev.ms, prev.line, s.ms)
				}
			}
			t.samples = append(t.samples, s)
			if s.detail {
				inDetail, detailPs, detailStart = true, 0, ln
			}
			continue
		}
		if gcStart.MatchString(line) {
			lastTrace = ln
			c, err := parseGC(line)
			if err != nil {
				if ln == len(lines) {
					return nil, untrusted("%s: line %d: the last gc line is cut off. The file was cut, or the program exited while the runtime was printing it; if the run ended normally, delete that line and run schedsift again", name, ln)
				}
				return nil, untrusted("%s: line %d: gc line is malformed or cut off", name, ln)
			}
			c.line = ln
			if n := len(t.cycles); n > 0 {
				prev := t.cycles[n-1]
				switch {
				case c.n <= prev.n || c.at < prev.at:
					return nil, untrusted("%s: line %d: gc %d follows gc %d (line %d), so the log holds more than one process or run. go run and go test trace the go command and compiler too: build the binary and run it alone, or split the log", name, ln, c.n, prev.n, prev.line)
				case c.n != prev.n+1:
					return nil, untrusted("%s: line %d: gc %d follows gc %d (line %d), so %d gc lines are missing", name, ln, c.n, prev.n, prev.line, c.n-prev.n-1)
				}
			}
			t.cycles = append(t.cycles, c)
			continue
		}
	}
	if err := closeDetail(); err != nil {
		return nil, err
	}
	if !endsWithNewline && lastTrace == len(lines) {
		return nil, untrusted("%s: line %d: the file ends partway through a trace line, so it is cut off", name, lastTrace)
	}
	if len(t.samples) == 0 && len(t.cycles) == 0 {
		return nil, untrusted("%s has no SCHED or gc trace lines. Run the program with GODEBUG=schedtrace=1000,gctrace=1 and save its standard error", name)
	}
	if len(t.samples) < minSamples && len(t.cycles) < minCycles {
		return nil, untrusted("%s has %d SCHED samples and %d gc cycles; at least %d samples or %d cycles are needed. Run the program longer", name, len(t.samples), len(t.cycles), minSamples, minCycles)
	}
	return t, nil
}

// failedRun refuses a log that shows a build failure or a crash. These are
// checked before anything else, so the message names the real cause.
func failedRun(name string, lines []string) error {
	// Trace lines of the go command and compiler may come between the
	// "# import/path" header and the error, so skip them when looking back.
	prev := ""
	for i, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if buildErrRe.MatchString(line) && buildHeadRe.MatchString(prev) {
			return untrusted("%s: line %d is a Go build error, so the program didn't build: %s", name, i+1, firstWords(line))
		}
		if !isTraceLine(line) {
			prev = line
		}
	}
	// A traceback followed by more trace lines is a panic the program
	// recovered from, as net/http does for handlers. It kept running.
	lastTrace := -1
	for i, raw := range lines {
		if isTraceLine(strings.TrimRight(raw, "\r")) {
			lastTrace = i
		}
	}
	for i := lastTrace + 1; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		crash, at := "", i
		if m := fatalRe.FindStringSubmatch(line); m != nil {
			crash = m[1]
		} else if exitRe.MatchString(line) {
			crash = line
		} else if tracebackRe.MatchString(line) {
			crash = strings.TrimSpace(line)
			for j := i - 1; j >= 0 && j >= i-5; j-- {
				if k := strings.Index(lines[j], "panic: "); k >= 0 {
					crash, at = strings.TrimSpace(lines[j][k:]), j
					break
				}
			}
		}
		if crash != "" {
			return untrusted("%s: line %d: the program crashed or failed (%s). A run that ended this way can't be judged; read the crash first", name, at+1, firstWords(crash))
		}
	}
	return nil
}

func isTraceLine(line string) bool {
	return schedRe.MatchString(line) || gcStart.MatchString(line) || detailRe.MatchString(line)
}

func firstWords(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 100 {
		s = s[:100] + "..."
	}
	return s
}

// parseSched parses the part of a SCHED line after "SCHED Nms: ".
func parseSched(msText, rest string) (sample, error) {
	var s sample
	ms, err := strconv.ParseInt(msText, 10, 64)
	if err != nil {
		return s, err
	}
	s.ms = ms
	rest = strings.NewReplacer("[", " [ ", "]", " ] ").Replace(rest)
	fields := strings.Fields(rest)
	kv := map[string]string{}
	lists := map[string][]int{}
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		key := ""
		if strings.HasSuffix(f, "=") && i+1 < len(fields) && fields[i+1] == "[" {
			key = strings.TrimSuffix(f, "=")
			i++
			f = "["
		}
		if f == "[" {
			var vals []int
			closed := false
			for i++; i < len(fields); i++ {
				if fields[i] == "]" {
					closed = true
					break
				}
				v, err := strconv.Atoi(fields[i])
				if err != nil || v < 0 {
					return s, fmt.Errorf("bad list value %q", fields[i])
				}
				vals = append(vals, v)
			}
			if !closed {
				return s, errors.New("unclosed list")
			}
			if _, dup := lists[key]; dup {
				return s, errors.New("repeated list")
			}
			lists[key] = vals
			continue
		}
		k, v, ok := strings.Cut(f, "=")
		if !ok || k == "" {
			return s, fmt.Errorf("unexpected %q", f)
		}
		if _, dup := kv[k]; dup {
			return s, fmt.Errorf("repeated %s", k)
		}
		if v != "true" && v != "false" {
			if _, err := strconv.Atoi(v); err != nil {
				return s, fmt.Errorf("bad value %q", f)
			}
		}
		kv[k] = v
	}
	num := func(k string) (int, error) {
		v, ok := kv[k]
		if !ok {
			return 0, fmt.Errorf("missing %s", k)
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("bad %s", k)
		}
		return n, nil
	}
	for _, p := range []struct {
		k string
		v *int
	}{{"gomaxprocs", &s.gomaxprocs}, {"idleprocs", &s.idleprocs}, {"threads", &s.threads}, {"spinningthreads", new(int)}, {"idlethreads", &s.idlethreads}, {"runqueue", &s.runqueue}} {
		n, err := num(p.k)
		if err != nil {
			return s, err
		}
		*p.v = n
	}
	if s.gomaxprocs < 1 || s.gomaxprocs > maxReasonableProc || s.idleprocs > s.gomaxprocs || s.idlethreads > s.threads {
		return s, errors.New("numbers don't add up")
	}
	_, hasGCWaiting := kv["gcwaiting"]
	local, hasLocal := lists[""]
	if hasGCWaiting {
		// scheddetail=1: per-P queues come on the P lines that follow.
		if hasLocal {
			return s, errors.New("both scheddetail fields and a run queue list")
		}
		if _, ok := kv["sysmonwait"]; !ok {
			return s, errors.New("missing sysmonwait")
		}
		s.detail = true
	} else {
		if !hasLocal || len(local) != s.gomaxprocs {
			return s, fmt.Errorf("expected %d per-P run queue lengths", s.gomaxprocs)
		}
		s.local = local
	}
	if ticks, ok := lists["schedticks"]; ok && len(ticks) != s.gomaxprocs {
		return s, errors.New("schedticks length doesn't match gomaxprocs")
	}
	for k := range lists {
		if k != "" && k != "schedticks" {
			return s, fmt.Errorf("unknown list %s", k)
		}
	}
	return s, nil
}

func parseGC(line string) (cycle, error) {
	var c cycle
	m := gcRe.FindStringSubmatch(line)
	if m == nil {
		return c, errors.New("no match")
	}
	f := func(i int) float64 { v, _ := strconv.ParseFloat(m[i], 64); return v }
	d := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
	c.n, c.at, c.pct = d(1), f(2), d(3)
	c.stw1, c.stw2 = f(4), f(6)
	c.before, c.after, c.live, c.goal = d(12), d(13), d(14), d(15)
	c.procs = d(18)
	c.forced = m[19] != ""
	if c.procs < 1 || c.pct > 100 {
		return c, errors.New("numbers don't add up")
	}
	return c, nil
}

type finding struct {
	title    string
	evidence []string
	advice   string
}

type report struct {
	header   []string
	findings []finding
	notes    []string
}

// analyze judges a parsed trace. cpus is the CPU limit given with -cpus, or 0.
func analyze(t *trace, cpus float64) report {
	var r report
	r.header = append(r.header, "schedsift: "+t.name)
	if n := len(t.samples); n >= minSamples {
		first, last := t.samples[0], t.samples[n-1]
		procs := describeProcs(t.samples)
		h := fmt.Sprintf("  scheduler: %d SCHED samples, %dms to %dms, %s", n, first.ms, last.ms, procs)
		if cpus > 0 {
			h += fmt.Sprintf(", CPU limit %s", fmtCPUs(cpus))
		}
		r.header = append(r.header, h)
		r.findings = append(r.findings, schedFindings(t.samples, cpus)...)
	} else if n == 0 {
		r.notes = append(r.notes, "Scheduler not checked: no SCHED lines. Add schedtrace=1000 to GODEBUG.")
	} else {
		r.notes = append(r.notes, fmt.Sprintf("Scheduler not checked: %d SCHED samples, %d needed. Run longer or lower the schedtrace interval.", n, minSamples))
	}
	if n := len(t.cycles); n >= minCycles {
		first, last := t.cycles[0], t.cycles[n-1]
		r.header = append(r.header, fmt.Sprintf("  GC: %d cycles, gc %d to gc %d, %s to %s", n, first.n, last.n, fmtSec(first.at), fmtSec(last.at)))
		r.findings = append(r.findings, gcFindings(t.cycles)...)
		forced := 0
		for _, c := range t.cycles {
			if c.forced {
				forced++
			}
		}
		if forced > 0 {
			r.notes = append(r.notes, fmt.Sprintf("%d of %d GC cycles were forced by runtime.GC or debug.FreeOSMemory calls.", forced, n))
		}
	} else if n == 0 {
		r.notes = append(r.notes, "GC not checked: no gc lines. Add gctrace=1 to GODEBUG, or the program ran no GC.")
	} else {
		r.notes = append(r.notes, fmt.Sprintf("GC not checked: %d gc cycles, %d needed. Run longer.", n, minCycles))
	}
	if cpus > 0 && len(t.samples) < minSamples {
		r.notes = append(r.notes, "-cpus was not used: it needs SCHED lines.")
	}
	return r
}

func describeProcs(ss []sample) string {
	lo, hi := ss[0].gomaxprocs, ss[0].gomaxprocs
	for _, s := range ss {
		lo, hi = min(lo, s.gomaxprocs), max(hi, s.gomaxprocs)
	}
	if lo == hi {
		return fmt.Sprintf("gomaxprocs=%d", lo)
	}
	return fmt.Sprintf("gomaxprocs %d to %d", lo, hi)
}

func schedFindings(ss []sample, cpus float64) []finding {
	var out []finding
	n := len(ss)

	// CPU saturation: every P busy and at least gomaxprocs goroutines waiting.
	var sat []sample
	for _, s := range ss {
		if s.idleprocs == 0 && s.waiting() >= s.gomaxprocs {
			sat = append(sat, s)
		}
	}
	if len(sat) >= 2 && float64(len(sat)) >= saturatedShare*float64(n) {
		worst := sat[0]
		for _, s := range sat {
			if s.waiting() > worst.waiting() {
				worst = s
			}
		}
		f := finding{
			title: fmt.Sprintf("CPU saturated: every P busy with goroutines waiting in %d of %d samples", len(sat), n),
			advice: "Goroutines were ready to run but waited for a P. That is expected for a batch job using all its CPU; in a server it adds latency to every request. " +
				"If this was normal load for a server, it needs more CPU or less CPU work: a CPU profile shows where it goes. " +
				"If the program has a CPU limit, compare gomaxprocs with it using -cpus.",
		}
		f.evidence = append(f.evidence, fmt.Sprintf("from %dms to %dms; most waiting: %d runnable goroutines for %d Ps at %dms (line %d)", sat[0].ms, sat[len(sat)-1].ms, worst.waiting(), worst.gomaxprocs, worst.ms, worst.line))
		out = append(out, f)
	}

	// GOMAXPROCS above the CPU limit.
	if cpus > 0 {
		allowed := int(math.Ceil(cpus - 1e-9))
		if allowed < 2 {
			allowed = 2 // the Go runtime's own minimum for a cgroup limit
		}
		var over []sample
		for _, s := range ss {
			if s.gomaxprocs > allowed {
				over = append(over, s)
			}
		}
		if len(over) > 0 {
			hi := over[0]
			for _, s := range over {
				if s.gomaxprocs > hi.gomaxprocs {
					hi = s
				}
			}
			f := finding{
				title:    fmt.Sprintf("GOMAXPROCS above the CPU limit: gomaxprocs=%d with a limit of %s CPUs", hi.gomaxprocs, fmtCPUs(cpus)),
				evidence: []string{fmt.Sprintf("%d of %d samples had gomaxprocs above %d, first at %dms (line %d)", len(over), n, allowed, over[0].ms, over[0].line)},
				advice: fmt.Sprintf("Up to %d threads run Go code at once, so a busy program uses its CPU quota early in each period and is throttled for the rest, which shows as latency spikes and long GC pauses. "+
					"On Linux, Go 1.25 and later set GOMAXPROCS from the container's CPU limit when the main module's go.mod says go 1.25 or later and GOMAXPROCS and GODEBUG containermaxprocs aren't overriding it. "+
					"Otherwise set GOMAXPROCS=%d in the environment.", hi.gomaxprocs, allowed),
			}
			out = append(out, f)
		}
	}

	// OS threads piling up.
	worst := ss[0]
	for _, s := range ss {
		if s.threads-2*s.gomaxprocs > worst.threads-2*worst.gomaxprocs {
			worst = s
		}
	}
	if worst.threads > 2*worst.gomaxprocs+threadSlack {
		first, last := ss[0], ss[n-1]
		f := finding{
			title: fmt.Sprintf("OS threads piling up: %d threads for gomaxprocs=%d", worst.threads, worst.gomaxprocs),
			evidence: []string{
				fmt.Sprintf("threads=%d at %dms (line %d), %d at %dms, %d at the end (%dms)", worst.threads, worst.ms, worst.line, first.threads, first.ms, last.threads, last.ms),
			},
			advice: "Each goroutine blocked in a system call or cgo call, or locked to its thread with runtime.LockOSThread, holds its own OS thread. " +
				"A goroutine dump shows which goroutines are in a syscall or locked to a thread. " +
				"The program crashes when it reaches the thread limit (10000 by default, see debug.SetMaxThreads).",
		}
		if last.threads > first.threads && last.threads >= worst.threads {
			f.evidence = append(f.evidence, "still at its highest in the last sample")
		}
		out = append(out, f)
	}
	return out
}

func gcFindings(cs []cycle) []finding {
	var out []finding
	n := len(cs)
	last := cs[n-1]

	if last.pct >= gcCPUPercent {
		out = append(out, finding{
			title:    fmt.Sprintf("GC CPU high: %d%% of CPU time since the program started went to GC", last.pct),
			evidence: []string{fmt.Sprintf("gc %d at %s (line %d); %d cycles in this log", last.n, fmtSec(last.at), last.line, n)},
			advice: "The program allocates fast for its heap size. A heap profile (alloc_space) shows where. " +
				"If memory allows, a higher GOGC or a GOMEMLIMIT with GOGC=off trades memory for less GC work.",
		})
	}

	// Heap goal held close to the live heap: GOMEMLIMIT or a low GOGC.
	half := cs[n/2:]
	var tight []cycle
	eligible := 0
	for _, c := range half {
		if c.live < limitMinLiveMB {
			continue
		}
		eligible++
		if float64(c.goal) < limitHeadroom*float64(c.live) {
			tight = append(tight, c)
		}
	}
	if len(tight) >= 3 && 2*len(tight) >= eligible {
		w := tight[0]
		for _, c := range tight {
			if float64(c.goal)/float64(c.live) < float64(w.goal)/float64(w.live) {
				w = c
			}
		}
		rate := 0.0
		if span := half[len(half)-1].at - half[0].at; span > 0 {
			rate = float64(len(half)-1) / span
		}
		ev := []string{fmt.Sprintf("%d of the last %d cycles with at least %d MB live; tightest: gc %d, %d MB live, %d MB goal (line %d)", len(tight), eligible, limitMinLiveMB, w.n, w.live, w.goal, w.line)}
		if rate > 0 {
			ev = append(ev, fmt.Sprintf("%.1f GC cycles per second in the second half of the log", rate))
		}
		out = append(out, finding{
			title:    "Heap held at a memory limit: the GC goal stayed within 25% of the live heap",
			evidence: ev,
			advice: "With the default GOGC=100 the goal is about twice the live heap. A goal this close means GOMEMLIMIT is near the live heap or GOGC is set low, so the GC runs far more often. " +
				"If the live heap keeps growing, GC takes more and more CPU before memory runs out. Raise the limit, or find what holds the memory with a heap profile (inuse_space).",
		})
	}

	// Live heap growth between the first and last quarter of the log.
	if n >= growthCycles {
		q := n / 4
		a, b := medianLive(cs[:q]), medianLive(cs[n-q:])
		if float64(b) >= growthFactor*float64(a) && b-a >= growthMinMB {
			ev := []string{fmt.Sprintf("gc %d to gc %d (%s to %s), live heap after the last cycle %d MB", cs[0].n, last.n, fmtSec(cs[0].at), fmtSec(last.at), last.live)}
			tail := cs[n-q:]
			lo, hi := tail[0].live, tail[0].live
			for _, c := range tail {
				lo, hi = min(lo, c.live), max(hi, c.live)
			}
			if tail[len(tail)-1].live > tail[0].live && float64(hi-lo) > 0.1*float64(hi) {
				ev = append(ev, fmt.Sprintf("still growing in the last quarter: %d MB to %d MB", tail[0].live, tail[len(tail)-1].live))
			} else {
				ev = append(ev, fmt.Sprintf("level in the last quarter: %d MB to %d MB", lo, hi))
			}
			out = append(out, finding{
				title:    fmt.Sprintf("Live heap grew: median %d MB in the first quarter of cycles, %d MB in the last", a, b),
				evidence: ev,
				advice: "Memory still reachable after GC kept growing. That is normal while caches warm up, and a leak if it never levels off. " +
					"Compare two heap profiles taken some minutes apart (go tool pprof -diff_base) to see what grew.",
			})
		}
	}

	// Long stop-the-world phases.
	var long []cycle
	for _, c := range cs {
		if math.Max(c.stw1, c.stw2) >= longPauseMS {
			long = append(long, c)
		}
	}
	if len(long) > 0 {
		sort.SliceStable(long, func(i, j int) bool {
			return math.Max(long[i].stw1, long[i].stw2) > math.Max(long[j].stw1, long[j].stw2)
		})
		f := finding{
			title:  fmt.Sprintf("Long GC stop-the-world pauses: %d cycles with a pause of %gms or more", len(long), longPauseMS),
			advice: "Every goroutine stopped for that long. Common causes are CPU throttling under a container limit (check gomaxprocs with -cpus), an overloaded host, and very many goroutines.",
		}
		for i, c := range long {
			if i == maxEvidenceShown {
				f.evidence = append(f.evidence, fmt.Sprintf("and %d more", len(long)-i))
				break
			}
			f.evidence = append(f.evidence, fmt.Sprintf("gc %d at %s: %gms + %gms stopped (line %d)", c.n, fmtSec(c.at), c.stw1, c.stw2, c.line))
		}
		out = append(out, f)
	}
	return out
}

func medianLive(cs []cycle) int {
	v := make([]int, len(cs))
	for i, c := range cs {
		v[i] = c.live
	}
	sort.Ints(v)
	return v[len(v)/2]
}

func fmtSec(s float64) string { return strconv.FormatFloat(s, 'f', -1, 64) + "s" }

func fmtCPUs(c float64) string { return strconv.FormatFloat(c, 'f', -1, 64) }

func (r report) write(w io.Writer) {
	for _, h := range r.header {
		fmt.Fprintln(w, h)
	}
	fmt.Fprintln(w)
	switch len(r.findings) {
	case 0:
		fmt.Fprintln(w, "No findings in the parts that were checked.")
	case 1:
		fmt.Fprintln(w, "1 finding")
	default:
		fmt.Fprintf(w, "%d findings\n", len(r.findings))
	}
	for _, f := range r.findings {
		fmt.Fprintln(w)
		fmt.Fprintln(w, f.title)
		for _, e := range f.evidence {
			fmt.Fprintln(w, "  "+e)
		}
		fmt.Fprintln(w, "  "+f.advice)
	}
	if len(r.notes) > 0 {
		fmt.Fprintln(w)
		for _, n := range r.notes {
			fmt.Fprintln(w, n)
		}
	}
}

const usage = `schedsift reads the trace lines a Go program prints with
GODEBUG=schedtrace=1000,gctrace=1 and reports scheduler and GC problems.

Usage:
  schedsift [-fail] [-cpus N] FILE    (FILE may be - for standard input)
  schedsift -version

Build the program and run the binary itself, saving standard error:
  GODEBUG=schedtrace=1000,gctrace=1 ./server 2> trace.txt

Exit codes: 0 done, 1 with -fail when there are findings, 2 when the input
can't be trusted (nothing is reported then).
`

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("schedsift", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	fail := fs.Bool("fail", false, "exit 1 when there are findings")
	cpus := fs.Float64("cpus", 0, "the program's CPU limit, such as a Kubernetes limits.cpu of 2 or 0.5")
	showVersion := fs.Bool("version", false, "print the version")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, "schedsift", version)
		return 0
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	if *cpus < 0 || math.IsNaN(*cpus) || math.IsInf(*cpus, 0) {
		fmt.Fprintln(stderr, "schedsift: nothing was checked: -cpus must be a positive number")
		return 2
	}
	name := fs.Arg(0)
	var data []byte
	var err error
	if name == "-" {
		name = "standard input"
		data, err = io.ReadAll(bufio.NewReader(stdin))
	} else {
		data, err = os.ReadFile(name)
	}
	if err != nil {
		fmt.Fprintf(stderr, "schedsift: nothing was checked: %v\n", err)
		return 2
	}
	t, err := parse(name, data)
	if err != nil {
		fmt.Fprintf(stderr, "schedsift: nothing was checked: %v\n", err)
		return 2
	}
	r := analyze(t, *cpus)
	r.write(stdout)
	if *fail && len(r.findings) > 0 {
		return 1
	}
	return 0
}

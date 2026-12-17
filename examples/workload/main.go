// Command workload is a made-up program for schedsift's examples. Each mode
// puts the Go runtime under one kind of pressure, so its GODEBUG trace shows
// it. "serve" is the healthy case: a small HTTP server under light load.
package main

import (
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync"
	"time"
)

var (
	mode = flag.String("mode", "serve", "serve, recovered, cpu, spin, threads, grow, cache or crash")
	dur  = flag.Duration("d", 5*time.Second, "how long to run")
)

// retained holds memory the program keeps, as a leak or a cache would.
var retained [][]byte

// workers is waited for before exit, so the runtime isn't printing a gc line
// when the program exits.
var workers sync.WaitGroup

func start(f func()) {
	workers.Add(1)
	go func() {
		defer workers.Done()
		f()
	}()
}

func main() {
	flag.Parse()
	end := time.Now().Add(*dur)
	switch *mode {
	case "serve":
		serve(end, false)
	case "recovered":
		// Like serve, but one request panics in its handler. net/http
		// recovers, logs the panic with a traceback, and keeps serving.
		serve(end, true)
	case "cpu":
		// Eight goroutines per P hashing new buffers as fast as they can.
		for i := 0; i < 8*runtime.GOMAXPROCS(0); i++ {
			start(func() { hash(end) })
		}
	case "spin":
		// Like cpu, without allocating.
		for i := 0; i < 8*runtime.GOMAXPROCS(0); i++ {
			start(func() { spin(end) })
		}
	case "threads":
		// Every 20ms a goroutine locks its OS thread and waits.
		go func() {
			for time.Now().Before(end) {
				go func() {
					runtime.LockOSThread()
					select {}
				}()
				time.Sleep(20 * time.Millisecond)
			}
		}()
	case "grow":
		// Keeps 1 MB more every 50ms while making short-lived garbage.
		start(func() { churn(end, 50*time.Millisecond, 1<<20) })
	case "cache":
		// Fills a 120 MB cache in the first second, then only makes garbage.
		start(func() { churn(end, 5*time.Millisecond, 1<<20, 120) })
	case "crash":
		go churn(end, 50*time.Millisecond, 1<<20)
		time.Sleep(*dur / 2)
		var m map[string]int
		m["boom"]++
	default:
		fmt.Fprintln(os.Stderr, "unknown mode", *mode)
		os.Exit(2)
	}
	time.Sleep(time.Until(end))
	workers.Wait()
	time.Sleep(100 * time.Millisecond)
	fmt.Println("done")
}

func hash(end time.Time) {
	var recent [][]byte
	for time.Now().Before(end) {
		buf := make([]byte, 4096)
		sum := sha256.Sum256(buf)
		buf[0] = sum[0]
		recent = append(recent, buf)
		if len(recent) == 64 {
			recent = recent[:0]
		}
	}
}

func spin(end time.Time) {
	x := 0
	for time.Now().Before(end) {
		x++
	}
	_ = x
}

// churn keeps size bytes every interval, up to limit chunks if given, and
// allocates short-lived garbage the whole time.
func churn(end time.Time, every time.Duration, size int, limit ...int) {
	next := time.Now()
	var junk []byte
	for time.Now().Before(end) {
		if time.Now().After(next) && (len(limit) == 0 || len(retained) < limit[0]) {
			retained = append(retained, make([]byte, size))
			next = next.Add(every)
		}
		junk = make([]byte, 64<<10)
		junk[0] = 1
		time.Sleep(50 * time.Microsecond)
	}
	_ = junk
}

func serve(end time.Time, panicOnce bool) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/boom" {
			panic("boom")
		}
		sum := sha256.Sum256([]byte(r.URL.Path))
		fmt.Fprintf(w, "%x\n", sum)
	}))
	url := "http://" + ln.Addr().String() + "/orders/42"
	if panicOnce {
		if resp, err := http.Get("http://" + ln.Addr().String() + "/boom"); err == nil {
			resp.Body.Close()
		}
	}
	n := 0
	for time.Now().Before(end) {
		resp, err := http.Get(url)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		n++
		time.Sleep(2 * time.Millisecond)
	}
	fmt.Println("requests:", n)
}

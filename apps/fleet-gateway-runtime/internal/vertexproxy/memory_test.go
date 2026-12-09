// The race detector multiplies memory use, so the measurement runs only without it.
//go:build !race

package vertexproxy

import (
	"fmt"
	"io"
	"net/http"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Peak memory with 4 concurrent calls at the limits main uses (4 MiB in, 8 MiB out), for an accepted body of
// maxParts equal parts and for rejected bodies that pack 4 MiB with the smallest elements the parser would build.
// main caps in-flight calls at 4 under a 256 MiB pod limit (GOMEMLIMIT 230 MiB); this keeps that sizing honest.
// Run one shape per process to read its peak RSS: go test -run 'TestPeakMemoryFourMaxCalls/<shape>$' -v
func TestPeakMemoryFourMaxCalls(t *testing.T) {
	if testing.Short() {
		t.Skip("measurement")
	}
	const inFlight, maxIn, maxOut = 4, 1 << 20, 8 << 20
	fill := func(prefix, elem, suffix string) string {
		n := (maxIn - len(prefix) - len(suffix)) / (len(elem) + 1)
		return prefix + strings.TrimSuffix(strings.Repeat(elem+",", n), ",") + suffix
	}
	part := `{"text":"` + strings.Repeat("x", (maxIn-64)/maxParts-13) + `"}`
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"accepted", `{"contents":[{"role":"user","parts":[` + strings.TrimSuffix(strings.Repeat(part+",", maxParts), ",") + `]}]}`, 200},
		{"rejected_parts", fill(`{"contents":[{"role":"user","parts":[`, `{}`, `]}]}`), 400},
		{"rejected_contents", fill(`{"contents":[`, `{"parts":[]}`, `]}`), 400},
		{"rejected_declarations", fill(`{"contents":[{"parts":[{"text":"x"}]}],"tools":[{"functionDeclarations":[`, `{"name":"a"}`, `]}]}`), 400},
		{"accepted_parameters", params(maxIn), 200},
		{"rejected_separators", `{"contents":[{"role":"user","parts":[` + strings.TrimSuffix(strings.Repeat(strings.ReplaceAll(part, "xxx", "\u2028")+",", maxParts), ",") + `]}]}`, 400},
		{"rejected_invalid_utf8", `{"contents":[{"role":"user","parts":[` + strings.TrimSuffix(strings.Repeat(strings.ReplaceAll(part, "x", "\xff")+",", maxParts), ",") + `]}]}`, 400},
		{"accepted_html", `{"contents":[{"role":"user","parts":[` + strings.TrimSuffix(strings.Repeat(strings.ReplaceAll(part, "xx", "<<")+",", maxParts), ",") + `]}]}`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.cfg.MaxBodyBytes, e.cfg.MaxResponseBytes = maxIn, maxOut
			e.authz.perRun, e.ver.perBearer = true, true // one kjøring per call, so MaxCallsPerRun does not refuse the four
			pad := strings.Repeat("a", maxOut-len(okReply)-64)
			big := `{"candidates":[{"content":{"parts":[{"text":"` + pad + `"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`
			e.reply = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, big) }
			e.build(t)
			if len(tc.body) > maxIn {
				t.Fatalf("body %d bytes over %d", len(tc.body), maxIn)
			}
			// Two bounds. Live data (GOGC=1, so the sampled heap holds little garbage) must leave the GC room under
			// GOMEMLIMIT 230 MiB. Prod settings (default GOGC, the same soft limit) must keep bursts under the limit.
			// One pass with default GOGC and no limit swung 132-176 MiB run to run on garbage not yet collected.
			for _, m := range []struct {
				name          string
				gcPercent     int
				limit, maxMiB int64
			}{{"live", 1, -1, 115}, {"prod", 100, 230 << 20, 200}} {
				grew, rss, before := measurePeak(t, m.gcPercent, m.limit, func() {
					var wg sync.WaitGroup
					codes := make([]int, inFlight)
					for i := range inFlight {
						wg.Add(1)
						go func() {
							defer wg.Done()
							codes[i] = e.do(goodPath, tc.body, func(r *http.Request) { r.Header.Set("Authorization", fmt.Sprint("Bearer ", 70+i)) }).Code
						}()
					}
					wg.Wait()
					for i, c := range codes {
						if c != tc.want {
							t.Fatalf("call %d: %d, want %d", i, c, tc.want)
						}
					}
				})
				t.Logf("%s/%s: peak heap growth %d MiB, process peak RSS %d MiB (%d MiB before the calls)", tc.name, m.name, grew, rss>>20, before>>20)
				if int64(grew) > m.maxMiB {
					t.Errorf("%s peak heap growth %d MiB over %d MiB: too little room under GOMEMLIMIT 230 MiB", m.name, grew, m.maxMiB)
				}
			}
		})
	}
}

// measurePeak runs work with the given GC percent and soft memory limit (none when limit <= 0). It returns the peak
// HeapInuse growth in MiB, sampled every 2 ms, and the process peak RSS after and before.
func measurePeak(t *testing.T, gcPercent int, limit int64, work func()) (uint64, int64, int64) {
	t.Helper()
	defer debug.SetGCPercent(debug.SetGCPercent(gcPercent))
	if limit > 0 {
		defer debug.SetMemoryLimit(debug.SetMemoryLimit(limit))
	}
	runtime.GC()
	before := maxRSS()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var peak atomic.Uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
				runtime.ReadMemStats(&m)
				if m.HeapInuse > peak.Load() {
					peak.Store(m.HeapInuse)
				}
			}
		}
	}()
	work()
	close(stop)
	<-done
	grew := uint64(0)
	if p := peak.Load(); p > base.HeapInuse {
		grew = (p - base.HeapInuse) >> 20
	}
	return grew, maxRSS(), before
}

// params fills a body with one declaration whose parameters object has as many distinct keys as fit.
func params(size int) string {
	head, tail := `{"contents":[{"parts":[{"text":"x"}]}],"tools":[{"functionDeclarations":[{"name":"a","parameters":{`, `}}]}]}`
	var b strings.Builder
	b.WriteString(head)
	for i := 0; b.Len() < size-len(tail)-16; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"%x":1`, i)
	}
	b.WriteString(tail)
	return b.String()
}

// maxRSS is the process's peak resident set in bytes (getrusage reports KiB on Linux, bytes on macOS).
func maxRSS() int64 {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0
	}
	if runtime.GOOS == "darwin" {
		return int64(ru.Maxrss)
	}
	return int64(ru.Maxrss) << 10
}

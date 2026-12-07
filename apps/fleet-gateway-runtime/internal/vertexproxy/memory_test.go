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
	const inFlight, maxIn, maxOut = 4, 4 << 20, 8 << 20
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
			pad := strings.Repeat("a", maxOut-len(okReply)-64)
			big := `{"candidates":[{"content":{"parts":[{"text":"` + pad + `"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`
			e.reply = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, big) }
			e.build(t)
			if len(tc.body) > maxIn {
				t.Fatalf("body %d bytes over %d", len(tc.body), maxIn)
			}
			// Near-live heap: with default GOGC the sampled HeapInuse included uncollected garbage and swung 132-176 MiB run to run;
			// under GOMEMLIMIT the GC reclaims that garbage first, so live data is what has to fit.
			defer debug.SetGCPercent(debug.SetGCPercent(1))
			runtime.GC()
			before := maxRSS()
			var base runtime.MemStats
			runtime.ReadMemStats(&base)
			var peak atomic.Uint64
			stop := make(chan struct{})
			go func() {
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
			var wg sync.WaitGroup
			codes := make([]int, inFlight)
			for i := range inFlight {
				wg.Add(1)
				go func() { defer wg.Done(); codes[i] = e.do(goodPath, tc.body, nil).Code }()
			}
			wg.Wait()
			close(stop)
			for i, c := range codes {
				if c != tc.want {
					t.Fatalf("call %d: %d, want %d", i, c, tc.want)
				}
			}
			grew := uint64(0)
			if p := peak.Load(); p > base.HeapInuse {
				grew = (p - base.HeapInuse) >> 20
			}
			t.Logf("%s: peak heap growth %d MiB, process peak RSS %d MiB (%d MiB before the calls)", tc.name, grew, maxRSS()>>20, before>>20)
			if grew > 160 {
				t.Errorf("peak heap growth %d MiB leaves too little room under GOMEMLIMIT 230 MiB", grew)
			}
		})
	}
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

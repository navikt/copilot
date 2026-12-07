package vertexproxy

import (
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Peak heap with 4 concurrent calls at the limits main uses (4 MiB in as many tiny parts, 8 MiB out).
// main caps in-flight calls at 4 under a 256 MiB pod limit (GOMEMLIMIT 230 MiB); this keeps that sizing honest.
func TestPeakHeapFourMaxCalls(t *testing.T) {
	if testing.Short() {
		t.Skip("measurement")
	}
	const inFlight, maxIn, maxOut = 4, 4 << 20, 8 << 20
	e := newEnv(t)
	e.cfg.MaxBodyBytes, e.cfg.MaxResponseBytes = maxIn, maxOut
	pad := strings.Repeat("a", maxOut-len(okReply)-64)
	big := `{"candidates":[{"content":{"parts":[{"text":"` + pad + `"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`
	e.reply = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, big) }
	e.build(t)
	// Worst case the parser admits: maxParts parts of equal size filling the body.
	n := maxParts
	part := `{"text":"` + strings.Repeat("x", (maxIn-64)/n-13) + `"},`
	body := `{"contents":[{"role":"user","parts":[` + strings.TrimSuffix(strings.Repeat(part, n), ",") + `]}]}`

	runtime.GC()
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
		go func() { defer wg.Done(); codes[i] = e.do(goodPath, body, nil).Code }()
	}
	wg.Wait()
	close(stop)
	for i, c := range codes {
		if c != 200 {
			t.Fatalf("call %d: %d", i, c)
		}
	}
	grew := (peak.Load() - base.HeapInuse) >> 20
	t.Logf("peak heap growth with %d max calls: %d MiB", inFlight, grew)
	if grew > 160 {
		t.Errorf("peak heap growth %d MiB leaves too little room under GOMEMLIMIT 230 MiB", grew)
	}
}

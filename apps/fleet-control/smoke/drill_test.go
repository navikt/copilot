package smoke

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// TestDrillScope fails if the drill can ever reach a cluster-wide switch.
func TestDrillScope(t *testing.T) {
	if drillSwitch != "/namespaces/smoke-fleet/killswitches/team" {
		t.Fatalf("drillSwitch = %q, want team:smoke-fleet only", drillSwitch)
	}
	for _, bad := range []string{"/killswitches/ci", "/killswitches/global"} {
		if strings.Contains(drillSwitch, bad) {
			t.Fatalf("drillSwitch %q names %s", drillSwitch, bad)
		}
	}
}

// TestDrillReleases runs the drill against a fake switch and fails if Pause is still on afterwards.
func TestDrillReleases(t *testing.T) {
	var mu sync.Mutex
	on, releases := false, 0
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		paths = append(paths, r.URL.Path)
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/engage"):
			on = true
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/release"):
			on = false
			releases++
		}
		if on {
			_, _ = w.Write([]byte(`{"status":{"engaged":true}}`))
		} else {
			_, _ = w.Write([]byte(`{"status":{"engaged":false}}`))
		}
	}))
	defer srv.Close()
	t.Run("drill", func(t *testing.T) {
		pauseDrill(client{t: t, ctx: context.Background(), base: srv.URL}, "tok", "test")
	})
	if on || releases != 2 {
		t.Fatalf("after the drill: engaged %v, releases %d, want off and 2 (inline and cleanup)", on, releases)
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, drillSwitch) {
			t.Fatalf("drill called %s outside %s", p, drillSwitch)
		}
	}
}

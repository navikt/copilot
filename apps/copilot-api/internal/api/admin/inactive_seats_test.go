package admin

import (
	"encoding/json"
	"testing"

	"github.com/navikt/copilot/apps/copilot-api/internal/seatcleanup"
)

func TestReportSeatCounts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		counts seatcleanup.Counts
		want   string
	}{
		{"zero", seatcleanup.Counts{}, `{"active":{"count":0,"suppressed":false},"never_used":{"count":0,"suppressed":false},"stale":{"count":0,"suppressed":false},"total":{"count":0,"suppressed":false},"unknown":{"count":0,"suppressed":false}}`},
		{"thresholds", seatcleanup.Counts{Active: 5, Stale: 4, NeverUsed: 1, Unknown: 0}, `{"active":{"count":5,"suppressed":false},"never_used":{"count":null,"suppressed":true},"stale":{"count":null,"suppressed":true},"total":{"count":null,"suppressed":true},"unknown":{"count":0,"suppressed":false}}`},
		{"known total of 20", seatcleanup.Counts{Active: 12, Stale: 5, Unknown: 3}, `{"active":{"count":12,"suppressed":false},"never_used":{"count":0,"suppressed":false},"stale":{"count":null,"suppressed":true},"total":{"count":null,"suppressed":true},"unknown":{"count":null,"suppressed":true}}`},
		{"only one nonzero class", seatcleanup.Counts{Unknown: 3}, `{"active":{"count":null,"suppressed":true},"never_used":{"count":null,"suppressed":true},"stale":{"count":null,"suppressed":true},"total":{"count":null,"suppressed":true},"unknown":{"count":null,"suppressed":true}}`},
		{"hidden classes summing below five", seatcleanup.Counts{Active: 18, Stale: 1, NeverUsed: 1}, `{"active":{"count":null,"suppressed":true},"never_used":{"count":null,"suppressed":true},"stale":{"count":null,"suppressed":true},"total":{"count":null,"suppressed":true},"unknown":{"count":0,"suppressed":false}}`},
		{"every small class hidden", seatcleanup.Counts{Active: 3, Stale: 3, NeverUsed: 3}, `{"active":{"count":null,"suppressed":true},"never_used":{"count":null,"suppressed":true},"stale":{"count":null,"suppressed":true},"total":{"count":null,"suppressed":true},"unknown":{"count":0,"suppressed":false}}`},
		{"visible total includes unknown", seatcleanup.Counts{Stale: 6, Unknown: 5}, `{"active":{"count":0,"suppressed":false},"never_used":{"count":0,"suppressed":false},"stale":{"count":6,"suppressed":false},"total":{"count":11,"suppressed":false},"unknown":{"count":5,"suppressed":false}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(reportSeatCounts(tc.counts))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("counts = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestReportSeatCountsNeverRevealsSmallGroups(t *testing.T) {
	for a := range 13 {
		for b := range 13 {
			for c := range 13 {
				for d := range 13 {
					counts := seatcleanup.Counts{Active: a, Stale: b, NeverUsed: c, Unknown: d}
					got := reportSeatCounts(counts)
					hidden, sum := 0, 0
					for name, n := range map[string]int{"active": a, "stale": b, "never_used": c, "unknown": d} {
						if got[name].Suppressed {
							hidden++
							sum += n
						} else if n > 0 && n < minSmallGroup {
							t.Fatalf("%+v shows %s=%d", counts, name, n)
						}
					}
					if hidden > 0 && (hidden < 2 || (sum < minSmallGroup && hidden < 4)) {
						t.Fatalf("%+v hides %d classes with %d seats", counts, hidden, sum)
					}
					if hidden > 0 && !got["total"].Suppressed {
						t.Fatalf("%+v shows the total while hiding a class", counts)
					}
				}
			}
		}
	}
}

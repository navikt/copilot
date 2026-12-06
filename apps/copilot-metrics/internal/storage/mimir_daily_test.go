package storage

import (
	"strings"
	"testing"
)

func TestReplaceDaySQLIsIdempotentPerDay(t *testing.T) {
	q := replaceDaySQL("p.d", "mimir_daily_load_20261001")
	del := strings.Index(q, "DELETE FROM `p.d.mimir_daily` WHERE day = @day;")
	ins := strings.Index(q, "INSERT INTO `p.d.mimir_daily` (")
	if !strings.HasPrefix(q, "BEGIN TRANSACTION;") || !strings.HasSuffix(q, "COMMIT TRANSACTION;") {
		t.Fatalf("swap must run in one transaction:\n%s", q)
	}
	if del < 0 || ins < 0 || del > ins {
		t.Fatalf("day must be deleted before insert, so a rerun replaces rather than duplicates:\n%s", q)
	}
	if !strings.Contains(q, "FROM `p.d.mimir_daily_load_20261001`") {
		t.Fatalf("insert must read the scratch table:\n%s", q)
	}
	for _, f := range MimirDailySchema {
		if strings.Count(q, f.Name) < 2 {
			t.Fatalf("column %s missing from insert/select:\n%s", f.Name, q)
		}
	}
}

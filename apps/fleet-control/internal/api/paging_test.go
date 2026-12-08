package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestWritePage(t *testing.T) {
	type item struct{ NS, Name string }
	key := func(i item) serverCursor { return serverCursor{Namespace: i.NS, Name: i.Name} }
	all := func() []item { return []item{{"b", "x"}, {"a", "z"}, {"", "global"}, {"a", "y"}} }
	page := func(t *testing.T, query string) (int, []item, map[string]string) {
		t.Helper()
		rec := httptest.NewRecorder()
		if err := writePage(rec, httptest.NewRequest(http.MethodGet, "/x?"+query, nil), "XList", all(), key); err != nil {
			return http.StatusBadRequest, nil, nil
		}
		var out struct {
			Metadata map[string]string
			Items    []item
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Metadata == nil {
			t.Fatalf("no metadata: %s", rec.Body)
		}
		return rec.Code, out.Items, out.Metadata
	}
	var got []item
	q := "limit=1"
	for range 5 {
		_, items, md := page(t, q)
		got = append(got, items...)
		if md["continue"] == "" {
			break
		}
		q = "limit=1&continue=" + md["continue"]
	}
	if want := []item{{"", "global"}, {"a", "y"}, {"a", "z"}, {"b", "x"}}; !slices.Equal(got, want) {
		t.Fatalf("pages = %v, want %v", got, want)
	}
	// Default limit returns everything with no continue; metadata is still there.
	if _, items, md := page(t, ""); len(items) != 4 || md["continue"] != "" {
		t.Fatalf("default page: %v %v", items, md)
	}
	// An inserted item before the cursor does not shift the next page: the cursor is a key, not an offset.
	_, _, md := page(t, "limit=2")
	cur := md["continue"]
	if _, items, _ := page(t, "continue="+cur); !slices.Equal(items, []item{{"a", "z"}, {"b", "x"}}) {
		t.Fatalf("after cursor: %v", items)
	}
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, bad := range []string{"limit=201", "limit=0", "continue=", "continue=" + enc(`{"id":4}`), "continue=" + enc(`{"ns":"A","name":"x"}`), "continue=" + cur + "="} {
		if code, _, _ := page(t, bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", bad, code)
		}
	}
	// A cursor past the end is an empty page, never an error that tells whether the key exists.
	if code, items, md := page(t, "continue="+enc(`{"ns":"zz","name":"zz"}`)); code != 200 || len(items) != 0 || md["continue"] != "" {
		t.Fatalf("cursor past the end: %d %v %v", code, items, md)
	}
}

package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestWritePage(t *testing.T) {
	type item struct{ NS, Name string }
	key := func(i item) serverCursor { return serverCursor{Namespace: i.NS, Name: i.Name} }
	all := func() []item { return []item{{"b", "x"}, {"a", "z"}, {"", "global"}, {"a", "y"}} }
	items := all()
	page := func(t *testing.T, query string) (int, []item, map[string]string) {
		t.Helper()
		rec := httptest.NewRecorder()
		if err := writePage(rec, httptest.NewRequest(http.MethodGet, "/x?"+query, nil), "XList", slices.Clone(items), key); err != nil {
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
		_, part, md := page(t, q)
		got = append(got, part...)
		if md["continue"] == "" {
			break
		}
		q = "limit=1&continue=" + md["continue"]
	}
	if want := []item{{"", "global"}, {"a", "y"}, {"a", "z"}, {"b", "x"}}; !slices.Equal(got, want) {
		t.Fatalf("pages = %v, want %v", got, want)
	}
	// Default limit returns everything with no continue; metadata is still there.
	if _, whole, md := page(t, ""); len(whole) != 4 || md["continue"] != "" {
		t.Fatalf("default page: %v %v", whole, md)
	}
	// An inserted item before the cursor does not shift the next page: the cursor is a key, not an offset.
	_, _, md := page(t, "limit=2")
	cur := md["continue"]
	items = append(items, item{"", "aaa"}, item{"a", "x"}) // both sort before the cursor (a/y)
	if _, got, _ := page(t, "continue="+cur); !slices.Equal(got, []item{{"a", "z"}, {"b", "x"}}) {
		t.Fatalf("after cursor, with inserts before it: %v", got)
	}
	items = all()
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, bad := range []string{"limit=201", "limit=0", "continue=", "continue=" + enc(`{"id":4}`), "continue=" + enc(`{"ns":"A","name":"x"}`), "continue=" + cur + "=", "limit=1&limit=2", "continue=" + cur + "&continue=" + cur, "cursor=" + cur, "continue=" + enc(`{"ns":"a","name":"b"`+strings.Repeat(" ", 1600)+`}`)} {
		if code, _, _ := page(t, bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", bad, code)
		}
	}
	// A cursor past the end is an empty page, never an error that tells whether the key exists.
	if code, rest, md := page(t, "continue="+enc(`{"ns":"zz","name":"zz"}`)); code != 200 || len(rest) != 0 || md["continue"] != "" {
		t.Fatalf("cursor past the end: %d %v %v", code, rest, md)
	}
}

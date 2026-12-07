package auth

import (
	"errors"
	"testing"
)

func TestResolveAppClientID(t *testing.T) {
	const id = "7009f359-1451-429f-94d7-535d5c0c73c0"
	for _, tc := range []struct {
		name, env string
		want      string
		wantErr   bool
		notFound  bool
	}{
		{"hit", `[{"name":"dev-gcp:team-a:app","clientId":"` + id + `"}]`, id, false, false},
		{"unset", "", "", true, false},
		{"invalid json", `{`, "", true, false},
		{"no entry", `[{"name":"dev-gcp:team-a:other","clientId":"` + id + `"}]`, "", true, true},
		{"other namespace", `[{"name":"dev-gcp:team-b:app","clientId":"` + id + `"}]`, "", true, true},
		{"two ids", `[{"name":"dev-gcp:team-a:app","clientId":"` + id + `"},{"name":"dev-gcp:team-a:app","clientId":"66666666-6666-4666-8666-666666666666"}]`, "", true, false},
		{"blank id", `[{"name":"dev-gcp:team-a:app","clientId":" "}]`, "", true, false},
		{"blank beside valid", `[{"name":"dev-gcp:team-a:app","clientId":"` + id + `"},{"name":"dev-gcp:team-a:app","clientId":""}]`, "", true, false},
		{"blank before valid", `[{"name":"dev-gcp:team-a:app","clientId":""},{"name":"dev-gcp:team-a:app","clientId":"` + id + `"}]`, "", true, false},
		{"not a uuid", `[{"name":"dev-gcp:team-a:app","clientId":"ABC"}]`, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AZURE_APP_PRE_AUTHORIZED_APPS", tc.env)
			got, err := ResolveAppClientID("dev-gcp", "team-a", "app")
			if got != tc.want || (err != nil) != tc.wantErr || errors.Is(err, ErrNotPreAuthorized) != tc.notFound {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

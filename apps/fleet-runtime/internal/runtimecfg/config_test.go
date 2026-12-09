package runtimecfg

import (
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoad(t *testing.T) {
	ok := map[string]string{EnvEnabled: "true", EnvToolPath: "ingress", EnvChannel: "http", EnvWhitelist: "10.0.0.0/8, 2001:db8::/32"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range ok {
			m[a] = b
		}
		m[k] = v
		return m
	}
	for name, tc := range map[string]struct {
		env     map[string]string
		enabled bool
		wantErr bool
	}{
		"unset is off":        {env: nil},
		"false is off":        {env: map[string]string{EnvEnabled: "false", EnvToolPath: "bogus"}},
		"true loads":          {env: ok, enabled: true},
		"yes is an error":     {env: with(EnvEnabled, "yes"), wantErr: true},
		"psc reserved":        {env: with(EnvToolPath, "psc"), wantErr: true},
		"pubsub reserved":     {env: with(EnvChannel, "pubsub"), wantErr: true},
		"empty whitelist":     {env: with(EnvWhitelist, ""), wantErr: true},
		"catch-all":           {env: with(EnvWhitelist, "0.0.0.0/0"), wantErr: true},
		"mapped v4":           {env: with(EnvWhitelist, "::ffff:10.0.0.0/104"), wantErr: true},
		"33 entries":          {env: with(EnvWhitelist, strings.TrimSuffix(strings.Repeat("10.0.0.0/8,", 33), ",")), wantErr: true},
		"32 entries":          {env: with(EnvWhitelist, strings.TrimSuffix(strings.Repeat("10.0.0.0/8,", 32), ",")), enabled: true},
		"v6 broader than /32": {env: with(EnvWhitelist, "2000::/3"), wantErr: true},
		"trailing empty item": {env: with(EnvWhitelist, "10.0.0.0/8,"), wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, enabled, err := Load(env(tc.env))
			if (err != nil) != tc.wantErr || enabled != tc.enabled {
				t.Fatalf("enabled=%v err=%v, want enabled=%v err=%v", enabled, err, tc.enabled, tc.wantErr)
			}
		})
	}
}

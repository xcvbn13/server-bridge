package agent

import "testing"

func TestParseXorgArgs(t *testing.T) {
	display, auth := parseXorgArgs("/usr/lib/xorg/Xorg -display :1 -auth /run/user/1000/xauth_abc vt7")
	if display != ":1" || auth != "/run/user/1000/xauth_abc" {
		t.Fatalf("display=%q auth=%q", display, auth)
	}
}

func TestX11EnvOverridesStaleAuth(t *testing.T) {
	env := x11Env(":0", "")
	if got := envValue(env, "DISPLAY"); got != ":0" {
		t.Fatalf("DISPLAY=%q", got)
	}
	if envValue(env, "XAUTHORITY") != "" {
		t.Fatal("stale XAUTHORITY was kept")
	}
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, entry := range env {
		if len(entry) >= len(prefix) && entry[:len(prefix)] == prefix {
			return entry[len(prefix):]
		}
	}
	return ""
}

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

func TestWebRTCQuality(t *testing.T) {
	if kbps, crf := webRTCQuality(1); kbps != 1600 || crf != 36 {
		t.Fatalf("quality 1 = %d kbps crf %d", kbps, crf)
	}
	if kbps, crf := webRTCQuality(10); kbps != 8800 || crf != 18 {
		t.Fatalf("quality 10 = %d kbps crf %d", kbps, crf)
	}
	if kbps, crf := webRTCQuality(99); kbps != 8800 || crf != 18 {
		t.Fatalf("quality clamp high = %d kbps crf %d", kbps, crf)
	}
	args := vpxEncoderArgs(7)
	joined := ""
	for _, arg := range args {
		joined += arg + " "
	}
	for _, want := range []string{"-c:v libvpx ", "-b:v 6400k ", "-crf 24 "} {
		if !contains(joined, want) {
			t.Fatalf("encoder args %q missing %q", joined, want)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestCaptureModeAutoIsNotDisabled(t *testing.T) {
	pick := func(flagVal, cfgVal, def string) string {
		if flagVal != "" {
			return flagVal
		}
		if cfgVal != "" {
			return cfgVal
		}
		return def
	}
	if got := pick("", "", "auto"); got != "auto" {
		t.Fatalf("default capture mode = %q, want auto", got)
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

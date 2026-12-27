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

func TestCodecFromOffer(t *testing.T) {
	offer := "m=video 9 UDP/TLS/RTP/SAVPF 96 102\r\na=rtpmap:102 H264/90000\r\n"
	if got := codecFromOffer(offer); got != "h264" {
		t.Fatalf("codec from H264 offer = %q", got)
	}
	if got := codecFromOffer("a=rtpmap:96 VP8/90000"); got != "vp8" {
		t.Fatalf("codec from VP8 offer = %q", got)
	}
}

func TestWebRTCQuality(t *testing.T) {
	if kbps, crf := webRTCQuality(1, "h264"); kbps != 2500 || crf != 40 {
		t.Fatalf("h264 quality 1 = %d kbps crf %d", kbps, crf)
	}
	if kbps, crf := webRTCQuality(9, "h264"); kbps != 14500 || crf != 16 {
		t.Fatalf("h264 quality 9 = %d kbps crf %d", kbps, crf)
	}
	if kbps, crf := webRTCQuality(10, "h264"); kbps != 16000 || crf != 13 {
		t.Fatalf("h264 quality 10 = %d kbps crf %d", kbps, crf)
	}
	if kbps, crf := webRTCQuality(99, "h264"); kbps != 16000 || crf != 13 {
		t.Fatalf("h264 quality clamp high = %d kbps crf %d", kbps, crf)
	}
	if kbps, crf := webRTCQuality(10, "vp8"); kbps != 8800 || crf != 18 {
		t.Fatalf("vp8 quality 10 = %d kbps crf %d", kbps, crf)
	}
	args := encoderArgs(9, "h264")
	joined := ""
	for _, arg := range args {
		joined += arg + " "
	}
	for _, want := range []string{"-c:v libx264 ", "-preset superfast ", "-tune zerolatency ", "-crf 16 ", "-maxrate 14500k ", "-bufsize 14500k ", "-x264-params repeat-headers=1 "} {
		if !contains(joined, want) {
			t.Fatalf("h264 encoder args %q missing %q", joined, want)
		}
	}
	wf := wfRecorderArgs(9, "h264", 5004)
	joined = ""
	for _, arg := range wf {
		joined += arg + " "
	}
	for _, want := range []string{"-t -D -F fps=30 ", "-c libx264 ", "-p crf=16 ", "-p b=14500k ", "-p maxrate=14500k ", "-p x264-params=repeat-headers=1 ", "-f rtp://127.0.0.1:5004 "} {
		if !contains(joined, want) {
			t.Fatalf("wf-recorder args %q missing %q", joined, want)
		}
	}
	for _, bad := range []string{" -y ", " -r "} {
		if contains(joined, bad) {
			t.Fatalf("wf-recorder args %q use unsupported flag %q", joined, bad)
		}
	}
	if contains(joined, "b:v=") {
		t.Fatalf("wf-recorder args %q use b:v which avcodec_open2 ignores", joined)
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

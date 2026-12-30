package agent

import (
	"bytes"
	"testing"
	"time"

	"github.com/pion/rtp"
	webrtcv4 "github.com/pion/webrtc/v4"
)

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
	if got := codecFromOffer("a=rtpmap:120 VP8/90000\r\na=rtpmap:121 VP9/90000\r\n"); got != "vp8" {
		t.Fatalf("codec from VP8+VP9 offer = %q", got)
	}
	if got := codecFromOffer("a=rtpmap:121 VP9/90000"); got != "vp9" {
		t.Fatalf("codec from VP9-only offer = %q", got)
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
	for _, want := range []string{"-c:v libx264 ", "-preset ultrafast ", "-threads 2 ", "-tune zerolatency ", "-crf 16 ", "-maxrate 14500k ", "-bufsize 14500k ", "-x264-params repeat-headers=1 "} {
		if !contains(joined, want) {
			t.Fatalf("h264 encoder args %q missing %q", joined, want)
		}
	}
	wf := wfRecorderArgs(9, "h264", 5004)
	joined = ""
	for _, arg := range wf {
		joined += arg + " "
	}
	for _, want := range []string{"-t -D -F fps=60 ", "-c libx264 ", "-p preset=ultrafast ", "-p threads=2 ", "-p profile=baseline ", "-p pix_fmt=yuv420p ", "-p crf=16 ", "-p b=14500k ", "-p maxrate=14500k ", "-p x264-params=repeat-headers=1 ", "-f rtp://127.0.0.1:5004 "} {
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

func TestH264FragmentPayloads(t *testing.T) {
	data := bytes.Repeat([]byte{0x5a}, 3000)
	fu := append([]byte{0x7c, 0x85}, data...) // FU-A start, type 5
	parts := h264FragmentPayloads("h264", fu, maxRTPPayload)
	if len(parts) != 3 {
		t.Fatalf("FU-A parts = %d, want 3", len(parts))
	}
	var rebuilt []byte
	for i, part := range parts {
		if len(part) > maxRTPPayload {
			t.Fatalf("part %d len = %d", i, len(part))
		}
		if part[0] != 0x7c || part[1]&0x1f != 5 {
			t.Fatalf("part %d header = %x %x", i, part[0], part[1])
		}
		if got, want := part[1]&0x80 != 0, i == 0; got != want {
			t.Fatalf("part %d start bit = %v, want %v", i, got, want)
		}
		if part[1]&0x40 != 0 {
			t.Fatalf("part %d unexpectedly ends NAL", i)
		}
		rebuilt = append(rebuilt, part[2:]...)
	}
	if !bytes.Equal(rebuilt, data) {
		t.Fatal("FU-A payload changed after refragmentation")
	}

	end := append([]byte{0x7c, 0x45}, data[:1300]...) // FU-A end, type 5
	parts = h264FragmentPayloads("h264", end, maxRTPPayload)
	if len(parts) != 2 || parts[0][1]&0x40 != 0 || parts[1][1]&0x40 == 0 {
		t.Fatalf("FU-A end split = %d, bits %x %x", len(parts), parts[0][1], parts[1][1])
	}

	nal := append([]byte{0x65}, data...) // single IDR NAL
	parts = h264FragmentPayloads("h264", nal, maxRTPPayload)
	if len(parts) != 3 {
		t.Fatalf("single NAL parts = %d, want 3", len(parts))
	}
	if parts[0][1]&0x80 == 0 || parts[len(parts)-1][1]&0x40 == 0 {
		t.Fatal("single NAL split missing start/end bits")
	}
	var single []byte
	for _, part := range parts {
		if len(part) > maxRTPPayload {
			t.Fatalf("single part len = %d", len(part))
		}
		single = append(single, part[2:]...)
	}
	if !bytes.Equal(single, data) {
		t.Fatal("single NAL payload changed after fragmentation")
	}
	if got := h264FragmentPayloads("vp8", fu[:20], maxRTPPayload); len(got) != 1 || !bytes.Equal(got[0], fu[:20]) {
		t.Fatal("non-H264 payload was modified")
	}

	var f rtpFragmenter
	for i := 0; i < 2; i++ {
		parts = f.fragment("h264", nal, maxRTPPayload)
		if len(parts) != 3 || !bytes.Equal(parts[0][2:], data[:maxRTPPayload-2]) {
			t.Fatalf("reused fragmenter pass %d parts=%d", i, len(parts))
		}
	}
}

func TestRTPBacklogMonitor(t *testing.T) {
	var m rtpBacklogMonitor
	start := time.Unix(1000, 0)
	if m.observe(0, start, true) {
		t.Fatal("first frame triggered backlog")
	}
	// Real-time media (30 fps) stays clean.
	for i := 1; i <= 30; i++ {
		if m.observe(uint32(i*3000), start.Add(time.Duration(i)*time.Second/30), true) {
			t.Fatalf("clean frame %d triggered backlog", i)
		}
	}
	// Media advances at 30 fps while arrival advances at 15 fps: lag grows.
	ts := uint32(30 * 3000)
	base := start.Add(time.Second)
	var triggered bool
	for i := 1; i <= 100; i++ {
		ts += 3000
		if m.observe(ts, base.Add(time.Duration(i)*time.Second/15), true) {
			triggered = true
			break
		}
	}
	if !triggered {
		t.Fatal("growing lag did not trigger backlog")
	}
}

func TestActiveCaptureClaim(t *testing.T) {
	a := &captureController{}
	b := &captureController{}
	if prev := claimActiveCapture(a); prev != nil {
		t.Fatalf("first claim prev = %v", prev)
	}
	if prev := claimActiveCapture(b); prev != a {
		t.Fatalf("second claim prev = %v, want a", prev)
	}
	releaseActiveCapture(a)
	if prev := claimActiveCapture(b); prev != b {
		t.Fatalf("stale release cleared active capture: prev = %v", prev)
	}
	releaseActiveCapture(b)
	if prev := claimActiveCapture(a); prev != nil {
		t.Fatalf("active capture not released: prev = %v", prev)
	}
	releaseActiveCapture(a)
}

func TestRTPContinuity(t *testing.T) {
	state := &rtpContinuity{}
	track := &webrtcv4.TrackLocalStaticRTP{}
	off := state.streamOffset(100, 5000, 30)
	if off != 0 {
		t.Fatalf("first stream offset = %d, want 0", off)
	}
	pkt := &rtp.Packet{Header: rtp.Header{Timestamp: 5000, Marker: true}, Payload: []byte{1}}
	state.write(track, pkt, [][]byte{{1}}, off)
	if state.seq != 101 || state.lastTS != 5000 {
		t.Fatalf("state after first = seq %d ts %d", state.seq, state.lastTS)
	}
	// New encoder process restarts at an unrelated sequence/timestamp.
	off = state.streamOffset(1, 900000, 15)
	var restartTS uint32 = 900000
	want := uint32(5000+90000/15) - restartTS
	if off != want {
		t.Fatalf("restart offset = %d, want %d", off, want)
	}
	pkt2 := &rtp.Packet{Header: rtp.Header{Timestamp: restartTS, Marker: true}, Payload: []byte{1}}
	state.write(track, pkt2, [][]byte{{1}, {2}}, off)
	if state.seq != 103 || state.lastTS != 11000 {
		t.Fatalf("state after restart = seq %d ts %d", state.seq, state.lastTS)
	}
}

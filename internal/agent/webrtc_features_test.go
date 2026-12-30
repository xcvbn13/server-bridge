package agent

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	webrtcv4 "github.com/pion/webrtc/v4"
	"github.com/xcvbn13/server-bridge/internal/proto"
)

func TestNormalizeWebRTCSettings(t *testing.T) {
	got := normalizeWebRTCSettings(webRTCSettings{Quality: 0, FPS: 100, Scale: 10})
	if got != (webRTCSettings{Quality: 1, FPS: proto.MaxWebRTCFPS, Scale: 100}) {
		t.Fatalf("normalized = %+v", got)
	}
	if got := normalizeWebRTCSettings(webRTCSettings{Quality: 99, FPS: 0, Scale: 200}); got != (webRTCSettings{Quality: 10, FPS: 60, Scale: 100}) {
		t.Fatalf("normalized high = %+v", got)
	}
	if got := normalizeWebRTCSettings(webRTCSettings{Quality: 5, FPS: 24, Scale: 50}); got != (webRTCSettings{Quality: 5, FPS: 24, Scale: 50}) {
		t.Fatalf("valid settings changed = %+v", got)
	}
}

func TestEncoderArgsSettings(t *testing.T) {
	settings := webRTCSettings{Quality: 9, FPS: 15, Scale: 50}
	args := strings.Join(encoderArgsWith(settings, "vp9"), " ")
	for _, want := range []string{"-c:v libvpx-vp9", "-g 30"} {
		if !strings.Contains(args, want) {
			t.Errorf("vp9 args %q missing %q", args, want)
		}
	}
	wf := strings.Join(wfRecorderArgsWith(settings, "vp9", 5004), " ")
	for _, want := range []string{"-t -D -F scale=trunc(iw*50/100/2)*2:-2,fps=15 ", "-c libvpx-vp9", "-p g=30", "-f rtp://127.0.0.1:5004"} {
		if !strings.Contains(wf, want) {
			t.Errorf("vp9 wf-recorder args %q missing %q", wf, want)
		}
	}
	wf60 := strings.Join(wfRecorderArgsWith(webRTCSettings{Quality: 9, FPS: 60, Scale: 100}, "h264", 5004), " ")
	for _, want := range []string{"-t -D -F fps=60 ", "-c libx264", "-p preset=ultrafast", "-p threads=4", "-p profile=baseline", "-p pix_fmt=yuv420p"} {
		if !strings.Contains(wf60, want) {
			t.Errorf("h264 60fps wf-recorder args %q missing %q", wf60, want)
		}
	}
	if got := scaleFilter(50); !strings.Contains(got, "scale=trunc(iw*50/100/2)*2:-2") {
		t.Errorf("scale filter = %q", got)
	}
}

func TestCodecFromOfferVP9(t *testing.T) {
	if got := codecFromOffer("a=rtpmap:98 VP9/90000"); got != "vp9" {
		t.Fatalf("codec = %q", got)
	}
}

func TestWebRTCCapabilities(t *testing.T) {
	caps := webRTCCapabilities()
	if caps.Protocol != proto.WebRTCProtocolVersion || !caps.DataChannels || !caps.Clipboard || !caps.ClipboardGet || !caps.IceRestart || !caps.FPS || !caps.Scale {
		t.Fatalf("capabilities = %+v", caps)
	}
}

func TestWebRTCInterceptors(t *testing.T) {
	registry, err := newWebRTCInterceptors(&webrtcv4.MediaEngine{})
	if err != nil || registry == nil {
		t.Fatalf("interceptors = %v, %v", registry, err)
	}
}

func TestPionICEServers(t *testing.T) {
	got := pionICEServers([]proto.ICEServer{
		{URLs: []string{"stun:a:3478"}},
		{URLs: nil, Username: "skip"},
		{URLs: []string{"turn:b:3478"}, Username: "u", Credential: "p"},
	})
	if len(got) != 2 || got[1].Username != "u" || got[1].Credential != "p" {
		t.Fatalf("servers = %+v", got)
	}
}

func TestHandleWebRTCPointerOnlyMove(t *testing.T) {
	ch := &fakeChannel{}
	if err := handleWebRTCPointer(ch, []byte(`{"type":"button","button":0,"down":true}`)); err == nil {
		t.Fatal("pointer channel accepted button event")
	}
	err := handleWebRTCPointer(ch, []byte(`{"type":"move","x":0.5,"y":0.5}`))
	if err != nil && strings.Contains(err.Error(), "only accepts move") {
		t.Fatalf("move rejected: %v", err)
	}
}

func TestHandleWebRTCInputClipboardAckAndGet(t *testing.T) {
	prevR, prevW := desktopClipboardReader, desktopClipboardWriter
	defer func() { desktopClipboardReader, desktopClipboardWriter = prevR, prevW }()
	stored := ""
	desktopClipboardWriter = func(text string) error {
		stored = text
		return nil
	}
	desktopClipboardReader = func() (string, error) { return stored, nil }

	ch := &fakeChannel{}
	if err := handleWebRTCInput(ch, []byte(`{"type":"clipboard","id":"set-1","text":"hello"}`)); err != nil {
		t.Fatal(err)
	}
	if stored != "hello" || len(ch.sent) != 1 {
		t.Fatalf("stored=%q sent=%v", stored, ch.sent)
	}
	var ack map[string]any
	if err := json.Unmarshal([]byte(ch.sent[0]), &ack); err != nil {
		t.Fatal(err)
	}
	if ack["type"] != "clipboard-ack" || ack["id"] != "set-1" || ack["ok"] != true {
		t.Fatalf("ack = %v", ack)
	}

	ch = &fakeChannel{}
	if err := handleWebRTCInput(ch, []byte(`{"type":"clipboard-get","id":"get-1"}`)); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		OK   bool   `json:"ok"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(ch.sent[0]), &got); err != nil {
		t.Fatal(err)
	}
	if got.Type != "clipboard-text" || got.ID != "get-1" || !got.OK || got.Text != "hello" {
		t.Fatalf("get reply = %+v", got)
	}

	ch = &fakeChannel{}
	big := `{"type":"clipboard","id":"set-2","text":"` + strings.Repeat("a", proto.ClipboardLimit+1) + `"}`
	if err := handleWebRTCInput(ch, []byte(big)); err == nil {
		t.Fatal("oversized clipboard accepted")
	}
	if len(ch.sent) != 1 || !strings.Contains(ch.sent[0], `"ok":false`) {
		t.Fatalf("failure ack = %v", ch.sent)
	}

	desktopClipboardReader = func() (string, error) { return "", errors.New("no clipboard tool") }
	ch = &fakeChannel{}
	if err := handleWebRTCInput(ch, []byte(`{"type":"clipboard-get","id":"get-2"}`)); err != nil {
		t.Fatalf("clipboard-get failure returned error: %v", err)
	}
	if len(ch.sent) != 1 || !strings.Contains(ch.sent[0], `"id":"get-2"`) || !strings.Contains(ch.sent[0], `"ok":false`) {
		t.Fatalf("get failure ack = %v", ch.sent)
	}
}

package agent

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"net"
	"syscall"
	"testing"
	"unsafe"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

func TestParseInputEvent(t *testing.T) {
	cases := []struct {
		name, data string
		kind       int
		wantErr    bool
	}{
		{"move", `{"type":"move","x":0.25,"y":0.75}`, inputMove, false},
		{"move edges", `{"type":"move","x":0,"y":1}`, inputMove, false},
		{"move low", `{"type":"move","x":-0.1,"y":0.5}`, 0, true},
		{"move high", `{"type":"move","x":0.5,"y":1.1}`, 0, true},
		{"move missing", `{"type":"move","x":0.5}`, 0, true},
		{"button", `{"type":"button","button":2,"down":true}`, inputButton, false},
		{"button bad", `{"type":"button","button":9,"down":true}`, 0, true},
		{"button missing", `{"type":"button","button":0}`, 0, true},
		{"wheel", `{"type":"wheel","dx":-1,"dy":3}`, inputWheel, false},
		{"wheel huge", `{"type":"wheel","dx":0,"dy":101}`, 0, true},
		{"key", `{"type":"key","code":"KeyA","down":true}`, inputKey, false},
		{"key unknown", `{"type":"key","code":"BogusKey","down":true}`, 0, true},
		{"key missing", `{"type":"key","code":"KeyA"}`, 0, true},
		{"unknown", `{"type":"tap","x":0.1}`, 0, true},
		{"garbage", `{`, 0, true},
		{"empty", ``, 0, true},
	}
	for _, c := range cases {
		got, err := parseInputEvent([]byte(c.data))
		if c.wantErr {
			if err == nil {
				t.Errorf("%s: expected error", c.name)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error: %v", c.name, err)
			continue
		}
		if got.kind != c.kind {
			t.Errorf("%s: kind=%d want %d", c.name, got.kind, c.kind)
		}
	}
}

func TestKeyCodeMap(t *testing.T) {
	want := map[string]uint16{
		"KeyA": 30, "Digit0": 11, "ShiftLeft": 42, "ControlRight": 97,
		"MetaLeft": 125, "MetaRight": 126, "ArrowLeft": 105, "F12": 88,
		"NumpadEnter": 96, "AudioVolumeMute": 113, "BrowserBack": 158,
	}
	for name, code := range want {
		if got := keyCodeMap[name]; got != code {
			t.Errorf("keyCodeMap[%q]=%d want %d", name, got, code)
		}
	}
	for name, code := range keyCodeMap {
		if code == 0 {
			t.Errorf("key %q maps to reserved code 0", name)
		}
	}
}

type fakeChannel struct{ sent []string }

func (f *fakeChannel) SendText(text string) error {
	f.sent = append(f.sent, text)
	return nil
}

func TestHandleWebRTCInputPing(t *testing.T) {
	ch := &fakeChannel{}
	if err := handleWebRTCInput(ch, []byte(`{"type":"ping"}`)); err != nil {
		t.Fatal(err)
	}
	if len(ch.sent) != 1 || ch.sent[0] != `{"type":"pong"}` {
		t.Fatalf("pong=%v", ch.sent)
	}
}

func TestHandleWebRTCInputClipboard(t *testing.T) {
	prev := desktopClipboardWriter
	var got string
	desktopClipboardWriter = func(text string) error {
		got = text
		return nil
	}
	defer func() { desktopClipboardWriter = prev }()

	ch := &fakeChannel{}
	if err := handleWebRTCInput(ch, []byte(`{"type":"clipboard","text":"hello remote"}`)); err != nil {
		t.Fatal(err)
	}
	if got != "hello remote" {
		t.Fatalf("clipboard text = %q", got)
	}
	if err := handleWebRTCInput(ch, []byte(`{"type":"clipboard"}`)); err == nil {
		t.Fatal("clipboard without text accepted")
	}
}

func TestServeClipboard(t *testing.T) {
	prevR, prevW := desktopClipboardReader, desktopClipboardWriter
	defer func() { desktopClipboardReader, desktopClipboardWriter = prevR, prevW }()
	stored := ""
	desktopClipboardWriter = func(text string) error {
		stored = text
		return nil
	}
	desktopClipboardReader = func() (string, error) { return stored, nil }

	roundTrip := func(req proto.ClipboardRequest) proto.ClipboardResult {
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		go serveClipboard(a, bufio.NewReader(a))
		body, _ := json.Marshal(req)
		if _, err := b.Write(append(body, '\n')); err != nil {
			t.Fatal(err)
		}
		line, err := bufio.NewReader(b).ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var res proto.ClipboardResult
		if err := json.Unmarshal(line, &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := roundTrip(proto.ClipboardRequest{Op: "set", Text: "hello"}); !res.OK || stored != "hello" {
		t.Fatalf("set result=%+v stored=%q", res, stored)
	}
	if res := roundTrip(proto.ClipboardRequest{Op: "get"}); res.Text != "hello" {
		t.Fatalf("get result=%+v", res)
	}
}

func TestHandleWebRTCInputRejectsBadEvent(t *testing.T) {
	ch := &fakeChannel{}
	if err := handleWebRTCInput(ch, []byte(`{"type":"move","x":2,"y":0.5}`)); err == nil {
		t.Fatal("out-of-range move accepted")
	}
	if len(ch.sent) != 0 {
		t.Fatalf("unexpected replies: %v", ch.sent)
	}
}

func TestEncodeInputEvents(t *testing.T) {
	events := []inputEventWire{{typ: evKey, code: 30, value: 1}, {typ: evSyn, code: 0}}
	buf := encodeInputEvents(events)
	timevalSize := int(unsafe.Sizeof(syscall.Timeval{}))
	eventSize := timevalSize + 8
	if len(buf) != 2*eventSize {
		t.Fatalf("encoded size=%d want %d", len(buf), 2*eventSize)
	}
	first := buf[:eventSize]
	if typ := binary.LittleEndian.Uint16(first[timevalSize:]); typ != evKey {
		t.Fatalf("type=%d", typ)
	}
	if code := binary.LittleEndian.Uint16(first[timevalSize+2:]); code != 30 {
		t.Fatalf("code=%d", code)
	}
	if value := int32(binary.LittleEndian.Uint32(first[timevalSize+4:])); value != 1 {
		t.Fatalf("value=%d", value)
	}
	last := buf[eventSize:]
	if typ := binary.LittleEndian.Uint16(last[timevalSize:]); typ != evSyn {
		t.Fatalf("last type=%d", typ)
	}
}

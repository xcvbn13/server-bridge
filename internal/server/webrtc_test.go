package server

import (
	"testing"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

func TestValidWebRTCQuality(t *testing.T) {
	for _, q := range []int{1, 5, 10} {
		if !validWebRTCMessage(proto.WebRTCMessage{Type: "quality", Quality: q}) {
			t.Fatalf("quality %d rejected", q)
		}
	}
	for _, q := range []int{0, 11, -1} {
		if validWebRTCMessage(proto.WebRTCMessage{Type: "quality", Quality: q}) {
			t.Fatalf("quality %d accepted", q)
		}
	}
}

func TestForwardWebRTCMessage(t *testing.T) {
	if !forwardWebRTCMessage(proto.WebRTCMessage{Type: "error", Error: "capture failed"}) {
		t.Fatal("valid agent error was dropped")
	}
	if forwardWebRTCMessage(proto.WebRTCMessage{Type: "error"}) {
		t.Fatal("empty agent error was forwarded")
	}
	if forwardWebRTCMessage(proto.WebRTCMessage{Type: "answer", SDP: "x"}) {
		t.Fatal("non-error was treated as agent error")
	}
}

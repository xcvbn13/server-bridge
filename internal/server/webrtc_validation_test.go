package server

import (
	"testing"
	"time"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

const testOfferSDP = "v=0\r\n" +
	"o=- 1 1 IN IP4 127.0.0.1\r\n" +
	"s=-\r\n" +
	"t=0 0\r\n" +
	"m=video 9 UDP/TLS/RTP/SAVPF 96\r\n" +
	"c=IN IP4 0.0.0.0\r\n" +
	"a=rtpmap:96 VP8/90000\r\n"

const testCandidateJSON = `{"candidate":"candidate:1 1 udp 2122260223 192.0.2.1 54321 typ host","sdpMid":"0","sdpMLineIndex":0}`

func TestTicketSingleUseAndBinding(t *testing.T) {
	hub := newWebRTCHub()
	now := time.Unix(100, 0)
	ticket := webRTCticket{userID: "u1", deviceID: "d1", sessionID: "s1", expires: now.Add(30 * time.Second)}
	token := hub.issueTicket(ticket, now)
	if token == "" {
		t.Fatal("empty token")
	}
	if _, ok := hub.consumeTicket(token, "u2", "d1", now); ok {
		t.Fatal("ticket accepted for wrong user")
	}
	if _, ok := hub.consumeTicket(token, "u1", "d2", now); ok {
		t.Fatal("ticket accepted for wrong device")
	}
	// Failed attempts must still burn the one-time token.
	if _, ok := hub.consumeTicket(token, "u1", "d1", now); ok {
		t.Fatal("consumed ticket accepted")
	}

	token = hub.issueTicket(ticket, now)
	if _, ok := hub.consumeTicket(token, "u1", "d1", now.Add(31*time.Second)); ok {
		t.Fatal("expired ticket accepted")
	}
}

func TestWebRTCSessionCap(t *testing.T) {
	hub := newWebRTCHub()
	for i := 0; i < webrtcMaxSessions; i++ {
		if !hub.add(string(rune('a'+i)), &webRTCSession{deviceID: "d1"}) {
			t.Fatalf("session %d rejected", i)
		}
	}
	if hub.add("extra", &webRTCSession{deviceID: "d1"}) {
		t.Fatal("session cap not enforced")
	}
	if !hub.add("other", &webRTCSession{deviceID: "d2"}) {
		t.Fatal("cap applied across devices")
	}
}

func TestValidWebRTCMessage(t *testing.T) {
	if !validWebRTCMessage(proto.WebRTCMessage{Type: "offer", SDP: testOfferSDP}) {
		t.Fatal("valid offer rejected")
	}
	if !validWebRTCMessage(proto.WebRTCMessage{Type: "answer", SDP: testOfferSDP}) {
		t.Fatal("valid answer rejected")
	}
	if validWebRTCMessage(proto.WebRTCMessage{Type: "offer", SDP: "not sdp"}) {
		t.Fatal("invalid SDP accepted")
	}
	if validWebRTCMessage(proto.WebRTCMessage{Type: "offer", SDP: "v=0\r\n"}) {
		t.Fatal("SDP without video accepted")
	}
	if !validWebRTCMessage(proto.WebRTCMessage{Type: "settings", Quality: 5, FPS: 30, Scale: 100}) {
		t.Fatal("valid settings rejected")
	}
	if validWebRTCMessage(proto.WebRTCMessage{Type: "settings", Quality: 5, FPS: 61, Scale: 100}) {
		t.Fatal("FPS out of range accepted")
	}
	if validWebRTCMessage(proto.WebRTCMessage{Type: "settings", Quality: 5, FPS: 30, Scale: 10}) {
		t.Fatal("scale out of range accepted")
	}
}

func TestValidCandidate(t *testing.T) {
	if !validCandidate(testCandidateJSON) {
		t.Fatal("valid candidate rejected")
	}
	cases := []string{
		"",
		"{}",
		`{"candidate":"evil 1 udp 1 192.0.2.1 1 typ host"}`,
		`{"candidate":"candidate:1 1 udp 1 192.0.2.1 1 host"}`,
		`{"candidate":"candidate:1 1 udp 1 192.0.2.1 1 typ host\r\n"}`,
	}
	for _, raw := range cases {
		if validCandidate(raw) {
			t.Errorf("candidate %q accepted", raw)
		}
	}
}

func TestValidAgentWebRTCMessage(t *testing.T) {
	hello := proto.WebRTCMessage{
		Type:     "hello",
		Protocol: proto.WebRTCProtocolVersion,
		Capabilities: &proto.WebRTCCapabilities{
			Protocol:     proto.WebRTCProtocolVersion,
			VideoCodecs:  []string{"h264", "vp8"},
			DataChannels: true,
		},
	}
	if !validAgentWebRTCMessage(hello) {
		t.Fatal("valid hello rejected")
	}
	bad := hello
	bad.Capabilities = &proto.WebRTCCapabilities{Protocol: 1}
	if validAgentWebRTCMessage(bad) {
		t.Fatal("old protocol hello accepted")
	}
	if validAgentWebRTCMessage(proto.WebRTCMessage{Type: "session"}) {
		t.Fatal("browser-only message accepted from agent")
	}
	if !validAgentWebRTCMessage(proto.WebRTCMessage{Type: "answer", SDP: testOfferSDP}) {
		t.Fatal("valid agent answer rejected")
	}
	if validAgentWebRTCMessage(proto.WebRTCMessage{Type: "answer", SDP: "x"}) {
		t.Fatal("invalid agent answer accepted")
	}
}

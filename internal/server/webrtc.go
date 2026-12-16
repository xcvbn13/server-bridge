package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/coder/websocket"
	"github.com/xcvbn13/server-bridge/internal/proto"
)

type webRTCSession struct {
	browser *websocket.Conn
}

type webRTCHub struct {
	mu       sync.Mutex
	sessions map[string]*webRTCSession
}

func newWebRTCHub() *webRTCHub {
	return &webRTCHub{sessions: make(map[string]*webRTCSession)}
}

func (h *webRTCHub) add(id string, session *webRTCSession) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.sessions[id]; exists {
		return false
	}
	h.sessions[id] = session
	return true
}

func (h *webRTCHub) remove(id string, session *webRTCSession) {
	h.mu.Lock()
	if h.sessions[id] == session {
		delete(h.sessions, id)
	}
	h.mu.Unlock()
}

func (s *Server) handleWebRTC(w http.ResponseWriter, r *http.Request) {
	user, device, mux, ok := s.authorizeDevice(w, r, r.PathValue("id"))
	if !ok {
		return
	}

	id := randHex(16)
	stream, err := openStream(mux, "webrtc")
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "device offline")
		return
	}
	defer stream.Close()

	browser, err := websocket.Accept(w, r, websocketOptions)
	if err != nil {
		return
	}
	browser.SetReadLimit(64 << 10)
	session := &webRTCSession{browser: browser}
	if !s.webRTC.add(id, session) {
		browser.Close(websocket.StatusInternalError, "session collision")
		return
	}
	defer s.webRTC.remove(id, session)
	s.store.Audit(r.Context(), user.ID, device.ID, "open:webrtc")

	if err := writeWebRTCMessage(stream, proto.WebRTCMessage{Type: "session", SessionID: id}); err != nil {
		return
	}

	go func() {
		for {
			message, err := readWebRTCMessage(stream)
			if err != nil {
				return
			}
			if message.Type != "error" && !validWebRTCMessage(message) {
				continue
			}
			if message.Type == "error" && !forwardWebRTCMessage(message) {
				continue
			}
			data, err := json.Marshal(message)
			if err != nil {
				return
			}
			if err := browser.Write(r.Context(), websocket.MessageText, data); err != nil {
				return
			}
		}
	}()

	for {
		typ, data, err := browser.Read(r.Context())
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			browser.Close(websocket.StatusUnsupportedData, "signaling requires JSON")
			return
		}
		var message proto.WebRTCMessage
		if json.Unmarshal(data, &message) != nil || !validWebRTCMessage(message) {
			browser.Close(websocket.StatusPolicyViolation, "invalid signaling message")
			return
		}
		message.SessionID = id
		if err := writeWebRTCMessage(stream, message); err != nil {
			return
		}
	}
}

func writeWebRTCMessage(stream interface{ Write([]byte) (int, error) }, message proto.WebRTCMessage) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	_, err = stream.Write(append(data, '\n'))
	return err
}

func readWebRTCMessage(stream interface{ Read([]byte) (int, error) }) (proto.WebRTCMessage, error) {
	var message proto.WebRTCMessage
	var data []byte
	one := []byte{0}
	for {
		count, err := stream.Read(one)
		if err != nil {
			return message, err
		}
		if count == 0 {
			continue
		}
		if one[0] == '\n' {
			break
		}
		if len(data) >= 64<<10 {
			return message, fmt.Errorf("signaling message too large")
		}
		data = append(data, one[0])
	}
	return message, json.Unmarshal(data, &message)
}

func validWebRTCMessage(message proto.WebRTCMessage) bool {
	switch message.Type {
	case "offer", "answer":
		return len(message.SDP) > 0
	case "candidate":
		return len(message.Candidate) > 0
	case "quality":
		return message.Quality >= 1 && message.Quality <= 10
	case "close":
		return true
	default:
		return false
	}
}

// forwardWebRTCMessage relays an agent-originated error message to the browser.
func forwardWebRTCMessage(message proto.WebRTCMessage) bool {
	return message.Type == "error" && len(message.Error) > 0 && len(message.Error) <= 4096
}

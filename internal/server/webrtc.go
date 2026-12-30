package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/sdp/v3"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

const (
	webrtcTicketTTL     = 30 * time.Second
	webrtcMaxSessions   = 4
	webrtcMessageLimit  = 64 << 10
	webrtcMaxSDPBytes   = 48 << 10
	webrtcMaxCandidate  = 2 << 10
	webrtcMaxErrorBytes = 4 << 10
	webrtcSignalRate    = 30
	webrtcSignalBurst   = 60
	webrtcTicketRate    = 10
	webrtcTicketBurst   = 20
)

type webRTCSession struct {
	browser  *websocket.Conn
	userID   string
	deviceID string
}

type webRTCticket struct {
	userID     string
	deviceID   string
	sessionID  string
	browserICE []proto.ICEServer
	agentICE   []proto.ICEServer
	forceTurn  bool
	expires    time.Time
}

type webRTCHub struct {
	mu       sync.Mutex
	sessions map[string]*webRTCSession
	tickets  map[string]webRTCticket
}

func newWebRTCHub() *webRTCHub {
	return &webRTCHub{
		sessions: make(map[string]*webRTCSession),
		tickets:  make(map[string]webRTCticket),
	}
}

func (h *webRTCHub) issueTicket(ticket webRTCticket, now time.Time) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for token, t := range h.tickets {
		if !now.Before(t.expires) {
			delete(h.tickets, token)
		}
	}
	token := randHex(24)
	h.tickets[token] = ticket
	return token
}

func (h *webRTCHub) consumeTicket(token, userID, deviceID string, now time.Time) (webRTCticket, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ticket, ok := h.tickets[token]
	if !ok {
		return webRTCticket{}, false
	}
	delete(h.tickets, token)
	if !now.Before(ticket.expires) || ticket.userID != userID || ticket.deviceID != deviceID {
		return webRTCticket{}, false
	}
	return ticket, true
}

func (h *webRTCHub) add(id string, session *webRTCSession) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.sessions[id]; exists {
		return false
	}
	count := 0
	for _, existing := range h.sessions {
		if existing.deviceID == session.deviceID {
			count++
		}
	}
	if count >= webrtcMaxSessions {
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

func (s *Server) handleWebRTCSession(w http.ResponseWriter, r *http.Request) {
	u, device, _, ok := s.authorizeDevice(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	s.ensureLimiters()
	if !s.webrtcRate.allow("ticket:" + u.ID + ":" + device.ID) {
		writeError(w, http.StatusTooManyRequests, "too many WebRTC session requests")
		return
	}
	now := time.Now()
	id := randHex(16)
	browserICE, agentICE, err := buildICEServers(s.cfg, id, now)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	expires := now.Add(webrtcTicketTTL)
	ticket := webRTCticket{
		userID:     u.ID,
		deviceID:   device.ID,
		sessionID:  id,
		browserICE: browserICE,
		agentICE:   agentICE,
		forceTurn:  s.cfg.WebRTCForceTurn,
		expires:    expires,
	}
	token := s.webRTC.issueTicket(ticket, now)
	writeJSON(w, http.StatusOK, map[string]any{
		"token":       token,
		"expires_at":  expires.Unix(),
		"ice_servers": browserICE,
		"force_turn":  s.cfg.WebRTCForceTurn,
	})
}

func (s *Server) handleWebRTC(w http.ResponseWriter, r *http.Request) {
	u, device, mux, ok := s.authorizeDevice(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	token := r.URL.Query().Get("token")
	if token == "" {
		writeError(w, http.StatusUnauthorized, "missing signaling token")
		return
	}
	ticket, ok := s.webRTC.consumeTicket(token, u.ID, device.ID, time.Now())
	if !ok {
		writeError(w, http.StatusForbidden, "invalid or expired signaling token")
		return
	}
	id := ticket.sessionID
	stream, err := openStreamHeader(mux, proto.Header{Kind: "webrtc", SessionID: id})
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "device offline")
		return
	}
	defer stream.Close()

	browser, err := websocket.Accept(w, r, websocketOptions)
	if err != nil {
		return
	}
	browser.SetReadLimit(webrtcMessageLimit)
	session := &webRTCSession{browser: browser, userID: u.ID, deviceID: device.ID}
	if !s.webRTC.add(id, session) {
		browser.Close(websocket.StatusTryAgainLater, "too many WebRTC sessions")
		return
	}
	defer s.webRTC.remove(id, session)
	defer browser.Close(websocket.StatusNormalClosure, "")
	s.store.Audit(r.Context(), u.ID, device.ID, "open:webrtc")

	config := proto.WebRTCMessage{
		Type:       "session",
		SessionID:  id,
		Protocol:   proto.WebRTCProtocolVersion,
		ICEServers: ticket.agentICE,
		ForceTurn:  ticket.forceTurn,
	}
	if err := writeWebRTCMessage(stream, config); err != nil {
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	agentLimit := newRateLimiter(webrtcSignalRate, webrtcSignalBurst)
	go func() {
		defer cancel()
		for {
			message, err := readWebRTCMessage(stream)
			if err != nil {
				return
			}
			if !agentLimit.allow("agent") {
				return
			}
			message.SessionID = id
			if message.Type == "error" {
				if !forwardWebRTCMessage(message) {
					continue
				}
			} else if !validAgentWebRTCMessage(message) {
				continue
			}
			data, err := json.Marshal(message)
			if err != nil {
				return
			}
			if err := browser.Write(ctx, websocket.MessageText, data); err != nil {
				return
			}
		}
	}()

	limit := newRateLimiter(webrtcSignalRate, webrtcSignalBurst)
	for {
		typ, data, err := browser.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			browser.Close(websocket.StatusUnsupportedData, "signaling requires JSON")
			return
		}
		if !limit.allow("signaling") {
			browser.Close(websocket.StatusPolicyViolation, "signaling rate limit exceeded")
			return
		}
		var message proto.WebRTCMessage
		if json.Unmarshal(data, &message) != nil || !validWebRTCMessage(message) {
			browser.Close(websocket.StatusPolicyViolation, "invalid signaling message")
			return
		}
		message.SessionID = id
		message.Protocol = proto.WebRTCProtocolVersion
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
		if len(data) >= webrtcMessageLimit {
			return message, fmt.Errorf("signaling message too large")
		}
		data = append(data, one[0])
	}
	return message, json.Unmarshal(data, &message)
}

func validWebRTCMessage(message proto.WebRTCMessage) bool {
	switch message.Type {
	case "offer":
		return validSDP(message.SDP, "offer")
	case "answer":
		return validSDP(message.SDP, "answer")
	case "candidate":
		return validCandidate(message.Candidate)
	case "quality":
		return message.Quality >= 1 && message.Quality <= 10
	case "settings":
		return message.Quality >= 1 && message.Quality <= 10 &&
			message.FPS >= proto.MinWebRTCFPS && message.FPS <= proto.MaxWebRTCFPS &&
			message.Scale >= proto.MinWebRTCScale && message.Scale <= proto.MaxWebRTCScale
	case "close":
		return true
	default:
		return false
	}
}

func validAgentWebRTCMessage(message proto.WebRTCMessage) bool {
	switch message.Type {
	case "hello":
		if message.Capabilities == nil || message.Capabilities.Protocol != proto.WebRTCProtocolVersion {
			return false
		}
		if len(message.Capabilities.VideoCodecs) > 8 {
			return false
		}
		for _, codec := range message.Capabilities.VideoCodecs {
			if codec == "" || len(codec) > 16 {
				return false
			}
		}
		return true
	case "answer":
		return validSDP(message.SDP, "answer")
	case "candidate":
		return validCandidate(message.Candidate)
	default:
		return false
	}
}

func validSDP(raw, kind string) bool {
	if raw == "" || len(raw) > webrtcMaxSDPBytes || bytes.IndexByte([]byte(raw), 0) >= 0 {
		return false
	}
	parsed := &sdp.SessionDescription{}
	if err := parsed.Unmarshal([]byte(raw)); err != nil {
		return false
	}
	if parsed.Origin.Username == "" {
		return false
	}
	hasVideo := false
	for _, media := range parsed.MediaDescriptions {
		if media.MediaName.Media == "video" {
			hasVideo = true
			break
		}
	}
	_ = kind
	return hasVideo
}

func validCandidate(raw string) bool {
	if raw == "" || len(raw) > webrtcMaxCandidate {
		return false
	}
	var candidate struct {
		Candidate     string  `json:"candidate"`
		SDPMid        *string `json:"sdpMid"`
		SDPMLineIndex *uint16 `json:"sdpMLineIndex"`
	}
	if err := json.Unmarshal([]byte(raw), &candidate); err != nil {
		return false
	}
	if candidate.Candidate == "" || len(candidate.Candidate) > 1024 || !strings.HasPrefix(candidate.Candidate, "candidate:") {
		return false
	}
	if strings.ContainsAny(candidate.Candidate, "\r\n\x00") {
		return false
	}
	fields := strings.Fields(candidate.Candidate)
	if len(fields) < 8 || fields[6] != "typ" {
		return false
	}
	return true
}

// forwardWebRTCMessage relays an agent-originated error message to the browser.
func forwardWebRTCMessage(message proto.WebRTCMessage) bool {
	return message.Type == "error" && len(message.Error) > 0 && len(message.Error) <= webrtcMaxErrorBytes
}

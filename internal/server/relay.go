package server

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

var websocketOptions = &websocket.AcceptOptions{
	// Framebuffer data is already encoded by VNC; proxy compression adds CPU and
	// latency without reducing useful traffic.
	CompressionMode: websocket.CompressionDisabled,
}

func serverYamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 30 * time.Second
	return cfg
}

// handleAgent accepts the single outbound connection from a device and serves
// a yamux session over it.
func (s *Server) handleAgent(w http.ResponseWriter, r *http.Request) {
	deviceID := r.Header.Get("X-Device-Id")
	secret := r.Header.Get("X-Device-Secret")
	if deviceID == "" || secret == "" {
		writeError(w, http.StatusUnauthorized, "missing device credentials")
		return
	}
	stored, err := s.store.DeviceSecret(r.Context(), deviceID)
	if err != nil || subtle.ConstantTimeCompare([]byte(stored), []byte(sha256Hex(secret))) != 1 {
		writeError(w, http.StatusUnauthorized, "invalid device credentials")
		return
	}

	c, err := websocket.Accept(w, r, websocketOptions)
	if err != nil {
		return
	}
	c.SetReadLimit(-1)
	conn := websocket.NetConn(r.Context(), c, websocket.MessageBinary)

	sess, err := yamux.Server(conn, serverYamuxConfig())
	if err != nil {
		c.Close(websocket.StatusInternalError, "mux")
		return
	}
	s.hub.Put(deviceID, sess)
	_ = s.store.TouchDevice(r.Context(), deviceID)
	log.Printf("device online: %s", deviceID)

	<-sess.CloseChan()
	s.hub.Remove(deviceID, sess)
	_ = s.store.TouchDevice(r.Context(), deviceID)
	log.Printf("device offline: %s", deviceID)
}

// authorizeDevice loads the device, checks RBAC and presence. On failure it
// writes the HTTP error and returns ok=false.
func (s *Server) authorizeDevice(w http.ResponseWriter, r *http.Request, deviceID string) (User, Device, *yamux.Session, bool) {
	u, _ := userFrom(r.Context())
	device, err := s.store.DeviceByID(r.Context(), deviceID)
	if err != nil {
		writeError(w, http.StatusNotFound, "device not found")
		return User{}, Device{}, nil, false
	}
	allowed, err := s.store.CanAccess(r.Context(), u, device)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db error")
		return User{}, Device{}, nil, false
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "no access to this device")
		return User{}, Device{}, nil, false
	}
	sess, online := s.hub.Get(deviceID)
	if !online {
		writeError(w, http.StatusServiceUnavailable, "device offline")
		return User{}, Device{}, nil, false
	}
	return u, device, sess, true
}

func openStream(sess *yamux.Session, kind string) (net.Conn, error) {
	return openStreamHeader(sess, proto.Header{Kind: kind})
}

func openStreamHeader(sess *yamux.Session, h proto.Header) (net.Conn, error) {
	stream, err := sess.OpenStream()
	if err != nil {
		return nil, err
	}
	header, _ := json.Marshal(h)
	if _, err := stream.Write(append(header, '\n')); err != nil {
		stream.Close()
		return nil, err
	}
	return stream, nil
}

// handleStream bridges a browser websocket to a device stream. Authz is checked
// here on every stream open, not just at login.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	deviceID := r.PathValue("id")
	kind := r.PathValue("kind")
	if kind != "vnc" && kind != "ssh" {
		writeError(w, http.StatusBadRequest, "unknown stream kind")
		return
	}
	u, _, sess, ok := s.authorizeDevice(w, r, deviceID)
	if !ok {
		return
	}

	c, err := websocket.Accept(w, r, websocketOptions)
	if err != nil {
		return
	}
	c.SetReadLimit(-1)
	header := proto.Header{Kind: kind}
	if kind == "ssh" {
		cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
		rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
		cols, rows = proto.NormalizeTerminalSize(cols, rows)
		header = proto.Header{Kind: kind, SessionID: randHex(8), Cols: cols, Rows: rows}
	}
	stream, err := openStreamHeader(sess, header)
	if err != nil {
		c.Close(websocket.StatusInternalError, "open stream")
		return
	}
	defer stream.Close()
	s.store.Audit(r.Context(), u.ID, deviceID, "open:"+kind)

	if kind == "ssh" {
		pipeTerminal(r.Context(), c, stream, sess, header.SessionID)
		return
	}

	conn := websocket.NetConn(r.Context(), c, websocket.MessageBinary)
	go func() {
		_, _ = io.Copy(stream, conn)
		stream.Close()
	}()
	_, _ = io.Copy(conn, stream)
}

// parseTerminalResize recognizes resize controls sent by the web terminal as a
// binary JSON frame. Keyboard input uses text frames, so it is never ambiguous.
func parseTerminalResize(typ websocket.MessageType, data []byte) (int, int, bool) {
	if typ != websocket.MessageBinary || len(data) > 128 {
		return 0, 0, false
	}
	var msg struct {
		Type string `json:"type"`
		Cols int    `json:"cols"`
		Rows int    `json:"rows"`
	}
	if err := json.Unmarshal(data, &msg); err != nil || msg.Type != "resize" {
		return 0, 0, false
	}
	cols, rows := proto.NormalizeTerminalSize(msg.Cols, msg.Rows)
	return cols, rows, true
}

func sendTerminalResize(sess *yamux.Session, sessionID string, cols, rows int) {
	if sess == nil || sessionID == "" {
		return
	}
	stream, err := openStreamHeader(sess, proto.Header{
		Kind:      "resize",
		SessionID: sessionID,
		Cols:      cols,
		Rows:      rows,
	})
	if err == nil {
		_ = stream.Close()
	}
}

// pipeTerminal copies raw terminal bytes both ways. Input may arrive as text or
// binary frames; binary JSON resize controls are routed separately to the PTY.
func pipeTerminal(ctx context.Context, c *websocket.Conn, stream net.Conn, sess *yamux.Session, sessionID string) {
	// Keep idle terminal WebSockets alive through proxies with short idle
	// timeouts (Cloudflare drops idle WebSockets after ~100s).
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := c.Ping(pingCtx)
				cancel()
				if err != nil {
					_ = c.CloseNow()
					stream.Close()
					return
				}
			}
		}
	}()
	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := stream.Read(buf)
			if err != nil {
				c.Close(websocket.StatusNormalClosure, "")
				return
			}
			if err := c.Write(ctx, websocket.MessageBinary, buf[:n]); err != nil {
				stream.Close()
				return
			}
		}
	}()
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			break
		}
		if cols, rows, ok := parseTerminalResize(typ, data); ok {
			sendTerminalResize(sess, sessionID, cols, rows)
			continue
		}
		if _, err := stream.Write(data); err != nil {
			break
		}
	}
}

func (s *Server) handleLatency(w http.ResponseWriter, r *http.Request) {
	_, _, sess, ok := s.authorizeDevice(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	started := time.Now()
	if _, err := sess.Ping(); err != nil {
		writeError(w, http.StatusServiceUnavailable, "device offline")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"server_agent_ms": time.Since(started).Milliseconds()})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	_, _, sess, ok := s.authorizeDevice(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	stream, err := openStream(sess, "metrics")
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "device offline")
		return
	}
	defer stream.Close()
	var m proto.Metrics
	if err := fsReadJSON(bufio.NewReader(stream), &m); err != nil {
		writeError(w, http.StatusBadGateway, "device error")
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// --- file API ---------------------------------------------------------------

func fsRequest(stream net.Conn, req proto.FSRequest) error {
	b, _ := json.Marshal(req)
	_, err := stream.Write(append(b, '\n'))
	return err
}

func fsReadJSON[T any](br *bufio.Reader, dst *T) error {
	line, err := br.ReadBytes('\n')
	if err != nil {
		return err
	}
	return json.Unmarshal(line, dst)
}

func (s *Server) fsStream(w http.ResponseWriter, r *http.Request) (net.Conn, bool) {
	_, device, sess, ok := s.authorizeDevice(w, r, r.PathValue("id"))
	if !ok {
		return nil, false
	}
	stream, err := openStream(sess, "files")
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "device offline")
		return nil, false
	}
	u, _ := userFrom(r.Context())
	s.store.Audit(r.Context(), u.ID, device.ID, "files:"+r.URL.Path)
	return stream, true
}

func (s *Server) handleFSList(w http.ResponseWriter, r *http.Request) {
	stream, ok := s.fsStream(w, r)
	if !ok {
		return
	}
	defer stream.Close()
	if err := fsRequest(stream, proto.FSRequest{Op: "list", Path: r.URL.Query().Get("path")}); err != nil {
		writeError(w, http.StatusBadGateway, "device error")
		return
	}
	var res proto.FSList
	if err := fsReadJSON(bufio.NewReader(stream), &res); err != nil {
		writeError(w, http.StatusBadGateway, "device error")
		return
	}
	if res.Error != "" {
		writeError(w, http.StatusBadRequest, res.Error)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleFSDownload(w http.ResponseWriter, r *http.Request) {
	stream, ok := s.fsStream(w, r)
	if !ok {
		return
	}
	defer stream.Close()
	if err := fsRequest(stream, proto.FSRequest{Op: "download", Path: r.URL.Query().Get("path")}); err != nil {
		writeError(w, http.StatusBadGateway, "device error")
		return
	}
	br := bufio.NewReader(stream)
	var res proto.FSFile
	if err := fsReadJSON(br, &res); err != nil {
		writeError(w, http.StatusBadGateway, "device error")
		return
	}
	if res.Error != "" {
		writeError(w, http.StatusBadRequest, res.Error)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", res.Name))
	w.Header().Set("Content-Length", strconv.FormatInt(res.Size, 10))
	_, _ = io.CopyN(w, br, res.Size)
}

func (s *Server) handleFSUpload(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength < 0 {
		writeError(w, http.StatusLengthRequired, "content-length required")
		return
	}
	if limit := s.cfg.MaxUploadMB << 20; s.cfg.MaxUploadMB > 0 && r.ContentLength > limit {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("upload exceeds the %d MB limit", s.cfg.MaxUploadMB))
		return
	}
	stream, ok := s.fsStream(w, r)
	if !ok {
		return
	}
	defer stream.Close()
	path := r.URL.Query().Get("path")
	if err := fsRequest(stream, proto.FSRequest{Op: "upload", Path: path, Size: r.ContentLength}); err != nil {
		writeError(w, http.StatusBadGateway, "device error")
		return
	}
	if _, err := io.CopyN(stream, r.Body, r.ContentLength); err != nil {
		writeError(w, http.StatusBadRequest, "upload interrupted")
		return
	}
	var res proto.FSResult
	if err := fsReadJSON(bufio.NewReader(stream), &res); err != nil || !res.OK {
		msg := res.Error
		if msg == "" {
			msg = "device error"
		}
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true})
}

func (s *Server) handleFSMkdir(w http.ResponseWriter, r *http.Request) {
	s.fsSimple(w, r, "mkdir")
}

func (s *Server) handleFSDelete(w http.ResponseWriter, r *http.Request) {
	s.fsSimple(w, r, "delete")
}

func (s *Server) clipboardRequest(w http.ResponseWriter, r *http.Request, req proto.ClipboardRequest) (proto.ClipboardResult, bool) {
	var res proto.ClipboardResult
	_, _, sess, ok := s.authorizeDevice(w, r, r.PathValue("id"))
	if !ok {
		return res, false
	}
	stream, err := openStream(sess, "clipboard")
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "device offline")
		return res, false
	}
	defer stream.Close()
	body, _ := json.Marshal(req)
	if _, err := stream.Write(append(body, '\n')); err != nil {
		writeError(w, http.StatusBadGateway, "clipboard request failed")
		return res, false
	}
	if err := fsReadJSON(bufio.NewReader(stream), &res); err != nil {
		writeError(w, http.StatusBadGateway, "clipboard unavailable (update agent)")
		return res, false
	}
	if res.Error != "" {
		writeError(w, http.StatusBadGateway, res.Error)
		return res, false
	}
	return res, true
}

func (s *Server) ensureLimiters() {
	s.limitOnce.Do(func() {
		if s.webrtcRate == nil {
			s.webrtcRate = newRateLimiter(webrtcTicketRate, webrtcTicketBurst)
		}
		if s.clipRate == nil {
			s.clipRate = newRateLimiter(10, 20)
		}
		if s.serviceRate == nil {
			s.serviceRate = newRateLimiter(10.0/60.0, 10)
		}
		if s.dockerRate == nil {
			s.dockerRate = newRateLimiter(20.0/60.0, 10)
		}
		if s.processRate == nil {
			s.processRate = newRateLimiter(10.0/60.0, 10)
		}
	})
}

func (s *Server) allowClipboard(r *http.Request, deviceID string) bool {
	s.ensureLimiters()
	u, _ := userFrom(r.Context())
	return s.clipRate.allow("clip:" + u.ID + ":" + deviceID)
}

func (s *Server) handleClipboardGet(w http.ResponseWriter, r *http.Request) {
	if !s.allowClipboard(r, r.PathValue("id")) {
		writeError(w, http.StatusTooManyRequests, "clipboard rate limit exceeded")
		return
	}
	res, ok := s.clipboardRequest(w, r, proto.ClipboardRequest{Op: "get"})
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"text": res.Text})
}

func (s *Server) handleClipboardSet(w http.ResponseWriter, r *http.Request) {
	if !s.allowClipboard(r, r.PathValue("id")) {
		writeError(w, http.StatusTooManyRequests, "clipboard rate limit exceeded")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, proto.ClipboardLimit+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid clipboard body")
		return
	}
	if len(body) > proto.ClipboardLimit {
		writeError(w, http.StatusRequestEntityTooLarge, "clipboard text too large")
		return
	}
	if _, ok := s.clipboardRequest(w, r, proto.ClipboardRequest{Op: "set", Text: string(body)}); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) fsSimple(w http.ResponseWriter, r *http.Request, op string) {
	stream, ok := s.fsStream(w, r)
	if !ok {
		return
	}
	defer stream.Close()
	if err := fsRequest(stream, proto.FSRequest{Op: op, Path: r.URL.Query().Get("path")}); err != nil {
		writeError(w, http.StatusBadGateway, "device error")
		return
	}
	var res proto.FSResult
	if err := fsReadJSON(bufio.NewReader(stream), &res); err != nil || !res.OK {
		msg := res.Error
		if msg == "" {
			msg = "device error"
		}
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

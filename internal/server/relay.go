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
	stream, err := sess.OpenStream()
	if err != nil {
		return nil, err
	}
	header, _ := json.Marshal(proto.Header{Kind: kind})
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
	stream, err := openStream(sess, kind)
	if err != nil {
		c.Close(websocket.StatusInternalError, "open stream")
		return
	}
	defer stream.Close()
	s.store.Audit(r.Context(), u.ID, deviceID, "open:"+kind)

	if kind == "ssh" {
		pipeTerminal(r.Context(), c, stream)
		return
	}

	conn := websocket.NetConn(r.Context(), c, websocket.MessageBinary)
	go func() {
		_, _ = io.Copy(stream, conn)
		stream.Close()
	}()
	_, _ = io.Copy(conn, stream)
}

// pipeTerminal copies raw terminal bytes both ways. Input may arrive as text or
// binary frames; both are forwarded verbatim to the device PTY.
func pipeTerminal(ctx context.Context, c *websocket.Conn, stream net.Conn) {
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
		_, data, err := c.Read(ctx)
		if err != nil {
			break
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

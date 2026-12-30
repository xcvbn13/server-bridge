package agent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/user"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

const webrtcMessageLimit = 64 << 10

type webRTCWriter struct {
	mu     sync.Mutex
	stream net.Conn
}

func (w *webRTCWriter) send(message proto.WebRTCMessage) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err = w.stream.Write(append(data, '\n'))
	return err
}

type webRTCSettings struct {
	Quality int
	FPS     int
	Scale   int
}

const defaultWebRTCFPS = 60
const minBacklogWebRTCFPS = 24

func defaultWebRTCSettings() webRTCSettings {
	return webRTCSettings{Quality: 9, FPS: defaultWebRTCFPS, Scale: 100}
}

func normalizeWebRTCSettings(s webRTCSettings) webRTCSettings {
	if s.Quality < 1 {
		s.Quality = 1
	}
	if s.Quality > 10 {
		s.Quality = 10
	}
	if s.FPS < proto.MinWebRTCFPS {
		s.FPS = defaultWebRTCFPS
	}
	if s.FPS > proto.MaxWebRTCFPS {
		s.FPS = proto.MaxWebRTCFPS
	}
	if s.Scale < proto.MinWebRTCScale {
		s.Scale = 100
	}
	if s.Scale > proto.MaxWebRTCScale {
		s.Scale = proto.MaxWebRTCScale
	}
	return s
}

// rtpContinuity keeps sequence numbers and timestamps monotonic across capture
// restarts, since each encoder process starts its own RTP timelines.
type rtpContinuity struct {
	mu      sync.Mutex
	seq     uint16
	haveSeq bool
	lastTS  uint32
	haveTS  bool
}

type captureController struct {
	mu         sync.Mutex
	track      *webrtc.TrackLocalStaticRTP
	mode       string
	codec      string
	notify     func(string)
	settings   webRTCSettings
	quality    int
	fpsCap     int
	generation uint64
	proc       *captureProcess
	state      *rtpContinuity
	wayland    bool
	damageOnly bool
	stopped    bool
	ready      bool
}

var activeCaptureMu sync.Mutex
var activeCaptureController *captureController

func claimActiveCapture(c *captureController) *captureController {
	activeCaptureMu.Lock()
	defer activeCaptureMu.Unlock()
	prev := activeCaptureController
	activeCaptureController = c
	return prev
}

func releaseActiveCapture(c *captureController) {
	activeCaptureMu.Lock()
	if activeCaptureController == c {
		activeCaptureController = nil
	}
	activeCaptureMu.Unlock()
}

func isWaylandMode(mode string) bool {
	return mode == "wayland" || (mode == "auto" || mode == "") && discoverWaylandEnv() != nil
}

func newCaptureController(track *webrtc.TrackLocalStaticRTP, mode string, settings webRTCSettings, codec string, notify func(string)) *captureController {
	return &captureController{track: track, mode: mode, codec: codec, notify: notify, settings: normalizeWebRTCSettings(settings), state: &rtpContinuity{}, wayland: isWaylandMode(mode)}
}

func (c *captureController) start() error {
	if prev := claimActiveCapture(c); prev != nil && prev != c {
		log.Printf("webrtc capture: stopping previous capture session")
		prev.stop()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.quality = c.settings.Quality
	c.ready = true
	return c.restartLocked()
}

func (c *captureController) restartLocked() error {
	if c.stopped {
		return nil
	}
	if c.proc != nil {
		_ = c.proc.Kill()
		c.proc = nil
	}
	settings := c.settings
	settings.Quality = c.quality
	if c.fpsCap > 0 && c.fpsCap < settings.FPS {
		settings.FPS = c.fpsCap
	}
	var firstFrame func()
	if c.wayland && !c.damageOnly {
		firstFrame = c.enableDamageOnly
	}
	c.generation++
	gen := c.generation
	proc, err := startWebRTCCapture(c.track, c.mode, settings, c.codec, c.state, c.damageOnly, firstFrame, c.notify, func() {
		go c.adaptBacklog(gen)
	})
	if err != nil {
		return err
	}
	c.proc = proc
	return nil
}

// adaptBacklog lowers the capture FPS in steps when RTP timestamps show the
// encoder falling behind wall-clock time. This bounds latency without
// permanently removing the requested FPS option.
func (c *captureController) adaptBacklog(gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || !c.ready || gen != c.generation {
		return
	}
	base := c.settings.FPS
	cap := c.fpsCap
	if cap <= 0 || cap > base {
		cap = base
	}
	next := cap * 2 / 3
	if next < minBacklogWebRTCFPS {
		next = minBacklogWebRTCFPS
	}
	if next >= cap {
		return
	}
	c.fpsCap = next
	log.Printf("webrtc capture: encoder backlog, lowering capture fps to %d", next)
	if err := c.restartLocked(); err != nil {
		log.Printf("webrtc capture fps cap: %v", err)
	}
}

func (c *captureController) enableDamageOnly() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped || c.damageOnly {
		return
	}
	c.damageOnly = true
	if err := c.restartLocked(); err != nil {
		log.Printf("webrtc capture damage mode: %v", err)
		if c.notify != nil {
			c.notify("webrtc capture: " + err.Error())
		}
	}
}

func (c *captureController) request(settings webRTCSettings) error {
	settings = normalizeWebRTCSettings(settings)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return nil
	}
	if c.proc != nil && c.settings == settings {
		return nil
	}
	c.settings = settings
	c.quality = settings.Quality
	c.fpsCap = 0
	if !c.ready {
		return nil
	}
	return c.restartLocked()
}

func (c *captureController) restart() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.restartLocked()
}

func (c *captureController) adapt(quality int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return nil
	}
	if quality < 2 {
		quality = 2
	}
	if quality > c.settings.Quality {
		quality = c.settings.Quality
	}
	if quality == c.quality {
		return nil
	}
	c.quality = quality
	if !c.ready {
		return nil
	}
	return c.restartLocked()
}

func (c *captureController) currentQuality() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.quality
}

func (c *captureController) requestedQuality() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.settings.Quality
}

func (c *captureController) stop() {
	c.mu.Lock()
	c.stopped = true
	proc := c.proc
	c.proc = nil
	c.mu.Unlock()
	releaseActiveCapture(c)
	if proc != nil {
		_ = proc.Kill()
	}
}

type eventLimiter struct {
	mu    sync.Mutex
	start time.Time
	count int
	limit int
}

func newEventLimiter(limit int) *eventLimiter {
	return &eventLimiter{limit: limit}
}

func (l *eventLimiter) allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.start.IsZero() || now.Sub(l.start) >= time.Second {
		l.start = now
		l.count = 0
	}
	if l.count >= l.limit {
		return false
	}
	l.count++
	return true
}

func webRTCCapabilities() *proto.WebRTCCapabilities {
	return &proto.WebRTCCapabilities{
		Protocol:       proto.WebRTCProtocolVersion,
		VideoCodecs:    []string{"h264", "vp9", "vp8"},
		DataChannels:   true,
		UnreliableMove: true,
		Clipboard:      true,
		ClipboardGet:   true,
		IceRestart:     true,
		Stats:          true,
		Quality:        true,
		FPS:            true,
		Scale:          true,
	}
}

func runWebRTC(stream net.Conn, br *bufio.Reader, captureMode, streamSessionID string) {
	writer := &webRTCWriter{stream: stream}
	sessionID := streamSessionID
	desired := defaultWebRTCSettings()
	var pc *webrtc.PeerConnection
	var video *webrtc.TrackLocalStaticRTP
	var sender *webrtc.RTPSender
	var ctrl *captureController
	var pending []webrtc.ICECandidateInit
	var iceServers []proto.ICEServer
	forceTurn := false
	sessionReady := false
	remoteReady := false
	captureStarted := false
	codec := "vp8"
	var settingsTimer *time.Timer
	var connected chan struct{}
	runDone := make(chan struct{})
	defer func() {
		close(runDone)
		if settingsTimer != nil {
			settingsTimer.Stop()
		}
		desktopInput.ReleaseAll()
		if ctrl != nil {
			ctrl.stop()
		}
		if pc != nil {
			_ = pc.Close()
		}
	}()

	notify := func(reason string) {
		_ = writer.send(proto.WebRTCMessage{Type: "error", Error: reason})
	}
	scheduleSettings := func(settings webRTCSettings) {
		if ctrl == nil {
			return
		}
		if settingsTimer != nil {
			settingsTimer.Stop()
		}
		// Slider changes arrive in bursts; restart once after settling.
		settingsTimer = time.AfterFunc(350*time.Millisecond, func() {
			if err := ctrl.request(settings); err != nil {
				log.Printf("webrtc capture settings: %v", err)
				notify("webrtc capture settings: " + err.Error())
			}
		})
	}

	for {
		message, err := readWebRTCLine(br)
		if err != nil {
			return
		}
		if message.SessionID != "" && sessionID != "" && message.SessionID != sessionID {
			continue
		}
		switch message.Type {
		case "session":
			if message.SessionID != "" {
				sessionID = message.SessionID
			}
			if message.Protocol >= proto.WebRTCProtocolVersion {
				iceServers = message.ICEServers
				forceTurn = message.ForceTurn
			}
			if !sessionReady {
				sessionReady = true
				if err := writer.send(proto.WebRTCMessage{
					Type:         "hello",
					SessionID:    sessionID,
					Protocol:     proto.WebRTCProtocolVersion,
					Capabilities: webRTCCapabilities(),
				}); err != nil {
					return
				}
			}
		case "offer":
			if pc == nil {
				codec = codecFromOffer(message.SDP)
				pc, video, sender, err = newWebRTCPeer(writer, codec, iceServers, forceTurn)
				if err != nil {
					log.Printf("webrtc peer: %v", err)
					_ = writer.send(proto.WebRTCMessage{Type: "error", Error: "webrtc peer: " + err.Error()})
					return
				}
				connected = make(chan struct{})
				var once sync.Once
				pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
					if state == webrtc.PeerConnectionStateConnected {
						once.Do(func() { close(connected) })
					}
				})
			}
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: message.SDP}); err != nil {
				log.Printf("webrtc offer: %v", err)
				_ = writer.send(proto.WebRTCMessage{Type: "error", Error: "webrtc offer: " + err.Error()})
				return
			}
			remoteReady = true
			for _, candidate := range pending {
				_ = pc.AddICECandidate(candidate)
			}
			pending = nil
			answer, err := pc.CreateAnswer(nil)
			if err != nil {
				log.Printf("webrtc answer: %v", err)
				_ = writer.send(proto.WebRTCMessage{Type: "error", Error: "webrtc answer: " + err.Error()})
				return
			}
			if err := pc.SetLocalDescription(answer); err != nil {
				log.Printf("webrtc local description: %v", err)
				_ = writer.send(proto.WebRTCMessage{Type: "error", Error: "webrtc local description: " + err.Error()})
				return
			}
			if err := writer.send(proto.WebRTCMessage{Type: "answer", SessionID: sessionID, SDP: answer.SDP}); err != nil {
				return
			}
			if !captureStarted {
				ctrl = newCaptureController(video, captureMode, desired, codec, notify)
				captureStarted = true
				go func() {
					select {
					case <-connected:
					case <-runDone:
						return
					}
					if err := ctrl.start(); err != nil {
						log.Printf("webrtc capture: %v", err)
						notify("webrtc capture: " + err.Error())
						return
					}
					go monitorSenderFeedback(sender, ctrl, runDone)
					go watchCaptureResize(ctrl, captureMode, runDone)
				}()
			}
		case "candidate":
			var candidate webrtc.ICECandidateInit
			if err := json.Unmarshal([]byte(message.Candidate), &candidate); err != nil {
				continue
			}
			if pc == nil || !remoteReady {
				if len(pending) < 128 {
					pending = append(pending, candidate)
				}
			} else {
				_ = pc.AddICECandidate(candidate)
			}
		case "quality":
			q := message.Quality
			if q < 1 {
				q = 1
			}
			if q > 10 {
				q = 10
			}
			desired.Quality = q
			scheduleSettings(desired)
		case "settings":
			if message.FPS == 0 {
				message.FPS = desired.FPS
			}
			if message.Scale == 0 {
				message.Scale = desired.Scale
			}
			desired = normalizeWebRTCSettings(webRTCSettings{Quality: message.Quality, FPS: message.FPS, Scale: message.Scale})
			scheduleSettings(desired)
		case "close":
			return
		}
	}
}

func codecFromOffer(sdp string) string {
	upper := strings.ToUpper(sdp)
	switch {
	case strings.Contains(upper, "H264/90000"):
		return "h264"
	case strings.Contains(upper, "VP8/90000"):
		return "vp8"
	case strings.Contains(upper, "VP9/90000"):
		return "vp9"
	default:
		return "vp8"
	}
}

func pionICEServers(list []proto.ICEServer) []webrtc.ICEServer {
	out := make([]webrtc.ICEServer, 0, len(list))
	for _, server := range list {
		if len(server.URLs) == 0 {
			continue
		}
		out = append(out, webrtc.ICEServer{URLs: server.URLs, Username: server.Username, Credential: server.Credential})
	}
	return out
}

func newWebRTCPeer(writer *webRTCWriter, codec string, iceServers []proto.ICEServer, forceTurn bool) (*webrtc.PeerConnection, *webrtc.TrackLocalStaticRTP, *webrtc.RTPSender, error) {
	config := webrtc.Configuration{ICEServers: pionICEServers(iceServers)}
	if forceTurn {
		config.ICETransportPolicy = webrtc.ICETransportPolicyRelay
	}
	capability := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}
	payloadType := webrtc.PayloadType(96)
	switch codec {
	case "h264":
		capability = webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
		}
		payloadType = 102
	case "vp9":
		capability = webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeVP9,
			ClockRate:   90000,
			SDPFmtpLine: "profile-id=0",
		}
		payloadType = 98
	}
	capability.RTCPFeedback = []webrtc.RTCPFeedback{
		{Type: "goog-remb"},
		{Type: "ccm", Parameter: "fir"},
		{Type: "nack"},
		{Type: "nack", Parameter: "pli"},
		{Type: "transport-cc"},
	}
	engine := &webrtc.MediaEngine{}
	if err := engine.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: capability,
		PayloadType:        payloadType,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, nil, nil, err
	}
	if err := engine.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeRTX,
			ClockRate:   90000,
			SDPFmtpLine: fmt.Sprintf("apt=%d", payloadType),
		},
		PayloadType: payloadType + 1,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, nil, nil, err
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(engine))
	pc, err := api.NewPeerConnection(config)
	if err != nil {
		return nil, nil, nil, err
	}
	track, err := webrtc.NewTrackLocalStaticRTP(capability, "video", "server-bridge")
	if err != nil {
		_ = pc.Close()
		return nil, nil, nil, err
	}
	sender, err := pc.AddTrack(track)
	if err != nil {
		_ = pc.Close()
		return nil, nil, nil, err
	}
	pc.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		if candidate == nil {
			return
		}
		data, err := json.Marshal(candidate.ToJSON())
		if err == nil {
			_ = writer.send(proto.WebRTCMessage{Type: "candidate", Candidate: string(data)})
		}
	})
	pc.OnDataChannel(func(channel *webrtc.DataChannel) {
		label := channel.Label()
		limit := 120
		if label == "pointer" {
			limit = 240
		}
		limiter := newEventLimiter(limit)
		channel.OnClose(func() {
			desktopInput.ReleaseAll()
		})
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			if !limiter.allow() {
				return
			}
			var err error
			if label == "pointer" {
				err = handleWebRTCPointer(channel, message.Data)
			} else {
				err = handleWebRTCInput(channel, message.Data)
			}
			if err != nil {
				log.Printf("webrtc input: %v", err)
				if errors.Is(err, errInputBackend) {
					data, _ := json.Marshal(map[string]string{"type": "error", "error": err.Error()})
					_ = channel.SendText(string(data))
				}
			}
		})
	})
	go desktopInput.warm()
	return pc, track, sender, nil
}

func monitorSenderFeedback(sender *webrtc.RTPSender, ctrl *captureController, done <-chan struct{}) {
	if sender == nil {
		return
	}
	lastDrop := time.Now()
	lastRaise := time.Now()
	lossSamples, cleanSamples := 0, 0
	for {
		select {
		case <-done:
			return
		default:
		}
		packets, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		sampleLoss, sampleClean := false, false
		for _, packet := range packets {
			switch p := packet.(type) {
			case *rtcp.ReceiverReport:
				for _, report := range p.Reports {
					loss := float64(report.FractionLost) / 256.0
					if loss > 0.05 {
						sampleLoss = true
					} else if loss < 0.01 {
						sampleClean = true
					}
				}
			}
		}
		if sampleLoss {
			lossSamples++
			cleanSamples = 0
		} else if sampleClean {
			cleanSamples++
			lossSamples = 0
		}
		now := time.Now()
		if lossSamples >= 2 && now.Sub(lastDrop) > 2*time.Second {
			q := ctrl.currentQuality()
			if q > 2 {
				if err := ctrl.adapt(q - 1); err == nil {
					lastDrop = now
				}
			}
			lossSamples = 0
		}
		if cleanSamples >= 3 && now.Sub(lastRaise) > 8*time.Second {
			q := ctrl.currentQuality()
			if q < ctrl.requestedQuality() {
				if err := ctrl.adapt(q + 1); err == nil {
					lastRaise = now
				}
			}
			cleanSamples = 0
		}
	}
}

func currentDesktopSize(captureMode string) string {
	if captureMode == "wayland" {
		return ""
	}
	if captureMode == "auto" || captureMode == "" {
		if discoverWaylandEnv() != nil {
			return ""
		}
	}
	display, auth := discoverX11()
	if display == "" {
		return ""
	}
	return x11Size(x11Env(display, auth))
}

func watchCaptureResize(ctrl *captureController, captureMode string, done <-chan struct{}) {
	last := currentDesktopSize(captureMode)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			size := currentDesktopSize(captureMode)
			if size == "" {
				continue
			}
			if last == "" {
				last = size
				continue
			}
			if size != last {
				last = size
				if err := ctrl.restart(); err != nil {
					log.Printf("webrtc capture resize restart: %v", err)
				}
			}
		}
	}
}

func startWebRTCCapture(track *webrtc.TrackLocalStaticRTP, captureMode string, settings webRTCSettings, codec string, state *rtpContinuity, damageOnly bool, onFirstFrame func(), notify func(string), onBacklog func()) (*captureProcess, error) {
	settings = normalizeWebRTCSettings(settings)
	switch captureMode {
	case "none":
		return nil, fmt.Errorf("video capture is disabled")
	case "wayland":
		return startWaylandCapture(track, settings, codec, state, damageOnly, onFirstFrame, notify, onBacklog)
	case "auto", "":
		if discoverWaylandEnv() != nil {
			return startWaylandCapture(track, settings, codec, state, damageOnly, onFirstFrame, notify, onBacklog)
		}
		return startX11Capture(track, settings, codec, state, onFirstFrame, notify, onBacklog)
	default:
		return startX11Capture(track, settings, codec, state, onFirstFrame, notify, onBacklog)
	}
}

func scaleFilter(scale int) string {
	return fmt.Sprintf("scale=trunc(iw*%d/100/2)*2:-2", scale)
}

func waylandFilter(settings webRTCSettings) string {
	filters := make([]string, 0, 2)
	if settings.Scale < 100 {
		filters = append(filters, scaleFilter(settings.Scale))
	}
	return strings.Join(append(filters, "fps="+strconv.Itoa(settings.FPS)), ",")
}

func encoderArgs(quality int, codec string) []string {
	settings := defaultWebRTCSettings()
	settings.Quality = quality
	return encoderArgsWith(settings, codec)
}

func encoderArgsWith(settings webRTCSettings, codec string) []string {
	settings = normalizeWebRTCSettings(settings)
	bitrateKbps, crf := webRTCQuality(settings.Quality, codec)
	rate := strconv.Itoa(bitrateKbps) + "k"
	gop := strconv.Itoa(settings.FPS * 2)
	if codec == "vp8" {
		return []string{
			"-c:v", "libvpx",
			"-deadline", "realtime",
			"-cpu-used", "4",
			"-b:v", rate,
			"-crf", strconv.Itoa(crf),
			"-g", gop,
		}
	}
	if codec == "vp9" {
		return []string{
			"-c:v", "libvpx-vp9",
			"-deadline", "realtime",
			"-cpu-used", "4",
			"-b:v", rate,
			"-crf", strconv.Itoa(crf),
			"-g", gop,
			"-strict", "experimental",
		}
	}
	return []string{
		"-c:v", "libx264",
		"-preset", "ultrafast",
		"-threads", "2",
		"-tune", "zerolatency",
		"-profile:v", "baseline",
		"-pix_fmt", "yuv420p",
		"-crf", strconv.Itoa(crf),
		"-maxrate", rate,
		"-bufsize", rate,
		"-g", gop,
		"-x264-params", "repeat-headers=1",
	}
}

func wfRecorderArgs(quality int, codec string, port int) []string {
	settings := defaultWebRTCSettings()
	settings.Quality = quality
	return wfRecorderArgsWith(settings, codec, port)
}

func wfRecorderArgsWith(settings webRTCSettings, codec string, port int) []string {
	return wfRecorderArgsMode(settings, codec, port, false)
}

func wfRecorderArgsMode(settings webRTCSettings, codec string, port int, damageOnly bool) []string {
	settings = normalizeWebRTCSettings(settings)
	bitrateKbps, crf := webRTCQuality(settings.Quality, codec)
	rate := strconv.Itoa(bitrateKbps) + "k"
	gop := strconv.Itoa(settings.FPS * 2)
	args := []string{"-t"}
	if !damageOnly {
		args = append(args, "-D")
	}
	// Without an fps filter, wf-recorder on Pi Wayland intermittently emits
	// frames with black/corrupted regions. Keep the same scale rules as X11 so
	// Wayland matches X11 resolution and scaling quality.
	args = append(args, "-F", waylandFilter(settings))
	switch codec {
	case "vp8":
		args = append(args, "-c", "libvpx",
			"-p", "deadline=realtime",
			"-p", "cpu-used=4",
			"-p", "b="+rate,
			"-p", "crf="+strconv.Itoa(crf),
			"-p", "g="+gop)
	case "vp9":
		args = append(args, "-c", "libvpx-vp9",
			"-p", "deadline=realtime",
			"-p", "cpu-used=4",
			"-p", "b="+rate,
			"-p", "crf="+strconv.Itoa(crf),
			"-p", "g="+gop)
	default:
		args = append(args, "-c", "libx264",
			"-p", "preset=ultrafast",
			"-p", "threads=2",
			"-p", "tune=zerolatency",
			"-p", "profile=baseline",
			"-p", "pix_fmt=yuv420p",
			"-p", "crf="+strconv.Itoa(crf),
			"-p", "b="+rate,
			"-p", "maxrate="+rate,
			"-p", "bufsize="+rate,
			"-p", "g="+gop,
			"-p", "x264-params=repeat-headers=1")
	}
	return append(args, "-m", "rtp", "-f", fmt.Sprintf("rtp://127.0.0.1:%d", port))
}

func startX11Capture(track *webrtc.TrackLocalStaticRTP, settings webRTCSettings, codec string, state *rtpContinuity, onFirstFrame func(), notify func(string), onBacklog func()) (*captureProcess, error) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return nil, fmt.Errorf("ffmpeg not installed")
	}
	display, auth := discoverX11()
	if display == "" {
		return nil, fmt.Errorf("X11 display not found")
	}
	env := x11Env(display, auth)
	size := x11Size(env)
	return startRTPCapture(track, codec, settings.FPS, state, onFirstFrame, func(port int) *exec.Cmd {
		args := []string{"-loglevel", "error", "-f", "x11grab"}
		if size != "" {
			args = append(args, "-video_size", size)
		}
		args = append(args, "-framerate", strconv.Itoa(settings.FPS), "-i", display, "-an")
		if settings.Scale < 100 {
			args = append(args, "-vf", scaleFilter(settings.Scale))
		}
		args = append(args, encoderArgsWith(settings, codec)...)
		args = append(args, "-pkt_size", "1200", "-f", "rtp", fmt.Sprintf("rtp://127.0.0.1:%d", port))
		cmd := exec.Command("ffmpeg", args...)
		cmd.Env = env
		return cmd
	}, notify, onBacklog)
}

func startWaylandCapture(track *webrtc.TrackLocalStaticRTP, settings webRTCSettings, codec string, state *rtpContinuity, damageOnly bool, onFirstFrame func(), notify func(string), onBacklog func()) (*captureProcess, error) {
	env := discoverWaylandEnv()
	if _, err := exec.LookPath("wf-recorder"); err == nil && env != nil {
		return startRTPCapture(track, codec, settings.FPS, state, onFirstFrame, func(port int) *exec.Cmd {
			cmd := exec.Command("wf-recorder", wfRecorderArgsMode(settings, codec, port, damageOnly)...)
			cmd.Env = env
			return cmd
		}, notify, onBacklog)
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return nil, fmt.Errorf("wf-recorder and ffmpeg not installed")
	}
	// KMS reads the compositor's scanout, so it also covers GNOME/KDE where
	// wf-recorder (wlroots) is unavailable. Agent service runs as root.
	return startRTPCapture(track, codec, settings.FPS, state, onFirstFrame, func(port int) *exec.Cmd {
		vf := "hwdownload,format=bgr0"
		if settings.Scale < 100 {
			vf += "," + scaleFilter(settings.Scale)
		}
		args := []string{"-loglevel", "error", "-f", "kmsgrab", "-device", "/dev/dri/card0", "-framerate", strconv.Itoa(settings.FPS), "-i", "-", "-vf", vf, "-an"}
		args = append(args, encoderArgsWith(settings, codec)...)
		args = append(args, "-pkt_size", "1200", "-f", "rtp", fmt.Sprintf("rtp://127.0.0.1:%d", port))
		return exec.Command("ffmpeg", args...)
	}, notify, onBacklog)
}

func startRTPCapture(track *webrtc.TrackLocalStaticRTP, codec string, fps int, state *rtpContinuity, onFirstFrame func(), command func(int) *exec.Cmd, notify func(string), onBacklog func()) (*captureProcess, error) {
	port := freeUDPPort()
	if port == 0 {
		return nil, fmt.Errorf("no UDP port available")
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return nil, err
	}
	// SO_RCVBUFFORCE (33) prevents local UDP drops during keyframe bursts; non-root falls back to SetReadBuffer.
	// SetReadBuffer must not run after FORCE: SO_RCVBUF resets the size to net.core.rmem_max.
	forceBuffer := false
	if raw, err := conn.SyscallConn(); err == nil {
		_ = raw.Control(func(fd uintptr) {
			forceBuffer = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, 33, 16<<20) == nil
		})
	}
	if !forceBuffer {
		_ = conn.SetReadBuffer(4 << 20)
	}
	cmd := command(port)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = os.Stderr
	log.Printf("webrtc capture: %s", strings.Join(cmd.Args, " "))
	if err := cmd.Start(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	go readRTP(conn, track, codec, fps, state, onFirstFrame, onBacklog)
	process := &captureProcess{Cmd: cmd, conn: conn, notify: notify, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		_ = conn.Close()
		close(process.done)
		if !process.stopRequested() {
			if err != nil {
				log.Printf("webrtc capture exited: %v", err)
				process.notifyStopped("video capture stopped: " + err.Error())
			} else {
				log.Printf("webrtc capture exited")
				process.notifyStopped("video capture stopped")
			}
		}
	}()
	return process, nil
}

type captureProcess struct {
	*exec.Cmd
	conn    *net.UDPConn
	notify  func(string)
	done    chan struct{}
	mu      sync.Mutex
	stopped bool
}

func (p *captureProcess) stopRequested() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopped
}

func (p *captureProcess) notifyStopped(reason string) {
	if p.notify == nil {
		return
	}
	p.notify(reason)
}

func (p *captureProcess) Kill() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	p.stopped = true
	p.mu.Unlock()
	if p.conn != nil {
		_ = p.conn.Close()
	}
	if p.Process == nil {
		return nil
	}
	_ = syscall.Kill(-p.Process.Pid, syscall.SIGTERM)
	select {
	case <-p.done:
		return nil
	case <-time.After(2 * time.Second):
	}
	_ = p.Process.Kill()
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
	}
	return nil
}

// webRTCQuality keeps the old 1..10 slider contract while mapping it to
// encoder bitrate/CRF; browser sends the level over signaling.
func webRTCQuality(level int, codec string) (bitrateKbps, crf int) {
	if level < 1 {
		level = 1
	}
	if level > 10 {
		level = 10
	}
	switch codec {
	case "vp8":
		return 800 + level*800, 38 - level*2
	case "vp9":
		return 900 + level*1500, 42 - level*2
	default:
		return 1000 + level*1500, 43 - level*3
	}
}

const maxRTPPayload = 1188

func (c *rtpContinuity) streamOffset(inSeq uint16, inTS uint32, fps int) uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.haveSeq {
		c.seq = inSeq
		c.haveSeq = true
	}
	if !c.haveTS {
		return 0
	}
	if fps <= 0 {
		fps = defaultWebRTCFPS
	}
	return c.lastTS + uint32(90000/fps) - inTS
}

func (c *rtpContinuity) write(track *webrtc.TrackLocalStaticRTP, packet *rtp.Packet, payloads [][]byte, offset uint32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.haveSeq {
		c.seq = packet.SequenceNumber
		c.haveSeq = true
	}
	ts := packet.Timestamp + offset
	for i, payload := range payloads {
		out := *packet
		out.Payload = payload
		out.SequenceNumber = c.seq
		c.seq++
		out.Timestamp = ts
		if i < len(payloads)-1 {
			out.Marker = false
		}
		_ = track.WriteRTP(&out)
	}
	c.lastTS = ts
	c.haveTS = true
}

type rtpBacklogMonitor struct {
	started   bool
	startTS   uint32
	startWall time.Time
	highSince time.Time
}

func (m *rtpBacklogMonitor) observe(ts uint32, wall time.Time, marker bool) bool {
	if !marker {
		return false
	}
	if !m.started {
		m.started = true
		m.startTS = ts
		m.startWall = wall
		return false
	}
	media := time.Duration(int32(ts-m.startTS)) * time.Second / 90000
	lag := wall.Sub(m.startWall) - media
	if lag < -5*time.Second || lag > 2*time.Minute {
		m.startTS = ts
		m.startWall = wall
		m.highSince = time.Time{}
		return false
	}
	if lag > 800*time.Millisecond {
		if m.highSince.IsZero() {
			m.highSince = wall
			return false
		}
		if wall.Sub(m.highSince) >= 1500*time.Millisecond {
			m.highSince = wall
			return true
		}
		return false
	}
	m.highSince = time.Time{}
	return false
}

type rtpFragmenter struct {
	scratch []byte
	parts   [][]byte
}

func (f *rtpFragmenter) fragment(codec string, payload []byte, maxPayload int) [][]byte {
	f.parts = f.parts[:0]
	if codec != "h264" || len(payload) <= maxPayload || len(payload) < 2 {
		f.parts = append(f.parts, payload)
		return f.parts
	}
	n := payload[0] & 0x1f
	var indicator, header byte
	var data []byte
	switch n {
	case 28:
		indicator = payload[0]&0xe0 | 28
		header = payload[1] & 0x3f
		data = payload[2:]
	case 1, 5:
		indicator = payload[0]&0xe0 | 28
		header = payload[0] & 0x1f
		if payload[0]&0x80 != 0 {
			header |= 0x20
		}
		data = payload[1:]
	default:
		f.parts = append(f.parts, payload)
		return f.parts
	}
	if len(data) == 0 {
		f.parts = append(f.parts, payload)
		return f.parts
	}
	chunk := maxPayload - 2
	count := (len(data) + chunk - 1) / chunk
	need := len(data) + 2*count
	if cap(f.scratch) < need {
		f.scratch = make([]byte, need)
	} else {
		f.scratch = f.scratch[:need]
	}
	off := 0
	for start := 0; start < len(data); start += chunk {
		end := start + chunk
		if end > len(data) {
			end = len(data)
		}
		fh := header
		if start == 0 && payload[1]&0x80 != 0 || n != 28 && start == 0 {
			fh |= 0x80
		}
		if end == len(data) && (payload[1]&0x40 != 0 || n != 28) {
			fh |= 0x40
		}
		size := 2 + end - start
		part := f.scratch[off : off+size]
		part[0] = indicator
		part[1] = fh
		copy(part[2:], data[start:end])
		f.parts = append(f.parts, part)
		off += size
	}
	return f.parts
}

func readRTP(conn *net.UDPConn, track *webrtc.TrackLocalStaticRTP, codec string, fps int, state *rtpContinuity, onFirstFrame func(), onBacklog func()) {
	defer conn.Close()
	buffer := make([]byte, 64<<10)
	var offset uint32
	var haveTS bool
	notified := false
	var fragments rtpFragmenter
	var backlog rtpBacklogMonitor
	var packet rtp.Packet
	for {
		n, _, err := conn.ReadFromUDP(buffer)
		if err != nil {
			return
		}
		if err := packet.Unmarshal(buffer[:n]); err != nil {
			continue
		}
		if !haveTS {
			offset = state.streamOffset(packet.SequenceNumber, packet.Timestamp, fps)
			haveTS = true
		}
		payloads := fragments.fragment(codec, packet.Payload, maxRTPPayload)
		state.write(track, &packet, payloads, offset)
		if !notified && packet.Marker && onFirstFrame != nil {
			notified = true
			go onFirstFrame()
		}
		if onBacklog != nil && backlog.observe(packet.Timestamp, time.Now(), packet.Marker) {
			onBacklog()
		}
	}
}

func h264FragmentPayloads(codec string, payload []byte, maxPayload int) [][]byte {
	var f rtpFragmenter
	return f.fragment(codec, payload, maxPayload)
}

func freeUDPPort() int {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return 0
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	_ = conn.Close()
	return port
}

func discoverX11() (string, string) {
	envDisplay := os.Getenv("DISPLAY")
	envAuth := os.Getenv("XAUTHORITY")
	xorgDisplay, xorgAuth := parseXorgArgs(xorgProcessLine())

	type candidate struct {
		display string
		auth    string
	}
	var candidates []candidate
	add := func(display, auth string) {
		if display == "" {
			return
		}
		if auth == "" {
			auth = runtimeX11Auth(display)
		}
		for _, existing := range candidates {
			if existing.display == display {
				return
			}
		}
		candidates = append(candidates, candidate{display: display, auth: auth})
	}
	if envDisplay != "" {
		add(envDisplay, envAuth)
	}
	if xorgDisplay != "" {
		add(xorgDisplay, xorgAuth)
	}
	for _, display := range socketDisplays() {
		auth := envAuth
		if auth == "" {
			auth = xorgAuth
		}
		add(display, auth)
	}
	probe := hasDisplayProbe()
	for _, c := range candidates {
		if !liveX11Display(c.display) {
			continue
		}
		if !probe || probeX11Display(c.display, c.auth) {
			return c.display, c.auth
		}
	}
	if envDisplay != "" {
		return envDisplay, envAuth
	}
	if xorgDisplay != "" {
		return xorgDisplay, xorgAuth
	}
	return "", ""
}

func parseXorgArgs(line string) (string, string) {
	fields := strings.Fields(line)
	display, auth := "", ""
	for i, field := range fields {
		if field == "-display" && i+1 < len(fields) {
			display = fields[i+1]
		}
		if field == "-auth" && i+1 < len(fields) {
			auth = fields[i+1]
		}
	}
	return display, auth
}

func xorgProcessLine() string {
	data, _ := exec.Command("sh", "-c", "ps -eo args= | grep -E '/Xorg([[:space:]]|$)' | head -n 1").Output()
	return strings.TrimSpace(string(data))
}

func socketDisplays() []string {
	entries, err := os.ReadDir("/tmp/.X11-unix")
	if err != nil {
		return nil
	}
	var numbers []int
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "X") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(name, "X"))
		if err == nil {
			numbers = append(numbers, n)
		}
	}
	sort.Ints(numbers)
	displays := make([]string, 0, len(numbers))
	for _, n := range numbers {
		displays = append(displays, ":"+strconv.Itoa(n))
	}
	return displays
}

func liveX11Display(display string) bool {
	number, ok := localX11Number(display)
	if !ok {
		return true
	}
	socket := "/tmp/.X11-unix/X" + number
	conn, err := net.DialTimeout("unix", socket, 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func localX11Number(display string) (string, bool) {
	if !strings.HasPrefix(display, ":") {
		return "", false
	}
	rest := strings.TrimPrefix(display, ":")
	if dot := strings.IndexByte(rest, '.'); dot >= 0 {
		rest = rest[:dot]
	}
	if rest == "" {
		return "", false
	}
	if _, err := strconv.Atoi(rest); err != nil {
		return "", false
	}
	return rest, true
}

func runtimeX11Auth(display string) string {
	if display != ":99" {
		return ""
	}
	data, err := os.ReadFile("/etc/server-bridge/desktop-user")
	if err != nil {
		return ""
	}
	u, err := user.Lookup(strings.TrimSpace(string(data)))
	if err != nil {
		return ""
	}
	path := "/run/user/" + u.Uid + "/server-bridge/Xauthority"
	if _, err := os.Stat(path); err == nil {
		return path
	}
	return ""
}

func hasDisplayProbe() bool {
	_, err := exec.LookPath("xdpyinfo")
	return err == nil
}

func probeX11Display(display, auth string) bool {
	cmd := exec.Command("xdpyinfo")
	cmd.Env = x11Env(display, auth)
	return cmd.Run() == nil
}

func x11Env(display, auth string) []string {
	env := setEnv(os.Environ(), "DISPLAY", display)
	if auth != "" {
		return setEnv(env, "XAUTHORITY", auth)
	}
	return unsetEnv(env, "XAUTHORITY")
}

func setEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, prefix) {
			out = append(out, entry)
		}
	}
	return append(out, prefix+value)
}

func unsetEnv(env []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if !strings.HasPrefix(entry, prefix) {
			out = append(out, entry)
		}
	}
	return out
}

func x11Size(env []string) string {
	cmd := exec.Command("xdpyinfo")
	cmd.Env = env
	data, err := cmd.Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == "dimensions:" {
			return fields[1]
		}
	}
	return ""
}

func discoverWaylandEnv() []string {
	if display := os.Getenv("WAYLAND_DISPLAY"); display != "" {
		return os.Environ()
	}
	users, err := os.ReadDir("/run/user")
	if err != nil {
		return nil
	}
	for _, entry := range users {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		dir := "/run/user/" + entry.Name()
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, file := range files {
			name := file.Name()
			if !strings.HasPrefix(name, "wayland-") || strings.HasSuffix(name, ".lock") {
				continue
			}
			// Stale sockets from ended sessions make wf-recorder fail with
			// "Connection refused"; only return a display that accepts clients.
			conn, err := net.DialTimeout("unix", dir+"/"+name, 200*time.Millisecond)
			if err != nil {
				continue
			}
			_ = conn.Close()
			env := setEnv(os.Environ(), "XDG_RUNTIME_DIR", dir)
			return setEnv(env, "WAYLAND_DISPLAY", name)
		}
	}
	return nil
}

func readWebRTCLine(br *bufio.Reader) (proto.WebRTCMessage, error) {
	var message proto.WebRTCMessage
	line, err := br.ReadBytes('\n')
	if err != nil {
		return message, err
	}
	if len(line) > webrtcMessageLimit {
		return message, fmt.Errorf("signaling message too large")
	}
	return message, json.Unmarshal(line, &message)
}

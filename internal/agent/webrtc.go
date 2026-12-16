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

func runWebRTC(stream net.Conn, br *bufio.Reader, captureMode string) {
	writer := &webRTCWriter{stream: stream}
	var pc *webrtc.PeerConnection
	var video *webrtc.TrackLocalStaticRTP
	var pending []webrtc.ICECandidateInit
	var capture *captureProcess

	quality := 9
	codec := "vp8"
	var qualityTimer *time.Timer
	defer func() {
		if qualityTimer != nil {
			qualityTimer.Stop()
		}
		desktopInput.ReleaseAll()
		if capture != nil {
			_ = capture.Kill()
		}
		if pc != nil {
			_ = pc.Close()
		}
	}()

	notify := func(reason string) {
		_ = writer.send(proto.WebRTCMessage{Type: "error", Error: reason})
	}
	restartCapture := func() {
		if capture == nil || video == nil {
			return
		}
		_ = capture.Kill()
		var err error
		capture, err = startWebRTCCapture(video, captureMode, quality, codec, notify)
		if err != nil {
			log.Printf("webrtc capture restart: %v", err)
			_ = writer.send(proto.WebRTCMessage{Type: "error", Error: "webrtc capture restart: " + err.Error()})
		}
	}

	for {
		message, err := readWebRTCLine(br)
		if err != nil {
			return
		}
		switch message.Type {
		case "session":
			// Server assigns the session ID before forwarding browser signaling.
		case "offer":
			if pc != nil {
				continue
			}
			codec = codecFromOffer(message.SDP)
			pc, video, err = newWebRTCPeer(writer, codec)
			if err != nil {
				log.Printf("webrtc peer: %v", err)
				_ = writer.send(proto.WebRTCMessage{Type: "error", Error: "webrtc peer: " + err.Error()})
				return
			}
			for _, candidate := range pending {
				_ = pc.AddICECandidate(candidate)
			}
			pending = nil
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: message.SDP}); err != nil {
				log.Printf("webrtc offer: %v", err)
				_ = writer.send(proto.WebRTCMessage{Type: "error", Error: "webrtc offer: " + err.Error()})
				return
			}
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
			if err := writer.send(proto.WebRTCMessage{Type: "answer", SDP: answer.SDP}); err != nil {
				return
			}
			if qualityTimer != nil {
				qualityTimer.Stop()
				qualityTimer = nil
			}
			capture, err = startWebRTCCapture(video, captureMode, quality, codec, notify)
			if err != nil {
				log.Printf("webrtc capture: %v", err)
				_ = writer.send(proto.WebRTCMessage{Type: "error", Error: "webrtc capture: " + err.Error()})
				return
			}
		case "candidate":
			var candidate webrtc.ICECandidateInit
			if err := json.Unmarshal([]byte(message.Candidate), &candidate); err != nil {
				continue
			}
			if pc == nil {
				pending = append(pending, candidate)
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
			if q == quality {
				continue
			}
			quality = q
			if qualityTimer != nil {
				qualityTimer.Stop()
			}
			// Slider changes arrive in bursts; restart once after settling.
			qualityTimer = time.AfterFunc(350*time.Millisecond, restartCapture)
		case "close":
			return
		}
	}
}

func codecFromOffer(sdp string) string {
	if strings.Contains(strings.ToUpper(sdp), "H264/90000") {
		return "h264"
	}
	return "vp8"
}

func newWebRTCPeer(writer *webRTCWriter, codec string) (*webrtc.PeerConnection, *webrtc.TrackLocalStaticRTP, error) {
	api := webrtc.NewAPI()
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, nil, err
	}
	capability := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}
	if codec == "h264" {
		capability = webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
		}
	}
	track, err := webrtc.NewTrackLocalStaticRTP(capability, "video", "server-bridge")
	if err != nil {
		_ = pc.Close()
		return nil, nil, err
	}
	if _, err := pc.AddTrack(track); err != nil {
		_ = pc.Close()
		return nil, nil, err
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
		channel.OnClose(func() {
			desktopInput.ReleaseAll()
		})
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			if err := handleWebRTCInput(channel, message.Data); err != nil {
				log.Printf("webrtc input: %v", err)
				if errors.Is(err, errInputBackend) {
					data, _ := json.Marshal(map[string]string{"type": "error", "error": err.Error()})
					_ = channel.SendText(string(data))
				}
			}
		})
	})
	go desktopInput.warm()
	return pc, track, nil
}

func startWebRTCCapture(track *webrtc.TrackLocalStaticRTP, captureMode string, quality int, codec string, notify func(string)) (*captureProcess, error) {
	switch captureMode {
	case "none":
		return nil, fmt.Errorf("video capture is disabled")
	case "wayland":
		return startWaylandCapture(track, quality, codec, notify)
	case "auto", "":
		if discoverWaylandEnv() != nil {
			return startWaylandCapture(track, quality, codec, notify)
		}
		return startX11Capture(track, quality, codec, notify)
	default:
		return startX11Capture(track, quality, codec, notify)
	}
}

func encoderArgs(quality int, codec string) []string {
	bitrateKbps, crf := webRTCQuality(quality, codec)
	rate := strconv.Itoa(bitrateKbps) + "k"
	if codec == "vp8" {
		return []string{
			"-c:v", "libvpx",
			"-deadline", "realtime",
			"-cpu-used", "4",
			"-b:v", rate,
			"-crf", strconv.Itoa(crf),
		}
	}
	return []string{
		"-c:v", "libx264",
		"-preset", "superfast",
		"-tune", "zerolatency",
		"-profile:v", "baseline",
		"-pix_fmt", "yuv420p",
		"-crf", strconv.Itoa(crf),
		"-maxrate", rate,
		"-bufsize", rate,
		"-g", "60",
		"-x264-params", "repeat-headers=1",
	}
}

func wfRecorderArgs(quality int, codec string, port int) []string {
	bitrateKbps, crf := webRTCQuality(quality, codec)
	rate := strconv.Itoa(bitrateKbps) + "k"
	args := []string{"-y", "-r", "30"}
	if codec == "vp8" {
		args = append(args, "-c", "libvpx",
			"-p", "deadline=realtime",
			"-p", "cpu-used=4",
			"-p", "b="+rate,
			"-p", "crf="+strconv.Itoa(crf))
	} else {
		args = append(args, "-c", "libx264",
			"-p", "preset=superfast",
			"-p", "tune=zerolatency",
			"-p", "profile=baseline",
			"-p", "crf="+strconv.Itoa(crf),
			"-p", "b="+rate,
			"-p", "maxrate="+rate,
			"-p", "bufsize="+rate,
			"-p", "g=60",
			"-p", "x264-params=repeat-headers=1")
	}
	return append(args, "-m", "rtp", "-f", fmt.Sprintf("rtp://127.0.0.1:%d", port))
}

func startX11Capture(track *webrtc.TrackLocalStaticRTP, quality int, codec string, notify func(string)) (*captureProcess, error) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return nil, fmt.Errorf("ffmpeg not installed")
	}
	display, auth := discoverX11()
	if display == "" {
		return nil, fmt.Errorf("X11 display not found")
	}
	env := x11Env(display, auth)
	size := x11Size(env)
	return startRTPCapture(track, func(port int) *exec.Cmd {
		args := []string{"-loglevel", "error", "-f", "x11grab"}
		if size != "" {
			args = append(args, "-video_size", size)
		}
		args = append(args, "-framerate", "30", "-i", display, "-an")
		args = append(args, encoderArgs(quality, codec)...)
		args = append(args, "-f", "rtp", fmt.Sprintf("rtp://127.0.0.1:%d", port))
		cmd := exec.Command("ffmpeg", args...)
		cmd.Env = env
		return cmd
	}, notify)
}

func startWaylandCapture(track *webrtc.TrackLocalStaticRTP, quality int, codec string, notify func(string)) (*captureProcess, error) {
	env := discoverWaylandEnv()
	if _, err := exec.LookPath("wf-recorder"); err == nil && env != nil {
		return startRTPCapture(track, func(port int) *exec.Cmd {
			cmd := exec.Command("wf-recorder", wfRecorderArgs(quality, codec, port)...)
			cmd.Env = env
			return cmd
		}, notify)
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return nil, fmt.Errorf("wf-recorder and ffmpeg not installed")
	}
	// KMS reads the compositor's scanout, so it also covers GNOME/KDE where
	// wf-recorder (wlroots) is unavailable. Agent service runs as root.
	return startRTPCapture(track, func(port int) *exec.Cmd {
		args := []string{"-loglevel", "error", "-f", "kmsgrab", "-device", "/dev/dri/card0", "-framerate", "30", "-i", "-", "-vf", "hwdownload,format=bgr0", "-an"}
		args = append(args, encoderArgs(quality, codec)...)
		args = append(args, "-f", "rtp", fmt.Sprintf("rtp://127.0.0.1:%d", port))
		return exec.Command("ffmpeg", args...)
	}, notify)
}

func startRTPCapture(track *webrtc.TrackLocalStaticRTP, command func(int) *exec.Cmd, notify func(string)) (*captureProcess, error) {
	port := freeUDPPort()
	if port == 0 {
		return nil, fmt.Errorf("no UDP port available")
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return nil, err
	}
	cmd := command(port)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = os.Stderr
	log.Printf("webrtc capture: %s", strings.Join(cmd.Args, " "))
	if err := cmd.Start(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	go readRTP(conn, track)
	process := &captureProcess{Cmd: cmd, conn: conn, notify: notify}
	go func() {
		err := cmd.Wait()
		_ = conn.Close()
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
	return p.Process.Kill()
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
	if codec == "vp8" {
		return 800 + level*800, 38 - level*2
	}
	return 1000 + level*1500, 43 - level*3
}

func readRTP(conn *net.UDPConn, track *webrtc.TrackLocalStaticRTP) {
	defer conn.Close()
	buffer := make([]byte, 64<<10)
	for {
		n, _, err := conn.ReadFromUDP(buffer)
		if err != nil {
			return
		}
		var packet rtp.Packet
		if err := packet.Unmarshal(buffer[:n]); err == nil {
			_ = track.WriteRTP(&packet)
		}
	}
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
			if strings.HasPrefix(name, "wayland-") && !strings.HasSuffix(name, ".lock") {
				env := setEnv(os.Environ(), "XDG_RUNTIME_DIR", dir)
				return setEnv(env, "WAYLAND_DISPLAY", name)
			}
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

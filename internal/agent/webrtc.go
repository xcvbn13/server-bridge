package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"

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
	defer func() {
		if capture != nil {
			_ = capture.Kill()
		}
		if pc != nil {
			_ = pc.Close()
		}
	}()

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
			pc, video, err = newWebRTCPeer(writer)
			if err != nil {
				log.Printf("webrtc peer: %v", err)
				return
			}
			for _, candidate := range pending {
				_ = pc.AddICECandidate(candidate)
			}
			pending = nil
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: message.SDP}); err != nil {
				log.Printf("webrtc offer: %v", err)
				return
			}
			answer, err := pc.CreateAnswer(nil)
			if err != nil {
				log.Printf("webrtc answer: %v", err)
				return
			}
			if err := pc.SetLocalDescription(answer); err != nil {
				log.Printf("webrtc local description: %v", err)
				return
			}
			if err := writer.send(proto.WebRTCMessage{Type: "answer", SDP: answer.SDP}); err != nil {
				return
			}
			capture = startWebRTCCapture(video, captureMode)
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
		case "close":
			return
		}
	}
}

func newWebRTCPeer(writer *webRTCWriter) (*webrtc.PeerConnection, *webrtc.TrackLocalStaticRTP, error) {
	api := webrtc.NewAPI()
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, nil, err
	}
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType:  webrtc.MimeTypeVP8,
		ClockRate: 90000,
	}, "video", "server-bridge")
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
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			if err := handleWebRTCInput(channel, message.Data); err != nil {
				log.Printf("webrtc input: %v", err)
			}
		})
	})
	return pc, track, nil
}

func startWebRTCCapture(track *webrtc.TrackLocalStaticRTP, captureMode string) *captureProcess {
	if captureMode == "none" {
		log.Printf("webrtc video disabled: capture mode is none")
		return nil
	}
	if captureMode == "wayland" {
		return startWaylandCapture(track)
	}
	return startX11Capture(track)
}

func startX11Capture(track *webrtc.TrackLocalStaticRTP) *captureProcess {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		log.Printf("webrtc video disabled: ffmpeg not installed")
		return nil
	}
	display, auth := discoverX11()
	if display == "" {
		log.Printf("webrtc video disabled: X11 display not found")
		return nil
	}
	env := os.Environ()
	env = append(env, "DISPLAY="+display)
	if auth != "" {
		env = append(env, "XAUTHORITY="+auth)
	}
	size := x11Size(env)
	return startRTPCapture(track, func(port int) *exec.Cmd {
		args := []string{"-loglevel", "error", "-f", "x11grab"}
		if size != "" {
			args = append(args, "-video_size", size)
		}
		args = append(args, "-framerate", "30", "-i", display, "-an", "-c:v", "libvpx", "-deadline", "realtime", "-cpu-used", "8", "-f", "rtp", fmt.Sprintf("rtp://127.0.0.1:%d", port))
		cmd := exec.Command("ffmpeg", args...)
		cmd.Env = env
		return cmd
	})
}

func startWaylandCapture(track *webrtc.TrackLocalStaticRTP) *captureProcess {
	env := discoverWaylandEnv()
	if _, err := exec.LookPath("wf-recorder"); err == nil && env != nil {
		return startRTPCapture(track, func(port int) *exec.Cmd {
			cmd := exec.Command("wf-recorder", "-y", "-r", "30", "-c", "libvpx", "-m", "rtp", "-f", fmt.Sprintf("rtp://127.0.0.1:%d", port))
			cmd.Env = env
			return cmd
		})
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		log.Printf("webrtc video disabled: wf-recorder and ffmpeg not installed")
		return nil
	}
	// KMS reads the compositor's scanout, so it also covers GNOME/KDE where
	// wf-recorder (wlroots) is unavailable. Agent service runs as root.
	return startRTPCapture(track, func(port int) *exec.Cmd {
		return exec.Command("ffmpeg", "-loglevel", "error", "-f", "kmsgrab", "-device", "/dev/dri/card0", "-framerate", "30", "-i", "-", "-vf", "hwdownload,format=bgr0", "-an", "-c:v", "libvpx", "-deadline", "realtime", "-cpu-used", "8", "-f", "rtp", fmt.Sprintf("rtp://127.0.0.1:%d", port))
	})
}

func startRTPCapture(track *webrtc.TrackLocalStaticRTP, command func(int) *exec.Cmd) *captureProcess {
	port := freeUDPPort()
	if port == 0 {
		log.Printf("webrtc video disabled: no UDP port")
		return nil
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		log.Printf("webrtc video disabled: %v", err)
		return nil
	}
	cmd := command(port)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = conn.Close()
		log.Printf("webrtc video disabled: %v", err)
		return nil
	}
	go readRTP(conn, track)
	return &captureProcess{Cmd: cmd}
}

type captureProcess struct {
	*exec.Cmd
}

func (p *captureProcess) Kill() error {
	if p == nil || p.Process == nil {
		return nil
	}
	_ = syscall.Kill(-p.Process.Pid, syscall.SIGTERM)
	return p.Process.Kill()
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
	data, _ := exec.Command("sh", "-c", "ps -eo args= | grep -E '/Xorg([[:space:]]|$)' | head -n 1").Output()
	fields := strings.Fields(string(data))
	display, auth := "", ""
	for i, field := range fields {
		if field == "-display" && i+1 < len(fields) {
			display = fields[i+1]
		}
		if field == "-auth" && i+1 < len(fields) {
			auth = fields[i+1]
		}
	}
	if display == "" {
		entries, _ := os.ReadDir("/tmp/.X11-unix")
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "X") {
				if _, err := strconv.Atoi(strings.TrimPrefix(entry.Name(), "X")); err == nil {
					display = ":" + strings.TrimPrefix(entry.Name(), "X")
					break
				}
			}
		}
	}
	return display, auth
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
	if os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil
	}
	return os.Environ()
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

func handleWebRTCInput(channel *webrtc.DataChannel, data []byte) error {
	if len(data) > 4096 {
		return fmt.Errorf("input message too large")
	}
	var message struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &message); err != nil {
		return err
	}
	if message.Type == "ping" {
		return channel.SendText(`{"type":"pong"}`)
	}
	return fmt.Errorf("unsupported input event %q", message.Type)
}

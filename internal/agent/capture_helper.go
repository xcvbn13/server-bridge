package agent

import (
	"bufio"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// Native capture helpers are built per architecture and embedded by the
// release/deploy build. The legacy wf-recorder/ffmpeg path stays the fallback.
//
//go:embed all:helper
var captureHelperFS embed.FS

const (
	captureHelperAssetPrefix = "helper/server-bridge-capture-linux-"
	nativeFrameHeaderLen     = 28
	maxNativeFramePayload    = 8 << 20
	nativeKeyframeRequest    = "SBKR"
	nativePointerEvent       = "SBPO"
	nativePointerMsgLen      = 8
)

func captureHelperEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("WEBRTC_CAPTURE_HELPER"))) {
	case "0", "false", "off", "no", "disabled", "legacy":
		return false
	default:
		return true
	}
}

func captureHelperArchiveName() (string, bool) {
	if runtime.GOOS != "linux" {
		return "", false
	}
	switch runtime.GOARCH {
	case "amd64", "arm64":
		return captureHelperAssetPrefix + runtime.GOARCH, true
	default:
		return "", false
	}
}

func captureHelperDir() string {
	if os.Geteuid() == 0 {
		// /run is commonly mounted noexec, so keep the extracted helper under /var/lib.
		return "/var/lib/server-bridge/capture-helper"
	}
	if cache, err := os.UserCacheDir(); err == nil {
		return filepath.Join(cache, "server-bridge", "capture-helper")
	}
	return filepath.Join(os.TempDir(), "server-bridge-capture-helper")
}

func materializeCaptureHelper(data []byte, dir string) (string, error) {
	sum := sha256.Sum256(data)
	expected := hex.EncodeToString(sum[:])
	name := "server-bridge-capture-" + expected[:16]
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if existing, err := os.ReadFile(path); err == nil {
		existingSum := sha256.Sum256(existing)
		if hex.EncodeToString(existingSum[:]) == expected {
			if err := os.Chmod(path, 0o755); err == nil {
				return path, nil
			}
		}
	}
	tmp, err := os.CreateTemp(dir, ".capture-helper-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", err
	}
	return path, nil
}

func nativeCaptureHelper() (string, error) {
	name, ok := captureHelperArchiveName()
	if !ok {
		return "", fmt.Errorf("native capture helper unavailable on %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	data, err := captureHelperFS.ReadFile(name)
	if err != nil || len(data) == 0 {
		return "", fmt.Errorf("native capture helper not embedded for %s", runtime.GOARCH)
	}
	path, err := materializeCaptureHelper(data, captureHelperDir())
	if err != nil {
		return "", fmt.Errorf("extract native capture helper: %w", err)
	}
	return path, nil
}

func tryNativeCapture(backend string, track *webrtc.TrackLocalStaticRTP, settings webRTCSettings, codec string, state *rtpContinuity, notify func(string), env []string) (*captureProcess, bool) {
	if codec != "h264" || !captureHelperEnabled() {
		return nil, false
	}
	path, err := nativeCaptureHelper()
	if err != nil {
		log.Printf("webrtc native capture: %v; using legacy capture", err)
		return nil, false
	}
	proc, err := startNativeCapture(path, backend, track, settings, state, notify, env)
	if err != nil {
		log.Printf("webrtc native capture (%s): %v; using legacy capture", backend, err)
		return nil, false
	}
	log.Printf("webrtc capture: native %s helper active", backend)
	return proc, true
}

func (p *captureProcess) requestNativeKeyframe() {
	if p == nil || p.ipc == nil {
		return
	}
	p.ipcWriteMu.Lock()
	defer p.ipcWriteMu.Unlock()
	_ = p.ipc.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
	_, err := p.ipc.Write([]byte(nativeKeyframeRequest))
	_ = p.ipc.SetWriteDeadline(time.Time{})
	if err != nil {
		return
	}
}

func normalizedPointerCoord(v float64) uint16 {
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	return uint16(v*65535 + 0.5)
}

func nativePointerMessage(x, y float64) [nativePointerMsgLen]byte {
	var msg [nativePointerMsgLen]byte
	copy(msg[0:4], nativePointerEvent)
	px := normalizedPointerCoord(x)
	py := normalizedPointerCoord(y)
	msg[4] = byte(px)
	msg[5] = byte(px >> 8)
	msg[6] = byte(py)
	msg[7] = byte(py >> 8)
	return msg
}

func (p *captureProcess) sendPointerPosition(x, y float64) {
	if p == nil || p.ipc == nil {
		return
	}
	msg := nativePointerMessage(x, y)
	p.ipcWriteMu.Lock()
	defer p.ipcWriteMu.Unlock()
	_ = p.ipc.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
	_, _ = p.ipc.Write(msg[:])
	_ = p.ipc.SetWriteDeadline(time.Time{})
}

func forwardNativePointer(x, y float64) {
	activeCaptureMu.Lock()
	c := activeCaptureController
	activeCaptureMu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	proc := c.proc
	c.mu.Unlock()
	if proc != nil {
		proc.sendPointerPosition(x, y)
	}
}

func nativeCaptureThreads() int {
	n := runtime.NumCPU()
	switch {
	case n <= 1:
		return 1
	case n <= 4:
		return 2
	case n <= 6:
		return 3
	default:
		return 4
	}
}

func nativeIdleFPS(fps int) int {
	if fps <= 0 {
		fps = defaultWebRTCFPS
	}
	if fps < 10 {
		return fps
	}
	return 10
}

func nativeCaptureArgs(backend string, settings webRTCSettings) []string {
	settings = normalizeWebRTCSettings(settings)
	bitrate, crf := webRTCQuality(settings.Quality, "h264")
	return []string{
		"--backend", backend,
		"--fps", strconv.Itoa(settings.FPS),
		"--idle-fps", strconv.Itoa(nativeIdleFPS(settings.FPS)),
		"--scale", strconv.Itoa(settings.Scale),
		"--gop", strconv.Itoa(settings.FPS * 2),
		"--threads", strconv.Itoa(nativeCaptureThreads()),
		"--bitrate", strconv.Itoa(bitrate),
		"--crf", strconv.Itoa(crf),
	}
}

func startNativeCapture(path, backend string, track *webrtc.TrackLocalStaticRTP, settings webRTCSettings, state *rtpContinuity, notify func(string), env []string) (*captureProcess, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, fmt.Errorf("helper socketpair: %w", err)
	}
	parentFile := os.NewFile(uintptr(fds[0]), "capture-helper-parent")
	childFile := os.NewFile(uintptr(fds[1]), "capture-helper-child")
	rawConn, err := net.FileConn(parentFile)
	_ = parentFile.Close()
	if err != nil {
		_ = childFile.Close()
		return nil, fmt.Errorf("helper IPC: %w", err)
	}
	conn := rawConn
	closeOnError := func() {
		_ = conn.Close()
		_ = childFile.Close()
	}

	if len(env) == 0 {
		env = os.Environ()
	}
	args := nativeCaptureArgs(backend, settings)
	cmd := exec.Command(path, args...)
	cmd.Env = env
	cmd.ExtraFiles = []*os.File{childFile}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = os.Stderr
	log.Printf("webrtc capture: %s %s", path, strings.Join(args, " "))
	if err := cmd.Start(); err != nil {
		closeOnError()
		return nil, fmt.Errorf("start helper: %w", err)
	}
	_ = childFile.Close()

	if x, y, ok := desktopInput.lastPointer(); ok {
		msg := nativePointerMessage(x, y)
		_ = conn.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
		_, _ = conn.Write(msg[:])
		_ = conn.SetWriteDeadline(time.Time{})
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	firstCh := make(chan struct{})
	var firstOnce sync.Once
	// TrackLocalStaticRTP overwrites PayloadType/SSRC from its negotiated
	// binding, so the pre-binding packet only needs a valid RTP header.
	go func() {
		err := readNativeFrames(conn, track, state, 0, func() {
			firstOnce.Do(func() { close(firstCh) })
		})
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
			log.Printf("webrtc native capture read: %v", err)
		}
	}()

	select {
	case <-firstCh:
		process := &captureProcess{Cmd: cmd, ipc: conn, notify: notify, done: make(chan struct{})}
		go func() {
			err := <-waitCh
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
	case err := <-waitCh:
		_ = conn.Close()
		if err == nil {
			return nil, fmt.Errorf("helper exited before first frame")
		}
		return nil, fmt.Errorf("helper exited before first frame: %w", err)
	case <-time.After(3 * time.Second):
		_ = conn.Close()
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
		select {
		case <-waitCh:
		case <-time.After(time.Second):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-waitCh
		}
		return nil, fmt.Errorf("helper timed out waiting for first frame")
	}
}

func parseNativeFrameHeader(data []byte) (width, height, payloadLen uint32, keyframe bool, err error) {
	if len(data) != nativeFrameHeaderLen {
		return 0, 0, 0, false, fmt.Errorf("invalid native frame header length %d", len(data))
	}
	if string(data[0:4]) != "SBCF" {
		return 0, 0, 0, false, fmt.Errorf("bad native frame magic %q", data[0:4])
	}
	if data[4] != 1 {
		return 0, 0, 0, false, fmt.Errorf("unsupported native frame version %d", data[4])
	}
	width = uint32(data[8]) | uint32(data[9])<<8 | uint32(data[10])<<16 | uint32(data[11])<<24
	height = uint32(data[12]) | uint32(data[13])<<8 | uint32(data[14])<<16 | uint32(data[15])<<24
	payloadLen = uint32(data[16]) | uint32(data[17])<<8 | uint32(data[18])<<16 | uint32(data[19])<<24
	keyframe = data[5]&1 != 0
	if width == 0 || height == 0 || width > 16384 || height > 16384 {
		return 0, 0, 0, false, fmt.Errorf("invalid native frame size %dx%d", width, height)
	}
	if payloadLen == 0 || payloadLen > maxNativeFramePayload {
		return 0, 0, 0, false, fmt.Errorf("invalid native frame payload %d", payloadLen)
	}
	return width, height, payloadLen, keyframe, nil
}

func findStartCode(data []byte, from int) (int, int) {
	for i := from; i+2 < len(data); i++ {
		if data[i] != 0 || data[i+1] != 0 {
			continue
		}
		if data[i+2] == 1 {
			return i, 3
		}
		if i+3 < len(data) && data[i+2] == 0 && data[i+3] == 1 {
			return i, 4
		}
	}
	return -1, 0
}

func splitAnnexB(data []byte) [][]byte {
	var nals [][]byte
	start, scLen := findStartCode(data, 0)
	for start >= 0 {
		nalStart := start + scLen
		next, _ := findStartCode(data, nalStart)
		end := len(data)
		if next >= 0 {
			end = next
		}
		if end > nalStart {
			nals = append(nals, data[nalStart:end])
		}
		if next < 0 {
			break
		}
		start, scLen = findStartCode(data, next)
	}
	return nals
}

func readNativeFrames(conn net.Conn, track *webrtc.TrackLocalStaticRTP, state *rtpContinuity, payloadType uint8, onFirst func()) error {
	reader := bufio.NewReaderSize(conn, 256<<10)
	var header [nativeFrameHeaderLen]byte
	notified := false
	for {
		if _, err := io.ReadFull(reader, header[:]); err != nil {
			return err
		}
		_, _, payloadLen, _, err := parseNativeFrameHeader(header[:])
		if err != nil {
			return err
		}
		payload := make([]byte, payloadLen)
		if _, err := io.ReadFull(reader, payload); err != nil {
			return err
		}
		nals := splitAnnexB(payload)
		if len(nals) == 0 {
			continue
		}
		ts := state.timestamp(0, time.Now())
		var fragments rtpFragmenter
		packet := rtp.Packet{Header: rtp.Header{Version: 2, Marker: true, PayloadType: payloadType}}
		for i, nal := range nals {
			parts := fragments.fragment("h264", nal, maxRTPPayload)
			pkt := packet
			pkt.Marker = i == len(nals)-1
			state.write(track, &pkt, parts, ts)
		}
		if !notified && onFirst != nil {
			notified = true
			onFirst()
		}
	}
}

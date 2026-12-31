package agent

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

// Input is injected through /dev/uinput so the same path works on X11 and
// Wayland and needs no per-compositor tools. The agent runs as root.
var desktopInput = newUinputSink()

var errInputBackend = errors.New("input injection unavailable")

const (
	inputMove = iota
	inputButton
	inputWheel
	inputKey
)

type inputEvent struct {
	kind   int
	x, y   float64
	button int
	code   uint16
	down   bool
	dx, dy int
}

// parseInputEvent validates one browser DataChannel input message.
func parseInputEvent(data []byte) (inputEvent, error) {
	var event inputEvent
	if len(data) == 0 || len(data) > 4096 {
		return event, fmt.Errorf("input message size out of range")
	}
	var msg struct {
		Type   string   `json:"type"`
		X      *float64 `json:"x"`
		Y      *float64 `json:"y"`
		Button *int     `json:"button"`
		Down   *bool    `json:"down"`
		Code   string   `json:"code"`
		DX     *int     `json:"dx"`
		DY     *int     `json:"dy"`
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return event, fmt.Errorf("invalid input JSON: %w", err)
	}
	switch msg.Type {
	case "move":
		if msg.X == nil || msg.Y == nil {
			return event, fmt.Errorf("move needs x and y")
		}
		x, y := *msg.X, *msg.Y
		if math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) || x < 0 || x > 1 || y < 0 || y > 1 {
			return event, fmt.Errorf("move coordinates out of range")
		}
		return inputEvent{kind: inputMove, x: x, y: y}, nil
	case "button":
		if msg.Button == nil || msg.Down == nil {
			return event, fmt.Errorf("button needs button and down")
		}
		if *msg.Button < 0 || *msg.Button > 4 {
			return event, fmt.Errorf("unsupported mouse button %d", *msg.Button)
		}
		return inputEvent{kind: inputButton, button: *msg.Button, down: *msg.Down}, nil
	case "wheel":
		if msg.DX == nil || msg.DY == nil {
			return event, fmt.Errorf("wheel needs dx and dy")
		}
		if *msg.DX < -100 || *msg.DX > 100 || *msg.DY < -100 || *msg.DY > 100 {
			return event, fmt.Errorf("wheel delta out of range")
		}
		return inputEvent{kind: inputWheel, dx: *msg.DX, dy: *msg.DY}, nil
	case "key":
		if msg.Down == nil || msg.Code == "" || len(msg.Code) > 32 {
			return event, fmt.Errorf("key needs code and down")
		}
		code, ok := keyCodeMap[msg.Code]
		if !ok {
			return event, fmt.Errorf("unsupported key code %q", msg.Code)
		}
		return inputEvent{kind: inputKey, code: code, down: *msg.Down}, nil
	default:
		return event, fmt.Errorf("unsupported input type %q", msg.Type)
	}
}

const webrtcClipboardLimit = proto.ClipboardLimit

var (
	desktopClipboardWriter = writeDesktopClipboard
	desktopClipboardReader = readDesktopClipboard
)

func sendDataChannelJSON(channel webrtcDataChannel, payload map[string]any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_ = channel.SendText(string(data))
}

func clipboardFailure(channel webrtcDataChannel, id string, err error) {
	sendDataChannelJSON(channel, map[string]any{
		"type":  "clipboard-ack",
		"id":    id,
		"ok":    false,
		"error": err.Error(),
	})
}

// handleWebRTCInput keeps the original ping/pong control message and maps
// browser mouse/keyboard/clipboard events onto the desktop.
func handleWebRTCInput(channel webrtcDataChannel, data []byte) error {
	if len(data) > webrtcClipboardLimit+512 {
		return fmt.Errorf("input message too large")
	}
	var head struct {
		Type string  `json:"type"`
		ID   string  `json:"id"`
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return fmt.Errorf("invalid input JSON: %w", err)
	}
	if head.Type == "ping" {
		return channel.SendText(`{"type":"pong"}`)
	}
	if head.Type == "clipboard" {
		if head.Text == nil {
			return fmt.Errorf("clipboard needs text")
		}
		if len(*head.Text) > webrtcClipboardLimit {
			err := fmt.Errorf("clipboard text too large")
			clipboardFailure(channel, head.ID, err)
			return err
		}
		if err := desktopClipboardWriter(*head.Text); err != nil {
			clipboardFailure(channel, head.ID, err)
			return err
		}
		sendDataChannelJSON(channel, map[string]any{"type": "clipboard-ack", "id": head.ID, "ok": true})
		return nil
	}
	if head.Type == "clipboard-get" {
		text, err := desktopClipboardReader()
		if err != nil {
			clipboardFailure(channel, head.ID, err)
			// Polling requests expect an ack failure; avoid journal spam when
			// the desktop has no clipboard tool installed.
			return nil
		}
		if len(text) > webrtcClipboardLimit {
			err := fmt.Errorf("clipboard text too large")
			clipboardFailure(channel, head.ID, err)
			return err
		}
		sendDataChannelJSON(channel, map[string]any{"type": "clipboard-text", "id": head.ID, "ok": true, "text": text})
		return nil
	}
	event, err := parseInputEvent(data)
	if err != nil {
		return err
	}
	if event.kind == inputMove {
		forwardNativePointer(event.x, event.y)
	}
	if err := desktopInput.apply(event); err != nil {
		return err
	}
	return nil
}

// handleWebRTCPointer processes the unordered/unreliable pointer channel.
// Only mouse movement belongs there; clicks and keys stay on the reliable
// ordered input channel.
func handleWebRTCPointer(_ webrtcDataChannel, data []byte) error {
	event, err := parseInputEvent(data)
	if err != nil {
		return err
	}
	if event.kind != inputMove {
		return fmt.Errorf("pointer channel only accepts move events")
	}
	forwardNativePointer(event.x, event.y)
	if err := desktopInput.apply(event); err != nil {
		return err
	}
	return nil
}

func writeDesktopClipboard(text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	run := func(name string, args []string, env []string) bool {
		if _, err := exec.LookPath(name); err != nil {
			return false
		}
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Env = env
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run() == nil
	}
	if runtime.GOOS == "darwin" {
		if run("pbcopy", nil, os.Environ()) {
			return nil
		}
		return fmt.Errorf("pbcopy unavailable")
	}
	if env := discoverWaylandEnv(); env != nil && run("wl-copy", nil, env) {
		return nil
	}
	if display, auth := discoverX11(); display != "" {
		env := x11Env(display, auth)
		if run("xclip", []string{"-selection", "clipboard"}, env) {
			return nil
		}
		if run("xsel", []string{"--clipboard", "--input"}, env) {
			return nil
		}
	}
	return fmt.Errorf("no desktop clipboard tool available")
}

func readDesktopClipboard() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	read := func(name string, args []string, env []string) (string, bool) {
		if _, err := exec.LookPath(name); err != nil {
			return "", false
		}
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			return "", false
		}
		return string(out), true
	}
	if runtime.GOOS == "darwin" {
		if text, ok := read("pbpaste", nil, os.Environ()); ok {
			return text, nil
		}
		return "", fmt.Errorf("pbpaste unavailable")
	}
	if env := discoverWaylandEnv(); env != nil {
		if text, ok := read("wl-paste", []string{"--no-newline"}, env); ok {
			return text, nil
		}
	}
	if display, auth := discoverX11(); display != "" {
		env := x11Env(display, auth)
		if text, ok := read("xclip", []string{"-selection", "clipboard", "-o"}, env); ok {
			return text, nil
		}
		if text, ok := read("xsel", []string{"--clipboard", "--output"}, env); ok {
			return text, nil
		}
	}
	return "", fmt.Errorf("no desktop clipboard tool available")
}

// webrtcDataChannel is the subset of *webrtc.DataChannel used by tests.
type webrtcDataChannel interface {
	SendText(string) error
}

type uinputSink struct {
	mu         sync.Mutex
	ready      bool
	failErr    error
	failAt     time.Time
	keyboard   *uinputDevice
	pointer    *uinputDevice
	keys       map[uint16]bool
	buttons    map[int]bool
	lastX      float64
	lastY      float64
	hasPointer bool
}

func newUinputSink() *uinputSink {
	return &uinputSink{keys: map[uint16]bool{}, buttons: map[int]bool{}}
}

func (s *uinputSink) apply(event inputEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLocked(); err != nil {
		return err
	}
	switch event.kind {
	case inputMove:
		if err := s.pointer.emit(
			inputEventWire{typ: evAbs, code: absX, value: int32(math.Round(event.x * 32767))},
			inputEventWire{typ: evAbs, code: absY, value: int32(math.Round(event.y * 32767))},
		); err != nil {
			return err
		}
		s.lastX, s.lastY, s.hasPointer = event.x, event.y, true
		return nil
	case inputButton:
		code, ok := mouseButtonCodes[event.button]
		if !ok {
			return fmt.Errorf("unsupported mouse button %d", event.button)
		}
		if event.down {
			s.buttons[event.button] = true
		} else {
			delete(s.buttons, event.button)
		}
		value := int32(0)
		if event.down {
			value = 1
		}
		return s.pointer.emit(inputEventWire{typ: evKey, code: code, value: value})
	case inputWheel:
		if event.dx == 0 && event.dy == 0 {
			return nil
		}
		var events []inputEventWire
		if event.dx != 0 {
			events = append(events, inputEventWire{typ: evRel, code: relHWheel, value: int32(event.dx)})
		}
		if event.dy != 0 {
			events = append(events, inputEventWire{typ: evRel, code: relWheel, value: int32(event.dy)})
		}
		return s.pointer.emit(events...)
	case inputKey:
		if event.down {
			if s.keys[event.code] {
				return nil // remote compositor handles key repeat
			}
			s.keys[event.code] = true
		} else {
			delete(s.keys, event.code)
		}
		value := int32(0)
		if event.down {
			value = 1
		}
		return s.keyboard.emit(inputEventWire{typ: evKey, code: event.code, value: value})
	}
	return fmt.Errorf("unknown input event")
}

func (s *uinputSink) warm() {
	if err := s.ensure(); err != nil {
		fmt.Fprintf(os.Stderr, "webrtc input: %v\n", err)
	}
}

func (s *uinputSink) lastPointer() (float64, float64, bool) {
	if s == nil {
		return 0, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastX, s.lastY, s.hasPointer
}

func (s *uinputSink) ensure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensureLocked()
}

func (s *uinputSink) ensureLocked() error {
	if s.ready {
		return nil
	}
	if s.failErr != nil && time.Since(s.failAt) < 5*time.Second {
		return s.failErr
	}
	fail := func(err error) error {
		s.failErr = fmt.Errorf("%w: %v", errInputBackend, err)
		s.failAt = time.Now()
		return s.failErr
	}
	keyboard, err := newKeyboardDevice()
	if err != nil {
		return fail(err)
	}
	pointer, err := newPointerDevice()
	if err != nil {
		keyboard.destroy()
		return fail(err)
	}
	// Give libinput/compositor time to hotplug the new devices before the
	// first event is written; events written before it opens are dropped.
	time.Sleep(1500 * time.Millisecond)
	s.keyboard, s.pointer = keyboard, pointer
	s.ready = true
	s.failErr = nil
	return nil
}

// ReleaseAll lifts every held button/key, e.g. when the browser loses focus.
func (s *uinputSink) ReleaseAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return
	}
	s.ReleaseAllLocked()
}

func (s *uinputSink) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return
	}
	s.ReleaseAllLocked()
	s.keyboard.destroy()
	s.pointer.destroy()
	s.keyboard, s.pointer = nil, nil
	s.ready = false
}

func (s *uinputSink) ReleaseAllLocked() {
	if len(s.buttons) > 0 {
		var events []inputEventWire
		for button := range s.buttons {
			if code, ok := mouseButtonCodes[button]; ok {
				events = append(events, inputEventWire{typ: evKey, code: code, value: 0})
			}
		}
		_ = s.pointer.emit(events...)
		clear(s.buttons)
	}
	if len(s.keys) > 0 {
		var events []inputEventWire
		for code := range s.keys {
			events = append(events, inputEventWire{typ: evKey, code: code, value: 0})
		}
		_ = s.keyboard.emit(events...)
		clear(s.keys)
	}
}

// --- uinput -----------------------------------------------------------------

const (
	evSyn = 0
	evKey = 1
	evRel = 2
	evAbs = 3

	synReport = 0

	relHWheel = 6
	relWheel  = 8

	absX = 0
	absY = 1

	btnLeft   = 0x110
	btnRight  = 0x111
	btnMiddle = 0x112
	btnSide   = 0x113
	btnExtra  = 0x114

	propPointer = 0
)

var mouseButtonCodes = map[int]uint16{
	0: btnLeft,
	1: btnMiddle,
	2: btnRight,
	3: btnSide,
	4: btnExtra,
}

func iow(nr, size uintptr) uintptr {
	return (1 << 30) | (size << 16) | ('U' << 8) | nr
}

var (
	uiDevSetup   = iow(3, uintptr(unsafe.Sizeof(uinputSetup{})))
	uiDevCreate  = uintptr((0 << 30) | (0 << 16) | ('U' << 8) | 1)
	uiDevDestroy = uintptr((0 << 30) | (0 << 16) | ('U' << 8) | 2)
	uiAbsSetup   = iow(4, uintptr(unsafe.Sizeof(uinputAbsSetup{})))
	uiSetEvBit   = iow(100, 4)
	uiSetKeyBit  = iow(101, 4)
	uiSetRelBit  = iow(102, 4)
	uiSetAbsBit  = iow(103, 4)
	uiSetPropBit = iow(110, 4)
)

type uinputID struct {
	BusType uint16
	Vendor  uint16
	Product uint16
	Version uint16
}

type uinputSetup struct {
	ID           uinputID
	Name         [80]byte
	FFEffectsMax uint32
}

type uinputAbsSetup struct {
	Code  uint16
	_     uint16
	Value int32
	Min   int32
	Max   int32
	Fuzz  int32
	Flat  int32
	Res   int32
}

type inputEventWire struct {
	typ, code uint16
	value     int32
}

type uinputDevice struct {
	file *os.File
}

func openUinput() (*os.File, error) {
	path := "/dev/uinput"
	open := func() (*os.File, error) {
		return os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	}
	f, err := open()
	if err == nil {
		return f, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	_ = exec.Command("modprobe", "uinput").Run()
	for i := 0; i < 10; i++ {
		time.Sleep(100 * time.Millisecond)
		if f, err = open(); err == nil {
			return f, nil
		}
	}
	return nil, fmt.Errorf("open %s: %w (load the uinput kernel module)", path, err)
}

func newUinputDevice(name string, product uint16, configure func(fd uintptr) error) (*uinputDevice, error) {
	f, err := openUinput()
	if err != nil {
		return nil, err
	}
	fd := f.Fd()
	setup := uinputSetup{ID: uinputID{BusType: 0x03, Vendor: 0x1234, Product: product, Version: 1}}
	copy(setup.Name[:], name)
	if err := ioctlPtr(fd, uiDevSetup, unsafe.Pointer(&setup)); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("UI_DEV_SETUP: %w", err)
	}
	if err := configure(fd); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := ioctlInt(fd, uiDevCreate, 0); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("UI_DEV_CREATE: %w", err)
	}
	return &uinputDevice{file: f}, nil
}

func newKeyboardDevice() (*uinputDevice, error) {
	return newUinputDevice("Server Bridge Keyboard", 0x5678, func(fd uintptr) error {
		if err := ioctlInt(fd, uiSetEvBit, evKey); err != nil {
			return fmt.Errorf("UI_SET_EVBIT EV_KEY: %w", err)
		}
		seen := map[uint16]bool{}
		for _, code := range keyCodeMap {
			if seen[code] {
				continue
			}
			seen[code] = true
			if err := ioctlInt(fd, uiSetKeyBit, int(code)); err != nil {
				return fmt.Errorf("UI_SET_KEYBIT %d: %w", code, err)
			}
		}
		return nil
	})
}

func newPointerDevice() (*uinputDevice, error) {
	return newUinputDevice("Server Bridge Pointer", 0x5679, func(fd uintptr) error {
		if err := ioctlInt(fd, uiSetEvBit, evKey); err != nil {
			return fmt.Errorf("UI_SET_EVBIT EV_KEY: %w", err)
		}
		for _, code := range mouseButtonCodes {
			if err := ioctlInt(fd, uiSetKeyBit, int(code)); err != nil {
				return fmt.Errorf("UI_SET_KEYBIT %d: %w", code, err)
			}
		}
		if err := ioctlInt(fd, uiSetEvBit, evRel); err != nil {
			return fmt.Errorf("UI_SET_EVBIT EV_REL: %w", err)
		}
		for _, code := range []int{relHWheel, relWheel} {
			if err := ioctlInt(fd, uiSetRelBit, code); err != nil {
				return fmt.Errorf("UI_SET_RELBIT %d: %w", code, err)
			}
		}
		if err := ioctlInt(fd, uiSetEvBit, evAbs); err != nil {
			return fmt.Errorf("UI_SET_EVBIT EV_ABS: %w", err)
		}
		for _, code := range []uint16{absX, absY} {
			if err := ioctlInt(fd, uiSetAbsBit, int(code)); err != nil {
				return fmt.Errorf("UI_SET_ABSBIT %d: %w", code, err)
			}
			abs := uinputAbsSetup{Code: code, Min: 0, Max: 32767}
			if err := ioctlPtr(fd, uiAbsSetup, unsafe.Pointer(&abs)); err != nil {
				return fmt.Errorf("UI_ABS_SETUP %d: %w", code, err)
			}
		}
		if err := ioctlInt(fd, uiSetPropBit, propPointer); err != nil {
			return fmt.Errorf("UI_SET_PROPBIT: %w", err)
		}
		return nil
	})
}

func (d *uinputDevice) emit(events ...inputEventWire) error {
	if d == nil || d.file == nil {
		return errInputBackend
	}
	if len(events) == 0 {
		return nil
	}
	events = append(events, inputEventWire{typ: evSyn, code: synReport, value: 0})
	for _, event := range events {
		buf := encodeInputEvents([]inputEventWire{event})
		if _, err := d.file.Write(buf); err != nil {
			return fmt.Errorf("%w: write uinput: %v", errInputBackend, err)
		}
	}
	return nil
}

func (d *uinputDevice) destroy() {
	if d == nil || d.file == nil {
		return
	}
	_ = ioctlInt(d.file.Fd(), uiDevDestroy, 0)
	_ = d.file.Close()
	d.file = nil
}

// struct input_event is timeval + u16 type + u16 code + s32 value. timeval is
// two int64 on 64-bit Linux and two int32 on 32-bit Linux; zero timestamps are
// accepted by uinput (the input core fills them in).
func encodeInputEvents(events []inputEventWire) []byte {
	timevalSize := int(unsafe.Sizeof(syscall.Timeval{}))
	size := timevalSize + 8
	buf := make([]byte, 0, len(events)*size)
	for _, event := range events {
		start := len(buf)
		buf = append(buf, make([]byte, size)...)
		binary.LittleEndian.PutUint16(buf[start+timevalSize:], event.typ)
		binary.LittleEndian.PutUint16(buf[start+timevalSize+2:], event.code)
		binary.LittleEndian.PutUint32(buf[start+timevalSize+4:], uint32(event.value))
	}
	return buf
}

func ioctlInt(fd, request uintptr, value int) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(value))
	if errno != 0 {
		return errno
	}
	return nil
}

func ioctlPtr(fd, request uintptr, pointer unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(pointer))
	if errno != 0 {
		return errno
	}
	return nil
}

// keyCodeMap maps browser KeyboardEvent.code (physical key) to Linux evdev.
var keyCodeMap = map[string]uint16{
	"Escape": 1, "Digit1": 2, "Digit2": 3, "Digit3": 4, "Digit4": 5,
	"Digit5": 6, "Digit6": 7, "Digit7": 8, "Digit8": 9, "Digit9": 10,
	"Digit0": 11, "Minus": 12, "Equal": 13, "Backspace": 14, "Tab": 15,
	"KeyQ": 16, "KeyW": 17, "KeyE": 18, "KeyR": 19, "KeyT": 20,
	"KeyY": 21, "KeyU": 22, "KeyI": 23, "KeyO": 24, "KeyP": 25,
	"BracketLeft": 26, "BracketRight": 27, "Enter": 28, "ControlLeft": 29,
	"KeyA": 30, "KeyS": 31, "KeyD": 32, "KeyF": 33, "KeyG": 34,
	"KeyH": 35, "KeyJ": 36, "KeyK": 37, "KeyL": 38, "Semicolon": 39,
	"Quote": 40, "Backquote": 41, "ShiftLeft": 42, "Backslash": 43,
	"KeyZ": 44, "KeyX": 45, "KeyC": 46, "KeyV": 47, "KeyB": 48,
	"KeyN": 49, "KeyM": 50, "Comma": 51, "Period": 52, "Slash": 53,
	"ShiftRight": 54, "NumpadMultiply": 55, "AltLeft": 56, "Space": 57,
	"CapsLock": 58, "F1": 59, "F2": 60, "F3": 61, "F4": 62, "F5": 63,
	"F6": 64, "F7": 65, "F8": 66, "F9": 67, "F10": 68, "NumLock": 69,
	"ScrollLock": 70, "Numpad7": 71, "Numpad8": 72, "Numpad9": 73,
	"NumpadSubtract": 74, "Numpad4": 75, "Numpad5": 76, "Numpad6": 77,
	"NumpadAdd": 78, "Numpad1": 79, "Numpad2": 80, "Numpad3": 81,
	"Numpad0": 82, "NumpadDecimal": 83, "IntlBackslash": 86, "F11": 87,
	"F12": 88, "IntlRo": 89, "Convert": 92, "KanaMode": 93, "NonConvert": 94,
	"NumpadEnter": 96, "ControlRight": 97, "NumpadDivide": 98,
	"PrintScreen": 99, "AltRight": 100, "Home": 102, "ArrowUp": 103,
	"PageUp": 104, "ArrowLeft": 105, "ArrowRight": 106, "End": 107,
	"ArrowDown": 108, "PageDown": 109, "Insert": 110, "Delete": 111,
	"AudioVolumeMute": 113, "AudioVolumeDown": 114, "AudioVolumeUp": 115,
	"Power": 116, "NumpadEqual": 117, "Pause": 119, "NumpadComma": 121,
	"Lang1": 122, "Lang2": 123, "IntlYen": 124, "MetaLeft": 125,
	"OSLeft": 125, "MetaRight": 126, "OSRight": 126, "ContextMenu": 139,
	"Help": 138, "Sleep": 142, "WakeUp": 143,
	"NumpadParenLeft": 179, "NumpadParenRight": 180,
	"F13": 183, "F14": 184, "F15": 185, "F16": 186, "F17": 187,
	"F18": 188, "F19": 189, "F20": 190, "F21": 191, "F22": 192,
	"F23": 193, "F24": 194,
	"MediaPlayPause": 164, "MediaStop": 166, "MediaTrackNext": 163,
	"MediaTrackPrevious": 165, "MediaPlay": 207, "MediaPause": 201,
	"MediaRecord": 167, "MediaRewind": 168, "MediaFastForward": 208,
	"LaunchMail": 155, "BrowserBack": 158, "BrowserForward": 159,
	"Eject": 161, "BrowserHome": 172, "BrowserRefresh": 173,
	"BrowserSearch": 217, "BrowserFavorites": 364, "BrowserStop": 128,
	"LaunchApp1": 148, "LaunchApp2": 149, "LaunchMediaPlayer": 226,
	"Undo": 131, "Redo": 182, "Cut": 137, "Copy": 133, "Paste": 135,
	"Find": 136, "Open": 134, "Props": 130, "Select": 141, "Again": 129,
	"ZoomIn": 418, "ZoomOut": 419, "FullScreen": 372,
	"BrightnessDown": 224, "BrightnessUp": 225,
}

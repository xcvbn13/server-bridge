import { useEffect, useRef, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import RFB from '@novnc/novnc'
import { api, type Device, type Latency } from '../api'
import ThemeToggle from '../components/ThemeToggle'
import Version from '../components/Version'
import GitHubLink from '../components/GitHubLink'
import Icon from '../components/Icons'
import { copyText } from '../clipboard'

type DesktopTransport = 'vnc' | 'webrtc'

// Primary transport switch. Set to 'webrtc' to restore WebRTC-first playback;
// the other transport is used as fallback.
const PRIMARY_TRANSPORT: DesktopTransport = 'vnc'

// Map a browser client coordinate onto the letterboxed remote video frame.
function remotePoint(video: HTMLVideoElement, clientX: number, clientY: number) {
  const vw = video.videoWidth
  const vh = video.videoHeight
  const rect = video.getBoundingClientRect()
  if (!vw || !vh || !rect.width || !rect.height) return null
  const scale = Math.min(rect.width / vw, rect.height / vh)
  const w = vw * scale
  const h = vh * scale
  const left = rect.left + (rect.width - w) / 2
  const top = rect.top + (rect.height - h) / 2
  const x = (clientX - left) / w
  const y = (clientY - top) / h
  return { x: Math.min(1, Math.max(0, x)), y: Math.min(1, Math.max(0, y)) }
}

export default function DeviceView() {
  const { id } = useParams()
  const [device, setDevice] = useState<Device | null>(null)
  const [status, setStatus] = useState('loading')
  const [transport, setTransport] = useState<DesktopTransport>(PRIMARY_TRANSPORT)
  const [latency, setLatency] = useState<Latency | null>(null)
  const [clipboard, setClipboard] = useState('')
  const [note, setNote] = useState('')
  const [quality, setQuality] = useState(9)
  const [scaled, setScaled] = useState(true)
  const [full, setFull] = useState(false)
  const pageRef = useRef<HTMLDivElement>(null)
  const screen = useRef<HTMLDivElement>(null)
  const rfbRef = useRef<any>(null)
  const peerRef = useRef<RTCPeerConnection | null>(null)
  const signalRef = useRef<WebSocket | null>(null)
  const inputRef = useRef<RTCDataChannel | null>(null)
  const sendSignalRef = useRef<((message: Record<string, unknown>) => void) | null>(null)
  const qualityTimer = useRef<number | undefined>(undefined)
  const pressedKeys = useRef<Set<string>>(new Set())
  const pressedButtons = useRef<Set<number>>(new Set())
  const videoRef = useRef<HTMLVideoElement | null>(null)
  const qualityRef = useRef(quality)
  const refreshTimer = useRef<number | undefined>(undefined)
  const scaledRef = useRef(scaled)
  const lastSyncedClipboard = useRef('')
  const lastLocalClipboard = useRef('')
  const noteTimer = useRef<number | undefined>(undefined)

  function flashNote(message: string) {
    setNote(message)
    window.clearTimeout(noteTimer.current)
    noteTimer.current = window.setTimeout(() => setNote(''), 1500)
  }

  function pushClipboardText(text: string) {
    if (!text) return false
    const rfb = rfbRef.current
    if (rfb) {
      if (rfb._rfbConnectionState && rfb._rfbConnectionState !== 'connected') return false
      rfb.clipboardPasteFrom(text)
      return true
    }
    const channel = inputRef.current
    if (channel?.readyState === 'open') {
      try {
        channel.send(JSON.stringify({ type: 'clipboard', text }))
        return true
      } catch {
        return false
      }
    }
    return false
  }

  async function syncLocalClipboard(force = false, announce = false) {
    try {
      const text = await navigator.clipboard.readText()
      if (!text) {
        if (announce) flashNote('clipboard empty')
        return false
      }
      if (!force && text === lastLocalClipboard.current) {
        if (announce) flashNote('pasted')
        return true
      }
      if (text === lastSyncedClipboard.current) {
        lastLocalClipboard.current = text
        if (announce) flashNote('pasted')
        return true
      }
      if (!pushClipboardText(text)) {
        if (announce) flashNote('not connected')
        return false
      }
      lastSyncedClipboard.current = text
      lastLocalClipboard.current = text
      if (announce) flashNote('pasted')
      return true
    } catch {
      if (announce) flashNote('clipboard blocked')
      return false
    }
  }

  function sendPasteShortcut(shift = false) {
    const rfb = rfbRef.current
    if (rfb) {
      if (rfb._rfbConnectionState && rfb._rfbConnectionState !== 'connected') return false
      if (typeof rfb.sendKey !== 'function') return false
      rfb.sendKey(0xffe3, 'ControlLeft', true)
      if (shift) rfb.sendKey(0xffe1, 'ShiftLeft', true)
      rfb.sendKey(0x0076, 'KeyV', true)
      rfb.sendKey(0x0076, 'KeyV', false)
      if (shift) rfb.sendKey(0xffe1, 'ShiftLeft', false)
      rfb.sendKey(0xffe3, 'ControlLeft', false)
      return true
    }
    const channel = inputRef.current
    if (channel?.readyState === 'open') {
      try {
        const sendKey = (code: string, down: boolean) => channel.send(JSON.stringify({ type: 'key', code, down }))
        sendKey('ControlLeft', true)
        if (shift) sendKey('ShiftLeft', true)
        sendKey('KeyV', true)
        sendKey('KeyV', false)
        if (shift) sendKey('ShiftLeft', false)
        sendKey('ControlLeft', false)
        return true
      } catch {
        return false
      }
    }
    return false
  }

  function schedulePasteShortcut(shift = false) {
    const rfb = rfbRef.current
    // Extended VNC clipboard needs Notify -> Request -> Provide roundtrip
    // before the remote app can paste the new text.
    const extended = Boolean(rfb?._clipboardServerCapabilitiesActions?.[1 << 27])
    window.setTimeout(() => sendPasteShortcut(shift), extended ? 250 : 0)
  }

  async function pasteLocalToRemote(shift = false, announce = true) {
    try {
      const text = await navigator.clipboard.readText()
      if (!text) {
        if (announce) flashNote('clipboard empty')
        return false
      }
      if (!pushClipboardText(text)) {
        if (announce) flashNote('not connected')
        return false
      }
      lastSyncedClipboard.current = text
      lastLocalClipboard.current = text
      schedulePasteShortcut(shift)
      if (announce) flashNote('pasted')
      return true
    } catch {
      if (announce) flashNote('clipboard blocked')
      return false
    }
  }

  function focusRemote() {
    if (videoRef.current) videoRef.current.focus({ preventScroll: true })
    else rfbRef.current?.focus?.()
  }

  async function lockKeyboard() {
    const kb = (navigator as any).keyboard
    if (!kb?.lock) return
    try {
      await kb.lock()
    } catch {
      try {
        await kb.lock(['MetaLeft', 'MetaRight', 'Escape', 'Tab', 'AltLeft', 'AltRight', 'F11'])
      } catch {
        /* Keyboard Lock unsupported or denied */
      }
    }
  }

  // Keep the device status fresh so an agent that comes back triggers a connect.
  useEffect(() => {
    let cancelled = false
    const load = () =>
      api<Device[]>('/api/devices')
        .then((list) => {
          if (cancelled) return
          const d = list.find((x) => x.id === id) || null
          setDevice(d)
          if (!d) setStatus('not found')
          else if (!d.online) setStatus('offline')
        })
        .catch((e) => !cancelled && setStatus((e as Error).message))
    load()
    const t = setInterval(load, 5000)
    return () => {
      cancelled = true
      clearInterval(t)
    }
  }, [id])

  useEffect(() => {
    if (!device?.online || !id) return
    api<Latency>(`/api/devices/${id}/latency`).then(setLatency).catch(() => setLatency(null))
  }, [device?.online, id])

  useEffect(() => {
    if (!device?.online || !screen.current || !id) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let connected = false
    let closingInput = false
    let vncAttempts = 0
    const host = screen.current

    const sendInput = (message: Record<string, unknown>) => {
      const channel = inputRef.current
      if (channel?.readyState === 'open') channel.send(JSON.stringify(message))
    }
    const releaseInput = () => {
      for (const code of pressedKeys.current) sendInput({ type: 'key', code, down: false })
      for (const button of pressedButtons.current) sendInput({ type: 'button', button, down: false })
      pressedKeys.current.clear()
      pressedButtons.current.clear()
    }
    const closeInput = () => {
      closingInput = true
      releaseInput()
      inputRef.current?.close()
      inputRef.current = null
    }
    const clearTimer = () => {
      if (timer) {
        clearTimeout(timer)
        timer = undefined
      }
    }
    window.addEventListener('blur', releaseInput)

    const teardown = () => {
      clearTimer()
      closeInput()
      const rfb = rfbRef.current
      rfbRef.current = null
      rfb?.disconnect()
      videoRef.current?.pause()
      videoRef.current = null
      signalRef.current?.close()
      signalRef.current = null
      peerRef.current?.close()
      peerRef.current = null
      sendSignalRef.current = null
      host.replaceChildren()
      connected = false
    }

    const connectTransport = (kind: DesktopTransport, reason = '', isFallback = false) => {
      if (stopped) return
      teardown()
      if (kind === 'webrtc') {
        connectWebRTC(reason).catch((e) => {
          if (stopped) return
          connectTransport('vnc', `WebRTC failed: ${(e as Error).message} — using VNC fallback`, true)
        })
      } else {
        connectVNC(reason, isFallback)
      }
    }

    const connectVNC = (reason = '', isFallback = false) => {
      if (stopped) return
      clearTimer()
      connected = false
      setTransport('vnc')
      setStatus(reason || 'connecting VNC')
      host.replaceChildren()
      const proto = location.protocol === 'https:' ? 'wss' : 'ws'
      const rfb: any = new RFB(host, `${proto}://${location.host}/api/devices/${id}/vnc`)
      rfbRef.current = rfb
      let opened = false
      rfb.scaleViewport = scaledRef.current
      rfb.qualityLevel = qualityRef.current - 1
      rfb.compressionLevel = 10 - qualityRef.current
      rfb.addEventListener('connect', () => {
        if (stopped || rfbRef.current !== rfb) return
        opened = true
        connected = true
        vncAttempts = 0
        clearTimer()
        setTransport('vnc')
        setStatus('VNC connected')
        requestAnimationFrame(() => {
          if (!stopped && rfbRef.current === rfb) rfb.scaleViewport = scaledRef.current
        })
        rfb.focus?.()
        void syncLocalClipboard()
      })
      rfb.addEventListener('clipboard', (e: any) => {
        const text = e.detail?.text ?? ''
        setClipboard(text)
        lastSyncedClipboard.current = text
        if (text) {
          void copyText(text).then((ok) => {
            if (ok) {
              lastLocalClipboard.current = text
              flashNote('remote copied')
            }
          })
        }
      })
      const handleDisconnect = (label: string) => {
        if (stopped || rfbRef.current !== rfb) return
        rfbRef.current = null
        connected = false
        clearTimer()
        if (!opened && !isFallback && PRIMARY_TRANSPORT === 'vnc') {
          vncAttempts++
          if (vncAttempts >= 2) {
            vncAttempts = 0
            connectTransport('webrtc', 'VNC unavailable, using WebRTC fallback', true)
            return
          }
        }
        timer = setTimeout(() => connectVNC(label && !opened ? label : '', isFallback), 2000)
      }
      rfb.addEventListener('disconnect', (e: any) => {
        handleDisconnect(e.detail?.clean ? '' : 'VNC disconnected')
      })
      timer = setTimeout(() => {
        if (stopped || rfbRef.current !== rfb || opened) return
        handleDisconnect('VNC connect timeout')
        try {
          rfb.disconnect()
        } catch {
          /* already closed */
        }
      }, 8000)
    }

    const connectWebRTC = async (reason = '') => {
      if (stopped) return
      clearTimer()
      closingInput = false
      connected = false
      setStatus(reason || 'connecting WebRTC')
      const proto = location.protocol === 'https:' ? 'wss' : 'ws'
      const signal = new WebSocket(`${proto}://${location.host}/api/devices/${id}/webrtc`)
      signalRef.current = signal
      sendSignalRef.current = (message) => {
        if (signal.readyState === WebSocket.OPEN) signal.send(JSON.stringify(message))
      }
      const pc = new RTCPeerConnection()
      peerRef.current = pc
      const video = document.createElement('video')
      video.autoplay = true
      video.playsInline = true
      video.muted = true
      video.tabIndex = 0
      video.style.cssText = 'width:100%;height:100%;object-fit:contain;display:block;outline:none;user-select:none;touch-action:none;cursor:none'
      host.replaceChildren(video)
      videoRef.current = video

      const fallback = (why = 'WebRTC failed, using VNC fallback') => {
        if (stopped || peerRef.current !== pc) return
        connectTransport('vnc', why, true)
      }

      const channel = pc.createDataChannel('input', { ordered: true })
      inputRef.current = channel
      channel.onmessage = (event) => {
        try {
          const message = JSON.parse(String(event.data))
          if (message?.type === 'error') {
            fallback(`WebRTC input failed: ${message.error || 'unknown error'} — using VNC fallback`)
          }
        } catch {
          /* ignore malformed agent message */
        }
      }
      channel.onclose = () => {
        if (!closingInput && !stopped && !rfbRef.current && peerRef.current === pc) {
          fallback('WebRTC input closed, using VNC fallback')
        }
      }

      let lastMove = 0
      const sendMove = (clientX: number, clientY: number, force = false) => {
        const point = remotePoint(video, clientX, clientY)
        if (!point) return
        const now = performance.now()
        if (!force && now - lastMove < 10) return
        lastMove = now
        sendInput({ type: 'move', x: point.x, y: point.y })
      }
      video.addEventListener('pointerdown', (e) => {
        if ((e.pointerType === 'touch' && !e.isPrimary) || e.button < 0 || e.button > 4) return
        e.preventDefault()
        video.focus({ preventScroll: true })
        try {
          video.setPointerCapture(e.pointerId)
        } catch {
          /* pointer capture unavailable */
        }
        sendMove(e.clientX, e.clientY, true)
        pressedButtons.current.add(e.button)
        sendInput({ type: 'button', button: e.button, down: true })
      })
      video.addEventListener('pointermove', (e) => sendMove(e.clientX, e.clientY))
      video.addEventListener('pointerup', (e) => {
        if (e.pointerType === 'touch' && !e.isPrimary) return
        e.preventDefault()
        if (pressedButtons.current.delete(e.button)) {
          sendInput({ type: 'button', button: e.button, down: false })
        }
      })
      video.addEventListener('pointercancel', () => {
        releaseInput()
      })
      video.addEventListener('contextmenu', (e) => e.preventDefault())
      let wheelX = 0
      let wheelY = 0
      video.addEventListener(
        'wheel',
        (e) => {
          e.preventDefault()
          sendMove(e.clientX, e.clientY, true)
          let dx = e.deltaX
          let dy = e.deltaY
          if (e.deltaMode === 1) {
            /* lines: one notch each */
          } else if (e.deltaMode === 2) {
            dx *= 10
            dy *= 10
          } else {
            dx /= 100
            dy /= 100
          }
          wheelX += dx
          wheelY -= dy
          const sx = Math.trunc(wheelX)
          const sy = Math.trunc(wheelY)
          if (!sx && !sy) return
          wheelX -= sx
          wheelY -= sy
          sendInput({
            type: 'wheel',
            dx: Math.max(-100, Math.min(100, sx)),
            dy: Math.max(-100, Math.min(100, sy)),
          })
        },
        { passive: false },
      )
      video.addEventListener('keydown', (e) => {
        e.preventDefault()
        e.stopPropagation()
        if (!e.code) return
        if (e.repeat || pressedKeys.current.has(e.code)) return
        pressedKeys.current.add(e.code)
        sendInput({ type: 'key', code: e.code, down: true })
      })
      video.addEventListener('keyup', (e) => {
        e.preventDefault()
        e.stopPropagation()
        if (!pressedKeys.current.delete(e.code)) return
        sendInput({ type: 'key', code: e.code, down: false })
      })
      video.addEventListener('blur', releaseInput)

      const markConnected = () => {
        if (stopped || connected || rfbRef.current || peerRef.current !== pc) return
        if (video.readyState < 2 || video.videoWidth <= 0 || video.videoHeight <= 0) return
        connected = true
        clearTimer()
        setTransport('webrtc')
        setStatus('WebRTC connected')
        video.focus({ preventScroll: true })
        void syncLocalClipboard(true)
      }
      video.addEventListener('loadeddata', markConnected)
      video.addEventListener('resize', markConnected)
      pc.ontrack = (event) => {
        if (peerRef.current !== pc) return
        video.srcObject = event.streams[0]
        video.play().catch(() => {})
        clearTimer()
        timer = setTimeout(() => fallback('WebRTC has no video frames, using VNC fallback'), 5000)
      }
      pc.onicecandidate = (event) => {
        if (peerRef.current === pc && event.candidate && signal.readyState === WebSocket.OPEN) {
          signal.send(JSON.stringify({ type: 'candidate', candidate: JSON.stringify(event.candidate) }))
        }
      }
      pc.oniceconnectionstatechange = () => {
        if (['failed', 'closed', 'disconnected'].includes(pc.iceConnectionState)) fallback()
      }
      signal.onmessage = async (event) => {
        if (stopped || signalRef.current !== signal) return
        const message = JSON.parse(event.data)
        if (message.type === 'error') {
          fallback(`WebRTC failed: ${message.error} — using VNC fallback`)
          return
        }
        if (message.type === 'answer') await pc.setRemoteDescription({ type: 'answer', sdp: message.sdp })
        if (message.type === 'candidate') await pc.addIceCandidate(JSON.parse(message.candidate))
      }
      signal.onerror = () => fallback()
      signal.onclose = () => {
        if (signalRef.current === signal && !connected) fallback()
      }
      signal.onopen = async () => {
        if (stopped || signalRef.current !== signal) return
        pc.addTransceiver('video', { direction: 'recvonly' })
        sendSignalRef.current?.({ type: 'quality', quality: qualityRef.current })
        const offer = await pc.createOffer()
        await pc.setLocalDescription(offer)
        signal.send(JSON.stringify({ type: 'offer', sdp: offer.sdp }))
      }
      timer = setTimeout(() => fallback(), 5000)
    }

    connectTransport(PRIMARY_TRANSPORT)

    return () => {
      stopped = true
      window.removeEventListener('blur', releaseInput)
      teardown()
    }
  }, [device?.online, id])

  useEffect(() => {
    const kb = (navigator as any).keyboard
    // In fullscreen, stop keys from acting on the local OS/browser: Meta/Win,
    // Alt+Tab, Alt+F4, Ctrl+W/T/N/L/P, F11/F12, Escape, etc. Keyboard Lock
    // redirects OS-reserved keys to the page; preventDefault is the fallback
    // and lets noVNC still receive the key event.
    const blockLocal = (e: KeyboardEvent) => {
      if (document.fullscreenElement) e.preventDefault()
    }
    const relock = () => {
      if (document.fullscreenElement) void lockKeyboard()
    }
    const onFs = () => {
      const active = Boolean(document.fullscreenElement)
      setFull(active)
      if (active) {
        void lockKeyboard()
        document.addEventListener('pointerdown', relock, true)
        focusRemote()
        requestAnimationFrame(() => {
          if (rfbRef.current) rfbRef.current.scaleViewport = scaledRef.current
        })
        void syncLocalClipboard(true)
      } else {
        kb?.unlock?.()
        document.removeEventListener('pointerdown', relock, true)
      }
    }
    window.addEventListener('keydown', blockLocal, true)
    window.addEventListener('keyup', blockLocal, true)
    window.addEventListener('keypress', blockLocal, true)
    document.addEventListener('fullscreenchange', onFs)
    return () => {
      document.removeEventListener('fullscreenchange', onFs)
      window.removeEventListener('keydown', blockLocal, true)
      window.removeEventListener('keyup', blockLocal, true)
      window.removeEventListener('keypress', blockLocal, true)
      document.removeEventListener('pointerdown', relock, true)
      kb?.unlock?.()
    }
  }, [])

  useEffect(() => {
    const onPaste = (e: ClipboardEvent) => {
      const active = Boolean(document.fullscreenElement) || screen.current?.contains(e.target as Node)
      if (!active) return
      const text = e.clipboardData?.getData('text/plain') ?? ''
      if (!text) return
      e.preventDefault()
      e.stopPropagation()
      if (pushClipboardText(text)) {
        lastSyncedClipboard.current = text
        lastLocalClipboard.current = text
        schedulePasteShortcut(false)
        flashNote('pasted')
      }
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (!(e.ctrlKey || e.metaKey) || e.altKey || e.code !== 'KeyV' || e.repeat) return
      const active = Boolean(document.fullscreenElement) || screen.current?.contains(e.target as Node)
      if (!active) return
      e.preventDefault()
      e.stopImmediatePropagation()
      void pasteLocalToRemote(e.shiftKey, true)
    }
    const onPointerDown = (e: PointerEvent) => {
      if (screen.current?.contains(e.target as Node)) void syncLocalClipboard()
    }
    const onFocus = () => void syncLocalClipboard()
    document.addEventListener('paste', onPaste, true)
    window.addEventListener('keydown', onKeyDown, true)
    document.addEventListener('pointerdown', onPointerDown, true)
    window.addEventListener('focus', onFocus)
    return () => {
      document.removeEventListener('paste', onPaste, true)
      window.removeEventListener('keydown', onKeyDown, true)
      document.removeEventListener('pointerdown', onPointerDown, true)
      window.removeEventListener('focus', onFocus)
    }
  }, [])

  async function toggleFullscreen() {
    if (document.fullscreenElement) {
      await document.exitFullscreen()
      return
    }
    try {
      // keyboardLock: "browser" lets the page receive Meta/Win and other
      // system shortcuts in fullscreen on browsers that support the option.
      await pageRef.current?.requestFullscreen({ keyboardLock: 'browser', navigationUI: 'hide' } as any)
    } catch {
      try {
        await pageRef.current?.requestFullscreen()
      } catch {
        return
      }
    }
    // Must be called while fullscreen and inside the click's user gesture.
    await lockKeyboard()
  }

  useEffect(() => {
    return () => {
      window.clearTimeout(refreshTimer.current)
      window.clearTimeout(qualityTimer.current)
      window.clearTimeout(noteTimer.current)
    }
  }, [])

  function applyQuality(q: number) {
    setQuality(q)
    qualityRef.current = q
    if (transport === 'webrtc') {
      window.clearTimeout(qualityTimer.current)
      qualityTimer.current = window.setTimeout(() => sendSignalRef.current?.({ type: 'quality', quality: q }), 150)
    }
    const rfb = rfbRef.current
    if (rfb) {
      rfb.qualityLevel = q - 1
      rfb.compressionLevel = 10 - q
      // SetEncodings alone does not repaint regions that are not damaged, so
      // ask the server for a full non-incremental update once the slider rests.
      window.clearTimeout(refreshTimer.current)
      refreshTimer.current = window.setTimeout(() => {
        const r = rfbRef.current
        if (!r?._sock) return
        try {
          RFB.messages.fbUpdateRequest(r._sock, false, 0, 0, r._fbWidth || 4096, r._fbHeight || 4096)
        } catch {
          /* socket closed */
        }
      }, 250)
    }
  }

  function toggleScale() {
    const next = !scaled
    setScaled(next)
    scaledRef.current = next
    if (rfbRef.current) rfbRef.current.scaleViewport = next
  }

  async function copyFromRemote() {
    const ok = await copyText(clipboard)
    if (ok) {
      lastSyncedClipboard.current = clipboard
      lastLocalClipboard.current = clipboard
      flashNote('copied')
    } else {
      flashNote('clipboard blocked')
    }
  }

  async function pasteToRemote() {
    const ok = await pasteLocalToRemote(false, true)
    if (ok) focusRemote()
  }

  return (
    <div className="page device-page" ref={pageRef}>
      <header className="bar">
        <Link to="/" className="bar-link"><Icon name="arrow-left" size={16} />Back</Link>
        <strong className="bar-title">{device?.name ?? 'Device'}</strong>
        <div className="spacer" />
        <ThemeToggle />
        <GitHubLink />
        <Version />
        <button className="ghost" onClick={toggleScale} title="Scale remote screen to fit">
          {scaled ? 'Scaled' : '1:1'}
        </button>
        <button
          className="ghost"
          onClick={toggleFullscreen}
          title={full ? 'Exit fullscreen (local shortcuts are captured)' : 'Fullscreen with local shortcuts captured'}
        >
          {full ? 'Exit fullscreen' : 'Fullscreen'}
        </button>
        <label className="range" title="1 = least bandwidth, 10 = sharpest">
          Quality <input type="range" min={1} max={10} value={quality} onChange={(e) => applyQuality(Number(e.target.value))} />
          <span className="muted">{quality}</span>
        </label>
        <button className="ghost" disabled={!clipboard} onClick={copyFromRemote} title="Copy the remote clipboard">
          Copy
        </button>
        <button className="ghost" onClick={pasteToRemote} title="Send the local clipboard to the remote">
          Paste
        </button>
        <Link to={`/devices/${id}/terminal`} className="bar-link"><Icon name="terminal" size={15} />Terminal</Link>
        <Link to={`/devices/${id}/files`} className="bar-link"><Icon name="folder" size={15} />Files</Link>
        <span className="bar-status">{note || status}{latency && ` · server→agent ${latency.server_agent_ms}ms`}{` · ${transport}`}</span>
      </header>
      <div className="screen" ref={screen} />
      {full && (
        <div className="desk-overlay">
          <button type="button" className="desk-btn" disabled={!clipboard} onClick={copyFromRemote}>
            Copy remote
          </button>
          <button type="button" className="desk-btn" onClick={pasteToRemote}>
            Paste local
          </button>
          <button type="button" className="desk-btn" onClick={toggleFullscreen}>
            Exit fullscreen
          </button>
        </div>
      )}
      {full && note && <div className="desk-toast" role="status">{note}</div>}
    </div>
  )
}

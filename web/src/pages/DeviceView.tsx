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
type PasteMode = 'app' | 'terminal' | 'insert'

type ClientConfig = { webrtc_primary: boolean; force_vnc: boolean; force_turn: boolean }
type WebRTCCapabilities = {
  protocol: number
  video_codecs?: string[]
  data_channels?: boolean
  unreliable_move?: boolean
  clipboard?: boolean
  clipboard_get?: boolean
  ice_restart?: boolean
  stats?: boolean
}
type WebRTCStats = {
  rttMs: number
  lossPct: number
  bitrateKbps: number
  framesDropped: number
  candidate: string
}

// Extended VNC clipboard sends Provide only after the server asks for it.
// Track that moment so paste shortcuts are sent after the remote clipboard has
// actually been updated.
const clipboardWaiters = new WeakMap<object, Array<() => void>>()
function hookExtendedClipboardProvide() {
  const messages = (RFB as any).messages
  if (!messages || typeof messages.extendedClipboardProvide !== 'function' || messages.__sbHooked) return
  const original = messages.extendedClipboardProvide
  messages.extendedClipboardProvide = function (sock: object, formats: unknown, data: unknown) {
    const result = original.call(this, sock, formats, data)
    const waiters = clipboardWaiters.get(sock)
    if (waiters) {
      clipboardWaiters.delete(sock)
      for (const resolve of waiters) resolve()
    }
    return result
  }
  messages.__sbHooked = true
}
hookExtendedClipboardProvide()

function waitForClipboardProvide(sock: object): Promise<void> {
  return new Promise((resolve) => {
    let timer = 0
    let done = false
    const finish = () => {
      if (done) return
      done = true
      window.clearTimeout(timer)
      resolve()
    }
    const waiters = clipboardWaiters.get(sock) || []
    waiters.push(finish)
    clipboardWaiters.set(sock, waiters)
    timer = window.setTimeout(finish, 2000)
  })
}

function editableTarget(target: EventTarget | null) {
  return target instanceof HTMLElement && Boolean(target.closest('input, textarea, [contenteditable="true"]'))
}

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
  const [transport, setTransport] = useState<DesktopTransport>('webrtc')
  const [primaryTransport, setPrimaryTransport] = useState<DesktopTransport>('webrtc')
  const [forceVnc, setForceVnc] = useState(false)
  const [clientConfigReady, setClientConfigReady] = useState(false)
  const [latency, setLatency] = useState<Latency | null>(null)
  const [clipboard, setClipboard] = useState('')
  const [pasteHelp, setPasteHelp] = useState(false)
  const [pasteDraft, setPasteDraft] = useState('')
  const [note, setNote] = useState('')
  const [quality, setQuality] = useState(9)
  const [fps, setFps] = useState(60)
  const [captureScale, setCaptureScale] = useState(100)
  const [rtcStats, setRtcStats] = useState<WebRTCStats | null>(null)
  const [scaled, setScaled] = useState(true)
  const [full, setFull] = useState(false)
  const pageRef = useRef<HTMLDivElement>(null)
  const screen = useRef<HTMLDivElement>(null)
  const rfbRef = useRef<any>(null)
  const peerRef = useRef<RTCPeerConnection | null>(null)
  const signalRef = useRef<WebSocket | null>(null)
  const inputRef = useRef<RTCDataChannel | null>(null)
  const pointerRef = useRef<RTCDataChannel | null>(null)
  const capabilitiesRef = useRef<WebRTCCapabilities | null>(null)
  const stopWebRTCLocalRef = useRef<(() => void) | null>(null)
  const clipboardWaiters = useRef<Map<string, { resolve: (message: any) => void; timer: number }>>(new Map())
  const clipboardReqID = useRef(0)
  const sendSignalRef = useRef<((message: Record<string, unknown>) => void) | null>(null)
  const qualityTimer = useRef<number | undefined>(undefined)
  const pressedKeys = useRef<Set<string>>(new Set())
  const pressedButtons = useRef<Set<number>>(new Set())
  const videoRef = useRef<HTMLVideoElement | null>(null)
  const qualityRef = useRef(quality)
  const fpsRef = useRef(fps)
  const captureScaleRef = useRef(captureScale)
  const refreshTimer = useRef<number | undefined>(undefined)
  const scaledRef = useRef(scaled)
  const lastSyncedClipboard = useRef('')
  const lastLocalClipboard = useRef('')
  const lastRemoteClipboard = useRef('')
  const remoteChangedAt = useRef(0)
  const copyIntentUntil = useRef(0)
  const pasteModeRef = useRef<PasteMode>('app')
  const noteTimer = useRef<number | undefined>(undefined)

  function flashNote(message: string) {
    setNote(message)
    window.clearTimeout(noteTimer.current)
    noteTimer.current = window.setTimeout(() => setNote(''), 1500)
  }

  function noteRemoteClipboard(text: string) {
    if (!text) return
    if (text !== lastRemoteClipboard.current) {
      lastRemoteClipboard.current = text
      remoteChangedAt.current = Date.now()
    }
    setClipboard(text)
  }

  function waitClipboardReply(id: string, timeoutMs: number): Promise<any | null> {
    return new Promise((resolve) => {
      const timer = window.setTimeout(() => {
        clipboardWaiters.current.delete(id)
        resolve(null)
      }, timeoutMs)
      clipboardWaiters.current.set(id, { resolve, timer })
    })
  }

  function resolveClipboardWaiters(message: any) {
    if (!message?.id) return false
    const waiter = clipboardWaiters.current.get(message.id)
    if (!waiter) return false
    window.clearTimeout(waiter.timer)
    clipboardWaiters.current.delete(message.id)
    waiter.resolve(message)
    return true
  }

  async function getRemoteClipboard(allowHTTP = true): Promise<string> {
    const channel = inputRef.current
    if (channel?.readyState === 'open' && capabilitiesRef.current?.clipboard_get) {
      const id = `get-${++clipboardReqID.current}`
      const reply = waitClipboardReply(id, 900)
      try {
        channel.send(JSON.stringify({ type: 'clipboard-get', id }))
        const message = await reply
        if (message?.ok && typeof message.text === 'string') return message.text
      } catch {
        /* fall through to HTTP endpoint unless polling */
      }
    }
    if (!allowHTTP) return ''
    try {
      const res = await api<{ text: string }>(`/api/devices/${id}/clipboard`)
      return res.text ?? ''
    } catch {
      return ''
    }
  }

  async function sendClipboardViaChannel(text: string): Promise<boolean | null> {
    const channel = inputRef.current
    if (channel?.readyState !== 'open' || !capabilitiesRef.current?.clipboard) return null
    if (new TextEncoder().encode(text).length > 128 * 1024) return false
    const id = `set-${++clipboardReqID.current}`
    const reply = waitClipboardReply(id, 1200)
    try {
      channel.send(JSON.stringify({ type: 'clipboard', id, text }))
    } catch {
      const waiter = clipboardWaiters.current.get(id)
      if (waiter) {
        window.clearTimeout(waiter.timer)
        clipboardWaiters.current.delete(id)
        waiter.resolve(null)
      }
      return null
    }
    const message = await reply
    if (message?.ok) return true
    if (message?.ok === false) return false
    return null
  }

  async function copyRemoteToHost(text: string, announce = true) {
    if (!text) return false
    const ok = await copyText(text)
    if (ok) {
      lastLocalClipboard.current = text
      lastSyncedClipboard.current = text
      if (announce) flashNote('copied')
    }
    return ok
  }

  // Copy shortcut (Ctrl/Cmd+C or Ctrl/Cmd+Shift+C) in the remote session:
  // wait briefly for the remote clipboard to update, then copy it to the host.
  // Selecting text alone no longer auto-copies anything to the host clipboard.
  function scheduleCopyFromRemote() {
    const before = lastRemoteClipboard.current
    copyIntentUntil.current = Date.now() + 3500
    let attempt = 0
    const tryOnce = async () => {
      if (Date.now() > copyIntentUntil.current) return
      attempt++
      const fromAgent = await getRemoteClipboard()
      if (Date.now() > copyIntentUntil.current) return
      if (fromAgent && fromAgent !== lastRemoteClipboard.current) noteRemoteClipboard(fromAgent)
      const text = fromAgent || lastRemoteClipboard.current
      if (text) {
        const changed = text !== before
        const recent = Date.now() - remoteChangedAt.current < 8000
        if (changed || recent) {
          copyIntentUntil.current = 0
          void copyRemoteToHost(text)
          return
        }
      }
      if (attempt < 5) window.setTimeout(tryOnce, 300)
    }
    window.setTimeout(tryOnce, 150)
  }

  async function pushClipboardToAgent(text: string) {
    try {
      await api(`/api/devices/${id}/clipboard`, {
        method: 'POST',
        body: text,
        headers: { 'Content-Type': 'text/plain' },
      })
      return true
    } catch {
      return false
    }
  }

  // Push text to the device OS clipboard through the agent (works on macOS
  // Screen Sharing where standard VNC clipboard is not bridged). New agents
  // use the reliable DataChannel; the HTTP endpoint stays as fallback.
  async function sendClipboardToRemote(text: string): Promise<boolean> {
    if (!text) return false
    const rfb = rfbRef.current
    let transportSent = false
    let vncWait: Promise<void> | null = null
    if (rfb) {
      if (!rfb._rfbConnectionState || rfb._rfbConnectionState === 'connected') {
        const sock = rfb._sock
        const extended = Boolean(
          sock &&
            rfb?._clipboardServerCapabilitiesFormats?.[1] &&
            rfb?._clipboardServerCapabilitiesActions?.[1 << 27],
        )
        if (extended) vncWait = waitForClipboardProvide(sock)
        rfb.clipboardPasteFrom(text)
        transportSent = true
      }
    } else {
      const channelResult = await sendClipboardViaChannel(text)
      if (channelResult === true) {
        lastRemoteClipboard.current = text
        return true
      }
      if (channelResult === false) return false
    }
    const agentSent = await pushClipboardToAgent(text)
    if (agentSent) {
      lastRemoteClipboard.current = text
      return true
    }
    if (vncWait) await vncWait
    if (transportSent) lastRemoteClipboard.current = text
    return transportSent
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
      if (!(await sendClipboardToRemote(text))) {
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

  function sendPasteShortcut(mode: PasteMode) {
    const rfb = rfbRef.current
    if (rfb) {
      if (rfb._rfbConnectionState && rfb._rfbConnectionState !== 'connected') return false
      if (typeof rfb.sendKey !== 'function') return false
      if (mode === 'insert') {
        rfb.sendKey(0xffe1, 'ShiftLeft', true)
        rfb.sendKey(0xff63, 'Insert', true)
        rfb.sendKey(0xff63, 'Insert', false)
        rfb.sendKey(0xffe1, 'ShiftLeft', false)
      } else if (mode === 'terminal') {
        rfb.sendKey(0xffe3, 'ControlLeft', true)
        rfb.sendKey(0xffe1, 'ShiftLeft', true)
        // Shifted keysym matches what a real Shift+V keypress sends.
        rfb.sendKey(0x0056, 'KeyV', true)
        rfb.sendKey(0x0056, 'KeyV', false)
        rfb.sendKey(0xffe1, 'ShiftLeft', false)
        rfb.sendKey(0xffe3, 'ControlLeft', false)
      } else {
        rfb.sendKey(0xffe3, 'ControlLeft', true)
        rfb.sendKey(0x0076, 'KeyV', true)
        rfb.sendKey(0x0076, 'KeyV', false)
        rfb.sendKey(0xffe3, 'ControlLeft', false)
      }
      return true
    }
    const channel = inputRef.current
    if (channel?.readyState === 'open') {
      try {
        const sendKey = (code: string, down: boolean) => channel.send(JSON.stringify({ type: 'key', code, down }))
        if (mode === 'insert') {
          sendKey('ShiftLeft', true)
          sendKey('Insert', true)
          sendKey('Insert', false)
          sendKey('ShiftLeft', false)
        } else if (mode === 'terminal') {
          sendKey('ControlLeft', true)
          sendKey('ShiftLeft', true)
          sendKey('KeyV', true)
          sendKey('KeyV', false)
          sendKey('ShiftLeft', false)
          sendKey('ControlLeft', false)
        } else {
          sendKey('ControlLeft', true)
          sendKey('KeyV', true)
          sendKey('KeyV', false)
          sendKey('ControlLeft', false)
        }
        return true
      } catch {
        return false
      }
    }
    return false
  }

  async function pasteText(text: string, mode: PasteMode, announce = true) {
    if (!text) {
      if (announce) flashNote('clipboard empty')
      return false
    }
    if (!(await sendClipboardToRemote(text))) {
      if (announce) flashNote('not connected')
      return false
    }
    if (!sendPasteShortcut(mode)) {
      if (announce) flashNote('not connected')
      return false
    }
    lastSyncedClipboard.current = text
    lastLocalClipboard.current = text
    if (announce) flashNote('pasted')
    return true
  }

  async function pasteTextToRemote(mode: PasteMode, announce = true) {
    try {
      const text = await navigator.clipboard.readText()
      if (!text) {
        if (announce) flashNote('clipboard empty')
        return false
      }
      return pasteText(text, mode, announce)
    } catch {
      setPasteDraft('')
      setPasteHelp(true)
      return false
    }
  }

  async function pasteLocalToRemote(mode: PasteMode = 'app', announce = true) {
    return pasteTextToRemote(mode, announce)
  }

  function focusRemote() {
    if (videoRef.current) videoRef.current.focus({ preventScroll: true })
    else rfbRef.current?.focus?.()
  }

  useEffect(() => {
    let cancelled = false
    api<ClientConfig>('/api/client-config')
      .then((cfg) => {
        if (cancelled) return
        const primary: DesktopTransport = cfg.webrtc_primary ? 'webrtc' : 'vnc'
        setPrimaryTransport(primary)
        setForceVnc(Boolean(cfg.force_vnc))
        setTransport(primary)
      })
      .catch(() => {
        /* keep WebRTC-first default if config endpoint is temporarily unavailable */
      })
      .finally(() => {
        if (!cancelled) setClientConfigReady(true)
      })
    return () => {
      cancelled = true
    }
  }, [])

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

  // Track the device clipboard so it is ready when the user explicitly copies
  // (Ctrl/Cmd+C or Copy remote). Selection alone never writes the host clipboard.
  // WebRTC polls its data channel with backoff; VNC uses its clipboard event.
  // Background polling never falls back to HTTP/yamux.
  useEffect(() => {
    if (!device?.online || !id) return
    let stopped = false
    let busy = false
    let delay = 700
    let timer = 0
    const canPoll = () => {
      const channel = inputRef.current
      return channel?.readyState === 'open' && Boolean(capabilitiesRef.current?.clipboard_get)
    }
    const schedule = (ms: number) => {
      window.clearTimeout(timer)
      if (!stopped) timer = window.setTimeout(poll, ms)
    }
    const poll = async () => {
      if (stopped) return
      if (busy || document.visibilityState === 'hidden' || !canPoll()) {
        delay = 700
        schedule(2000)
        return
      }
      busy = true
      let changed = false
      try {
        const text = await getRemoteClipboard(false)
        if (!stopped && text && text !== lastRemoteClipboard.current) {
          noteRemoteClipboard(text)
          changed = true
        }
      } finally {
        busy = false
      }
      if (stopped) return
      delay = changed ? 700 : Math.min(5000, Math.max(1400, delay * 2))
      schedule(delay)
    }
    const wake = () => {
      if (document.visibilityState === 'hidden' || !canPoll()) return
      delay = 700
      schedule(50)
    }
    document.addEventListener('visibilitychange', wake)
    window.addEventListener('focus', wake)
    schedule(700)
    return () => {
      stopped = true
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', wake)
      window.removeEventListener('focus', wake)
    }
  }, [device?.online, id])

  useEffect(() => {
    if (!device?.online || !screen.current || !id || !clientConfigReady) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let connected = false
    let closingInput = false
    let vncAttempts = 0
    let reconnectAttempts = 0
    const host = screen.current

    const sendInput = (message: Record<string, unknown>) => {
      const channel = inputRef.current
      if (channel?.readyState === 'open') channel.send(JSON.stringify(message))
    }
    const sendPointer = (message: Record<string, unknown>) => {
      const channel = pointerRef.current
      if (channel?.readyState === 'open') {
        if (channel.bufferedAmount > 64 * 1024) return
        channel.send(JSON.stringify(message))
        return
      }
      sendInput(message)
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
      pointerRef.current?.close()
      pointerRef.current = null
      capabilitiesRef.current = null
      for (const waiter of clipboardWaiters.current.values()) {
        window.clearTimeout(waiter.timer)
        waiter.resolve(null)
      }
      clipboardWaiters.current.clear()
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
      stopWebRTCLocalRef.current?.()
      stopWebRTCLocalRef.current = null
      closeInput()
      const rfb = rfbRef.current
      rfbRef.current = null
      rfb?.disconnect()
      videoRef.current?.pause()
      videoRef.current = null
      const signal = signalRef.current
      signalRef.current = null
      signal?.close()
      peerRef.current?.close()
      peerRef.current = null
      sendSignalRef.current = null
      host.replaceChildren()
      setRtcStats(null)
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
        if (!text) return
        noteRemoteClipboard(text)
        if (Date.now() < copyIntentUntil.current) {
          copyIntentUntil.current = 0
          void copyRemoteToHost(text)
        }
      })
      const handleDisconnect = (label: string) => {
        if (stopped || rfbRef.current !== rfb) return
        rfbRef.current = null
        connected = false
        clearTimer()
        if (!opened && !isFallback && primaryTransport === 'vnc' && !forceVnc) {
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
      capabilitiesRef.current = null
      setStatus(reason || 'connecting WebRTC')
      const ticket = await api<{ token: string; ice_servers?: RTCIceServer[]; force_turn?: boolean }>(
        `/api/devices/${id}/webrtc/session`,
        { method: 'POST' },
      )
      if (stopped) return
      const proto = location.protocol === 'https:' ? 'wss' : 'ws'
      const signal = new WebSocket(
        `${proto}://${location.host}/api/devices/${id}/webrtc?token=${encodeURIComponent(ticket.token)}`,
      )
      signalRef.current = signal
      sendSignalRef.current = (message) => {
        if (signal.readyState === WebSocket.OPEN) signal.send(JSON.stringify(message))
      }
      const pc = new RTCPeerConnection({
        iceServers: ticket.ice_servers || [],
        iceTransportPolicy: ticket.force_turn ? 'relay' : 'all',
      })
      peerRef.current = pc
      const video = document.createElement('video')
      video.autoplay = true
      video.playsInline = true
      video.muted = true
      video.tabIndex = 0
      video.style.cssText = 'width:100%;height:100%;object-fit:contain;display:block;outline:none;user-select:none;touch-action:none;cursor:default'
      host.replaceChildren(video)
      videoRef.current = video

      let helloTimer = 0
      let statsTimer = 0
      let restoreTimer = 0
      let graceTimer = 0
      let signalTimer = 0
      let restarting = false
      let signalReconnecting = false
      let remoteDescriptionSet = false
      const pendingCandidates: RTCIceCandidateInit[] = []
      let previousBytes: { bytes: number; ts: number } | null = null

      const cleanupLocal = () => {
        if (helloTimer) {
          window.clearTimeout(helloTimer)
          helloTimer = 0
        }
        if (statsTimer) {
          window.clearInterval(statsTimer)
          statsTimer = 0
        }
        if (restoreTimer) {
          window.clearTimeout(restoreTimer)
          restoreTimer = 0
        }
        if (graceTimer) {
          window.clearTimeout(graceTimer)
          graceTimer = 0
        }
        if (signalTimer) {
          window.clearTimeout(signalTimer)
          signalTimer = 0
        }
      }
      stopWebRTCLocalRef.current = cleanupLocal

      const fallback = (why = 'WebRTC failed, using VNC fallback') => {
        if (stopped || peerRef.current !== pc) return
        cleanupLocal()
        connectTransport('vnc', why, true)
      }

      const onChannelMessage = (event: MessageEvent) => {
        try {
          const message = JSON.parse(String(event.data))
          if (resolveClipboardWaiters(message)) return
          if (message?.type === 'error') {
            fallback(`WebRTC input failed: ${message.error || 'unknown error'} — using VNC fallback`)
          }
        } catch {
          /* ignore malformed agent message */
        }
      }
      const inputChannel = pc.createDataChannel('input', { ordered: true })
      inputRef.current = inputChannel
      inputChannel.onmessage = onChannelMessage
      inputChannel.onopen = () => markConnected()
      inputChannel.onclose = () => {
        if (!closingInput && !stopped && !rfbRef.current && peerRef.current === pc) {
          fallback('WebRTC input closed, using VNC fallback')
        }
      }
      const pointerChannel = pc.createDataChannel('pointer', { ordered: false, maxRetransmits: 0 })
      pointerRef.current = pointerChannel
      pointerChannel.onmessage = onChannelMessage

      let lastMove = 0
      const sendMove = (clientX: number, clientY: number, force = false) => {
        const point = remotePoint(video, clientX, clientY)
        if (!point) return
        const now = performance.now()
        if (!force && now - lastMove < 10) return
        lastMove = now
        sendPointer({ type: 'move', x: point.x, y: point.y })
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

      const collectStats = async () => {
        if (stopped || peerRef.current !== pc) return
        try {
          const report = await pc.getStats()
          let inbound: any = null
          let pair: any = null
          report.forEach((entry: any) => {
            if (entry.type === 'inbound-rtp' && (entry.kind === 'video' || entry.mediaType === 'video')) inbound = entry
            if (entry.type === 'candidate-pair' && entry.state === 'succeeded' && (entry.selected || entry.nominated)) {
              pair = entry
            }
          })
          if (!pair) {
            report.forEach((entry: any) => {
              if (!pair && entry.type === 'candidate-pair' && entry.state === 'succeeded') pair = entry
            })
          }
          let rttMs = 0
          let lossPct = 0
          let bitrateKbps = 0
          let framesDropped = 0
          let candidate = ''
          if (inbound) {
            const received = Number(inbound.packetsReceived || 0)
            const lost = Number(inbound.packetsLost || 0)
            if (received + lost > 0) lossPct = (Math.max(0, lost) / (received + lost)) * 100
            framesDropped = Number(inbound.framesDropped || 0)
            const bytes = Number(inbound.bytesReceived || 0)
            const now = performance.now()
            if (previousBytes && now > previousBytes.ts) {
              bitrateKbps = Math.max(0, Math.round(((bytes - previousBytes.bytes) * 8) / (now - previousBytes.ts)))
            }
            previousBytes = { bytes, ts: now }
          }
          if (pair) {
            rttMs = Math.round(Number(pair.currentRoundTripTime || 0) * 1000)
            const local = report.get(pair.localCandidateId)
            const remote = report.get(pair.remoteCandidateId)
            candidate = `${local?.candidateType || '?'}/${remote?.candidateType || '?'}`
          }
          setRtcStats({ rttMs, lossPct: Math.round(lossPct * 10) / 10, bitrateKbps, framesDropped, candidate })
        } catch {
          /* stats are best-effort */
        }
      }

      const markConnected = () => {
        if (stopped || rfbRef.current || peerRef.current !== pc) return
        if (video.readyState < 2 || video.videoWidth <= 0 || video.videoHeight <= 0) return
        if (inputChannel.readyState !== 'open') return
        const wasConnected = connected
        connected = true
        reconnectAttempts = 0
        restarting = false
        clearTimer()
        if (helloTimer) {
          window.clearTimeout(helloTimer)
          helloTimer = 0
        }
        if (restoreTimer) {
          window.clearTimeout(restoreTimer)
          restoreTimer = 0
        }
        setTransport('webrtc')
        setStatus('WebRTC connected')
        if (!statsTimer) statsTimer = window.setInterval(() => void collectStats(), 2000)
        if (!wasConnected) {
          video.focus({ preventScroll: true })
          void syncLocalClipboard(true)
        }
      }

      const restartIce = async (attempt: number) => {
        if (stopped || peerRef.current !== pc) return
        if (attempt > 2) {
          restarting = false
          fallback('WebRTC reconnect failed — using VNC fallback')
          return
        }
        if (restoreTimer) {
          window.clearTimeout(restoreTimer)
          restoreTimer = 0
        }
        setStatus(`reconnecting WebRTC (${attempt}/2)`)
        try {
          const offer = await pc.createOffer({ iceRestart: true })
          if (stopped || peerRef.current !== pc) return
          await pc.setLocalDescription(offer)
          sendSignalRef.current?.({ type: 'offer', sdp: offer.sdp })
        } catch {
          restarting = false
          fallback('WebRTC ICE restart failed — using VNC fallback')
          return
        }
        restoreTimer = window.setTimeout(() => {
          restoreTimer = 0
          if (stopped || peerRef.current !== pc) return
          const state = pc.iceConnectionState
          if (state === 'connected' || state === 'completed') {
            restarting = false
            return
          }
          void restartIce(attempt + 1)
        }, 6000)
      }

      const beginIceRestart = () => {
        if (restarting || stopped || peerRef.current !== pc) return
        restarting = true
        void restartIce(1)
      }

      const reconnectSignaling = () => {
        if (stopped || signalReconnecting || peerRef.current !== pc) return
        signalReconnecting = true
        reconnectAttempts++
        if (reconnectAttempts > 2) {
          signalReconnecting = false
          fallback('WebRTC signaling lost — using VNC fallback')
          return
        }
        setStatus(`reconnecting WebRTC (${reconnectAttempts}/2)`)
        const delay = 1000 * 2 ** (reconnectAttempts - 1)
        signalTimer = window.setTimeout(() => {
          signalTimer = 0
          if (stopped) return
          signalReconnecting = false
          connectTransport('webrtc', 'reconnecting WebRTC')
        }, delay)
      }

      video.addEventListener('loadeddata', markConnected)
      video.addEventListener('resize', markConnected)
      pc.ontrack = (event) => {
        if (peerRef.current !== pc) return
        const receiver = event.receiver as RTCRtpReceiver & { playoutDelayHint?: number; jitterBufferTarget?: number }
        if ('jitterBufferTarget' in receiver) receiver.jitterBufferTarget = 0
        if ('playoutDelayHint' in receiver) receiver.playoutDelayHint = 0
        video.srcObject = event.streams[0]
        video.play().catch(() => {})
        clearTimer()
        timer = setTimeout(() => fallback('WebRTC has no video frames, using VNC fallback'), 5000)
      }
      pc.onicecandidate = (event) => {
        if (peerRef.current === pc && event.candidate?.candidate && signal.readyState === WebSocket.OPEN) {
          signal.send(JSON.stringify({ type: 'candidate', candidate: JSON.stringify(event.candidate) }))
        }
      }
      pc.oniceconnectionstatechange = () => {
        if (peerRef.current !== pc) return
        const state = pc.iceConnectionState
        if (state === 'connected' || state === 'completed') {
          if (graceTimer) {
            window.clearTimeout(graceTimer)
            graceTimer = 0
          }
          if (restoreTimer) {
            window.clearTimeout(restoreTimer)
            restoreTimer = 0
          }
          restarting = false
          if (!connected) markConnected()
          else if (!signalReconnecting) setStatus('WebRTC connected')
        } else if (state === 'disconnected') {
          setStatus('reconnecting WebRTC')
          if (!graceTimer) {
            graceTimer = window.setTimeout(() => {
              graceTimer = 0
              if (peerRef.current === pc && pc.iceConnectionState === 'disconnected') beginIceRestart()
            }, 2500)
          }
        } else if (state === 'failed') {
          if (graceTimer) {
            window.clearTimeout(graceTimer)
            graceTimer = 0
          }
          beginIceRestart()
        }
      }
      signal.onmessage = async (event) => {
        if (stopped || signalRef.current !== signal) return
        let message: any
        try {
          message = JSON.parse(event.data)
        } catch {
          return
        }
        if (message.type === 'error') {
          fallback(`WebRTC failed: ${message.error || 'unknown error'} — using VNC fallback`)
          return
        }
        if (message.type === 'hello') {
          if (helloTimer) {
            window.clearTimeout(helloTimer)
            helloTimer = 0
          }
          const caps = message.capabilities as WebRTCCapabilities | undefined
          if (!caps || caps.protocol !== 2 || !caps.data_channels) {
            fallback('agent WebRTC capabilities are not supported — using VNC fallback')
            return
          }
          capabilitiesRef.current = caps
          pc.addTransceiver('video', { direction: 'recvonly' })
          sendSignalRef.current?.({
            type: 'settings',
            quality: qualityRef.current,
            fps: fpsRef.current,
            scale: captureScaleRef.current,
          })
          try {
            const offer = await pc.createOffer()
            if (stopped || peerRef.current !== pc) return
            await pc.setLocalDescription(offer)
            sendSignalRef.current?.({ type: 'offer', sdp: offer.sdp })
          } catch (e) {
            fallback(`WebRTC offer failed: ${(e as Error).message} — using VNC fallback`)
          }
          return
        }
        if (message.type === 'answer') {
          try {
            if (pc.signalingState === 'have-local-offer') {
              await pc.setRemoteDescription({ type: 'answer', sdp: message.sdp })
            }
          } catch (e) {
            fallback(`WebRTC answer failed: ${(e as Error).message} — using VNC fallback`)
            return
          }
          remoteDescriptionSet = true
          while (pendingCandidates.length) {
            const candidate = pendingCandidates.shift()
            if (candidate) await pc.addIceCandidate(candidate).catch(() => {})
          }
          return
        }
        if (message.type === 'candidate') {
          try {
            const candidate = JSON.parse(message.candidate)
            if (remoteDescriptionSet) await pc.addIceCandidate(candidate).catch(() => {})
            else pendingCandidates.push(candidate)
          } catch {
            /* ignore malformed candidate */
          }
        }
      }
      signal.onerror = () => {
        if (!stopped && signalRef.current === signal) reconnectSignaling()
      }
      signal.onclose = () => {
        if (stopped || signalRef.current !== signal) return
        reconnectSignaling()
      }
      helloTimer = window.setTimeout(() => {
        if (stopped || peerRef.current !== pc || capabilitiesRef.current) return
        fallback('WebRTC capability handshake failed — using VNC fallback')
      }, 3500)
      timer = setTimeout(() => fallback('WebRTC connect timeout — using VNC fallback'), 8000)
    }

    connectTransport(primaryTransport)

    return () => {
      stopped = true
      window.removeEventListener('blur', releaseInput)
      teardown()
    }
  }, [device?.online, id, clientConfigReady, primaryTransport, forceVnc])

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
      if (editableTarget(e.target)) return
      const active =
        Boolean(document.fullscreenElement) ||
        screen.current?.contains(e.target as Node) ||
        screen.current?.contains(document.activeElement)
      if (!active) return
      const text = e.clipboardData?.getData('text/plain') ?? ''
      if (!text) return
      e.preventDefault()
      e.stopPropagation()
      const mode = pasteModeRef.current
      pasteModeRef.current = 'app'
      void pasteText(text, mode, true).then((ok) => {
        if (ok) focusRemote()
      })
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (editableTarget(e.target)) return
      const active =
        Boolean(document.fullscreenElement) ||
        screen.current?.contains(e.target as Node) ||
        screen.current?.contains(document.activeElement)
      if (!active || e.repeat || e.altKey) return
      if ((e.ctrlKey || e.metaKey) && e.code === 'KeyC') {
        // Let the remote app receive the copy shortcut; copy its clipboard
        // back to the host once the remote pasteboard has been updated.
        scheduleCopyFromRemote()
        return
      }
      const pasteV = (e.ctrlKey || e.metaKey) && e.code === 'KeyV'
      const pasteInsert = e.shiftKey && !e.ctrlKey && !e.metaKey && e.code === 'Insert'
      if (!pasteV && !pasteInsert) return
      pasteModeRef.current = pasteInsert ? 'insert' : e.shiftKey ? 'terminal' : 'app'
      // Let the browser emit a native paste event. Its clipboardData is
      // available even when navigator.clipboard.readText is denied or absent.
      e.stopPropagation()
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

  function sendWebRTCSettings() {
    if (transport !== 'webrtc') return
    window.clearTimeout(qualityTimer.current)
    qualityTimer.current = window.setTimeout(() => {
      sendSignalRef.current?.({
        type: 'settings',
        quality: qualityRef.current,
        fps: fpsRef.current,
        scale: captureScaleRef.current,
      })
    }, 150)
  }

  function applyQuality(q: number) {
    setQuality(q)
    qualityRef.current = q
    sendWebRTCSettings()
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

  function applyFps(value: number) {
    setFps(value)
    fpsRef.current = value
    sendWebRTCSettings()
  }

  function applyCaptureScale(value: number) {
    setCaptureScale(value)
    captureScaleRef.current = value
    sendWebRTCSettings()
  }

  function toggleScale() {
    const next = !scaled
    setScaled(next)
    scaledRef.current = next
    if (rfbRef.current) rfbRef.current.scaleViewport = next
  }

  async function copyFromRemote() {
    const fresh = await getRemoteClipboard()
    if (fresh) noteRemoteClipboard(fresh)
    const text = fresh || clipboard || lastRemoteClipboard.current
    if (!(await copyRemoteToHost(text))) flashNote('clipboard blocked')
  }

  async function pasteToRemote(mode: PasteMode = 'app') {
    const ok = await pasteLocalToRemote(mode, true)
    if (ok) focusRemote()
  }

  const statusTone = status.includes('connected')
    ? 'ok'
    : status.includes('offline') || status.includes('not found') || status.includes('error')
      ? 'bad'
      : status === 'loading'
        ? 'idle'
        : 'warn'
  const statusDetails = [
    status,
    latency && `server→agent ${latency.server_agent_ms}ms`,
    transport,
    transport === 'webrtc' && rtcStats &&
      `RTT ${rtcStats.rttMs}ms · loss ${rtcStats.lossPct}% · ${rtcStats.bitrateKbps}kbps · drop ${rtcStats.framesDropped} · ICE ${rtcStats.candidate}`,
  ].filter(Boolean).join(' · ')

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
        {transport === 'webrtc' && (
          <>
            <label className="range" title="WebRTC capture frame rate">
              FPS
              <select value={fps} onChange={(e) => applyFps(Number(e.target.value))}>
                <option value={15}>15</option>
                <option value={24}>24</option>
                <option value={30}>30</option>
                <option value={60}>60</option>
              </select>
            </label>
            <label className="range" title="WebRTC capture resolution scale">
              Capture
              <select value={captureScale} onChange={(e) => applyCaptureScale(Number(e.target.value))}>
                <option value={100}>100%</option>
                <option value={75}>75%</option>
                <option value={50}>50%</option>
              </select>
            </label>
          </>
        )}
        <button type="button" className="ghost" disabled={!device?.online} onClick={copyFromRemote} title="Copy the remote clipboard">
          Copy
        </button>
        <button type="button" className="ghost" onClick={() => pasteToRemote('app')} title="Send the local clipboard to the remote (Ctrl+V)">
          Paste
        </button>
        <Link to={`/devices/${id}/terminal`} className="bar-link"><Icon name="terminal" size={15} />Terminal</Link>
        <Link to={`/devices/${id}/files`} className="bar-link"><Icon name="folder" size={15} />Files</Link>
        <span className={`bar-status tone-${statusTone}`} title={statusDetails} aria-label={statusDetails}>
          <span className="status-dot" aria-hidden="true" />
          {status}
        </span>
      </header>
      <div className="screen" ref={screen} />
      {note && <div className="desk-toast" role="status">{note}</div>}
      {pasteHelp && (
        <div
          className="paste-dialog-backdrop"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) setPasteHelp(false)
          }}
        >
          <div className="paste-dialog" role="dialog" aria-modal="true" aria-label="Paste clipboard">
            <p className="muted">Browser menolak akses clipboard. Tempel teks di sini (Ctrl+V), lalu kirim ke desktop.</p>
            <textarea
              autoFocus
              rows={5}
              value={pasteDraft}
              onChange={(e) => setPasteDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Escape') setPasteHelp(false)
              }}
            />
            <div className="paste-dialog-actions">
              <button type="button" className="ghost" onClick={() => setPasteHelp(false)}>
                Cancel
              </button>
              <button
                type="button"
                disabled={!pasteDraft}
                onClick={() => {
                  const text = pasteDraft
                  setPasteDraft('')
                  setPasteHelp(false)
                  void pasteText(text, 'app', true).then((ok) => {
                    if (ok) focusRemote()
                  })
                }}
              >
                Send
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

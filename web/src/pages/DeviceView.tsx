import { useEffect, useRef, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import RFB from '@novnc/novnc'
import { api, type Device, type Latency } from '../api'
import ThemeToggle from '../components/ThemeToggle'

export default function DeviceView() {
  const { id } = useParams()
  const [device, setDevice] = useState<Device | null>(null)
  const [status, setStatus] = useState('loading')
  const [transport, setTransport] = useState<'webrtc' | 'vnc'>('webrtc')
  const [latency, setLatency] = useState<Latency | null>(null)
  const [clipboard, setClipboard] = useState('')
  const [note, setNote] = useState('')
  const [quality, setQuality] = useState(9)
  const [scaled, setScaled] = useState(true)
  const [full, setFull] = useState(false)
  const screen = useRef<HTMLDivElement>(null)
  const rfbRef = useRef<any>(null)
  const peerRef = useRef<RTCPeerConnection | null>(null)
  const signalRef = useRef<WebSocket | null>(null)
  const videoRef = useRef<HTMLVideoElement | null>(null)
  const qualityRef = useRef(quality)
  const refreshTimer = useRef<number | undefined>(undefined)
  const scaledRef = useRef(scaled)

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
    const host = screen.current
    let connected = false

    const fallback = (reason = 'WebRTC failed, using VNC fallback') => {
      if (stopped || rfbRef.current) return
      connected = false
      if (timer) clearTimeout(timer)
      signalRef.current?.close()
      peerRef.current?.close()
      signalRef.current = null
      peerRef.current = null
      videoRef.current?.pause()
      videoRef.current = null
      host.replaceChildren()
      setTransport('vnc')
      setStatus(reason)
      const proto = location.protocol === 'https:' ? 'wss' : 'ws'
      const rfb: any = new RFB(host, `${proto}://${location.host}/api/devices/${id}/vnc`)
      rfbRef.current = rfb
      rfb.scaleViewport = scaledRef.current
      rfb.qualityLevel = qualityRef.current - 1
      rfb.compressionLevel = 10 - qualityRef.current
      rfb.addEventListener('connect', () => !stopped && setStatus('VNC connected'))
      rfb.addEventListener('clipboard', (e: any) => setClipboard(e.detail?.text ?? ''))
      rfb.addEventListener('disconnect', () => {
        if (!stopped) {
          rfbRef.current = null
          timer = setTimeout(fallback, 2000)
        }
      })
    }

    const connectWebRTC = async () => {
      setStatus('connecting WebRTC')
      const proto = location.protocol === 'https:' ? 'wss' : 'ws'
      const signal = new WebSocket(`${proto}://${location.host}/api/devices/${id}/webrtc`)
      signalRef.current = signal
      const pc = new RTCPeerConnection()
      peerRef.current = pc
      const video = document.createElement('video')
      video.autoplay = true
      video.playsInline = true
      video.muted = true
      video.style.cssText = 'width:100%;height:100%;object-fit:contain;display:block'
      host.replaceChildren(video)
      videoRef.current = video
      const markConnected = () => {
        if (stopped || connected || rfbRef.current) return
        if (video.readyState < 2 || video.videoWidth <= 0 || video.videoHeight <= 0) return
        connected = true
        if (timer) clearTimeout(timer)
        setTransport('webrtc')
        setStatus('WebRTC connected')
      }
      video.addEventListener('loadeddata', markConnected)
      video.addEventListener('resize', markConnected)
      pc.ontrack = (event) => {
        video.srcObject = event.streams[0]
        video.play().catch(() => {})
        if (timer) clearTimeout(timer)
        timer = setTimeout(() => fallback('WebRTC has no video frames, using VNC fallback'), 5000)
      }
      pc.onicecandidate = (event) => {
        if (event.candidate && signal.readyState === WebSocket.OPEN) {
          signal.send(JSON.stringify({ type: 'candidate', candidate: JSON.stringify(event.candidate) }))
        }
      }
      pc.oniceconnectionstatechange = () => {
        if (['failed', 'closed', 'disconnected'].includes(pc.iceConnectionState)) fallback()
      }
      signal.onmessage = async (event) => {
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
        if (!connected) fallback()
      }
      signal.onopen = async () => {
        pc.addTransceiver('video', { direction: 'recvonly' })
        const offer = await pc.createOffer()
        await pc.setLocalDescription(offer)
        signal.send(JSON.stringify({ type: 'offer', sdp: offer.sdp }))
      }
      timer = setTimeout(() => fallback(), 5000)
    }
    connectWebRTC().catch(fallback)

    return () => {
      stopped = true
      if (timer) clearTimeout(timer)
      videoRef.current?.pause()
      videoRef.current = null
      signalRef.current?.close()
      peerRef.current?.close()
      rfbRef.current?.disconnect()
      signalRef.current = null
      peerRef.current = null
      rfbRef.current = null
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
    const onFs = () => {
      const active = Boolean(document.fullscreenElement)
      setFull(active)
      if (active) {
        kb?.lock?.().catch(() => {})
        window.addEventListener('keydown', blockLocal, true)
        window.addEventListener('keyup', blockLocal, true)
      } else {
        kb?.unlock?.()
        window.removeEventListener('keydown', blockLocal, true)
        window.removeEventListener('keyup', blockLocal, true)
      }
    }
    document.addEventListener('fullscreenchange', onFs)
    return () => {
      document.removeEventListener('fullscreenchange', onFs)
      window.removeEventListener('keydown', blockLocal, true)
      window.removeEventListener('keyup', blockLocal, true)
      kb?.unlock?.()
    }
  }, [])

  async function toggleFullscreen() {
    if (document.fullscreenElement) {
      await document.exitFullscreen()
      return
    }
    try {
      await screen.current?.requestFullscreen()
      // Must be called while fullscreen and inside the click's user gesture.
      await (navigator as any).keyboard?.lock?.()
    } catch {
      /* Keyboard Lock unsupported or denied; preventDefault fallback remains */
    }
  }

  useEffect(() => {
    return () => window.clearTimeout(refreshTimer.current)
  }, [])

  function applyQuality(q: number) {
    setQuality(q)
    qualityRef.current = q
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
    try {
      await navigator.clipboard.writeText(clipboard)
      setNote('copied')
    } catch {
      setNote('clipboard blocked')
    }
    setTimeout(() => setNote(''), 1500)
  }

  async function pasteToRemote() {
    try {
      const text = await navigator.clipboard.readText()
      rfbRef.current?.clipboardPasteFrom(text)
      setNote('pasted')
    } catch {
      setNote('clipboard blocked')
    }
    setTimeout(() => setNote(''), 1500)
  }

  return (
    <div className="page device-page">
      <header className="bar">
        <Link to="/">← Back</Link>
        <strong>{device?.name ?? 'Device'}</strong>
        <div className="spacer" />
        <ThemeToggle />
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
        <Link to={`/devices/${id}/terminal`}>Terminal</Link>
        <Link to={`/devices/${id}/files`}>Files</Link>
        <span className="muted">{note || status}{latency && ` · server→agent ${latency.server_agent_ms}ms`}{` · ${transport}`}</span>
      </header>
      <div className="screen" ref={screen} />
    </div>
  )
}

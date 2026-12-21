import { useEffect, useRef, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { Terminal as XTerm } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'
import Icon from '../components/Icons'
import { copyText } from '../clipboard'

const TERM_BG = '#0c0f14'
const TERM_FG = '#d4d9e0'
const TERM_ACCENT = '#00d787'
const TERM_DIM = '#7a8494'
const TERM_FONT = '"JetBrains Mono", "Fira Code", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

// Default xterm theme mirrored from porto-arch-base DEFAULT_STYLE.
const TERM_THEME = {
  background: TERM_BG,
  foreground: TERM_FG,
  cursor: TERM_ACCENT,
  cursorAccent: TERM_BG,
  selectionBackground: '#2a313d',
  black: '#1a2029',
  red: '#ff6b6b',
  green: TERM_ACCENT,
  yellow: '#ffd166',
  blue: '#4f8cff',
  magenta: '#c792ea',
  cyan: '#35c9e8',
  white: TERM_FG,
  brightBlack: TERM_DIM,
  brightRed: '#ff6b6b',
  brightGreen: TERM_ACCENT,
  brightYellow: '#ffd166',
  brightBlue: '#4f8cff',
  brightMagenta: '#c792ea',
  brightCyan: '#35c9e8',
  brightWhite: '#ffffff',
}

function renderCellSize(term: XTerm) {
  const core = term as unknown as {
    _core?: {
      _renderService?: { dimensions?: { css?: { cell?: { width: number; height: number } } } }
    }
  }
  const cell = core._core?._renderService?.dimensions?.css?.cell
  return { w: cell && cell.width > 0 ? cell.width : 7, h: cell && cell.height > 0 ? cell.height : 14 }
}

export default function Terminal() {
  const { id } = useParams()
  const wrapRef = useRef<HTMLDivElement>(null)
  const hostRef = useRef<HTMLDivElement>(null)
  const [status, setStatus] = useState('connecting')
  const [copied, setCopied] = useState(false)

  useEffect(() => {
    const wrap = wrapRef.current
    const host = hostRef.current
    if (!wrap || !host) return

    const touch = window.matchMedia('(pointer: coarse)').matches
    const term = new XTerm({
      cols: 80,
      rows: 24,
      theme: TERM_THEME,
      fontSize: touch ? 12 : 14,
      fontFamily: TERM_FONT,
      fontWeight: 'normal',
      fontWeightBold: 'bold',
      letterSpacing: 0,
      lineHeight: 1.0,
      cursorBlink: true,
      cursorStyle: 'block',
      scrollback: 2000,
    })
    term.open(host)

    let disposed = false
    let ws: WebSocket | null = null
    let lastCopied = ''
    let copiedTimer = 0

    const fitTerm = () => {
      if (disposed) return
      const cell = renderCellSize(term)
      const px = (v: string) => parseFloat(v) || 0
      const cs = getComputedStyle(host)
      const hostPadW = px(cs.paddingLeft) + px(cs.paddingRight)
      const hostPadH = px(cs.paddingTop) + px(cs.paddingBottom)
      const xs = term.element ? getComputedStyle(term.element) : null
      const xPadW = xs ? px(xs.paddingLeft) + px(xs.paddingRight) : 0
      const xPadH = xs ? px(xs.paddingTop) + px(xs.paddingBottom) : 0
      const scrollbar = (term as unknown as { _core?: { viewport?: { scrollBarWidth?: number } } })._core?.viewport?.scrollBarWidth ?? 8
      const availW = host.clientWidth - hostPadW - xPadW - scrollbar
      const availH = host.clientHeight - hostPadH - xPadH
      const cols = Math.max(2, Math.floor(availW / cell.w))
      const rows = Math.max(1, Math.floor(availH / cell.h))
      if (cols !== term.cols || rows !== term.rows) {
        term.resize(cols, rows)
      }
    }

    const sendResize = () => {
      if (ws?.readyState !== WebSocket.OPEN) return
      ws.send(new TextEncoder().encode(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows })))
    }
    const resizeSub = term.onResize(sendResize)
    const dataSub = term.onData((d) => {
      if (ws?.readyState === WebSocket.OPEN) ws.send(d)
    })
    // Let the browser's native paste event reach xterm.js. Without this,
    // xterm turns Ctrl+V into a literal ^V control byte on Linux/Windows.
    term.attachCustomKeyEventHandler((e) => {
      if (e.type === 'keydown' && (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.code === 'KeyV') {
        return false
      }
      return true
    })
    const copySelection = () => {
      const text = term.getSelection()
      if (!text || text === lastCopied) return
      lastCopied = text
      void copyText(text).then((ok) => {
        if (!ok || disposed) return
        setCopied(true)
        window.clearTimeout(copiedTimer)
        copiedTimer = window.setTimeout(() => setCopied(false), 1200)
      })
    }
    const selectionSub = term.onSelectionChange(() => {
      if (!term.getSelection()) lastCopied = ''
    })
    // Copy synchronously inside the user gesture (mouseup/keyup) so browser
    // clipboard permission checks pass like Ghostty's copy-on-select.
    document.addEventListener('pointerup', copySelection, true)
    document.addEventListener('keyup', copySelection, true)

    fitTerm()
    const proto = location.protocol === 'https:' ? 'wss' : 'ws'
    ws = new WebSocket(`${proto}://${location.host}/api/devices/${id}/ssh?cols=${term.cols}&rows=${term.rows}`)
    ws.binaryType = 'arraybuffer'
    ws.onopen = () => {
      if (disposed) {
        ws?.close()
        return
      }
      setStatus('connected')
      term.focus()
      sendResize()
    }
    ws.onmessage = (e) => term.write(new Uint8Array(e.data as ArrayBuffer))
    ws.onclose = () => {
      if (!disposed) setStatus('disconnected')
    }

    const ro = new ResizeObserver(() => fitTerm())
    ro.observe(host)

    let viewportRaf = 0
    const applyViewport = () => {
      const vv = window.visualViewport
      wrap.style.height = `${Math.round(vv ? vv.height : window.innerHeight)}px`
      wrap.style.top = `${Math.round(vv ? vv.offsetTop : 0)}px`
      cancelAnimationFrame(viewportRaf)
      viewportRaf = requestAnimationFrame(() => {
        fitTerm()
        term.scrollToBottom()
      })
    }
    const onWinResize = () => applyViewport()
    applyViewport()
    window.addEventListener('resize', onWinResize)
    window.visualViewport?.addEventListener('resize', applyViewport)
    window.visualViewport?.addEventListener('scroll', applyViewport)
    window.addEventListener('orientationchange', applyViewport)

    return () => {
      disposed = true
      window.clearTimeout(copiedTimer)
      document.removeEventListener('pointerup', copySelection, true)
      document.removeEventListener('keyup', copySelection, true)
      cancelAnimationFrame(viewportRaf)
      ro.disconnect()
      window.removeEventListener('resize', onWinResize)
      window.visualViewport?.removeEventListener('resize', applyViewport)
      window.visualViewport?.removeEventListener('scroll', applyViewport)
      window.removeEventListener('orientationchange', applyViewport)
      resizeSub.dispose()
      dataSub.dispose()
      selectionSub.dispose()
      ws?.close()
      term.dispose()
    }
  }, [id])

  return (
    <div className="term-wrap" ref={wrapRef}>
      <div className="termhost" ref={hostRef} />
      <div className="term-controls">
        <Link to="/" className="term-btn" title="Back to devices" aria-label="Back to devices">
          <Icon name="arrow-left" size={15} />
          Devices
        </Link>
        <span className="term-status" title={`Terminal ${status}`}>
          <span className={status === 'connected' ? 'term-dot on' : 'term-dot'} />
          {status}
        </span>
        <Link to={`/devices/${id}/files`} className="term-btn" title="Browse files" aria-label="Browse files">
          <Icon name="folder" size={14} />
          Files
        </Link>
      </div>
      {copied && <div className="desk-toast" role="status">Copied</div>}
    </div>
  )
}

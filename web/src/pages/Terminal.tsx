import { useEffect, useRef, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { Terminal as XTerm } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'
import ThemeToggle from '../components/ThemeToggle'
import Version from '../components/Version'

export default function Terminal() {
  const { id } = useParams()
  const host = useRef<HTMLDivElement>(null)
  const [status, setStatus] = useState('connecting')

  useEffect(() => {
    if (!host.current) return
    const term = new XTerm({
      cols: 120,
      rows: 40,
      fontSize: 14,
      cursorBlink: true,
      theme: { background: '#000000' },
    })
    term.open(host.current)
    term.focus()

    const proto = location.protocol === 'https:' ? 'wss' : 'ws'
    const ws = new WebSocket(`${proto}://${location.host}/api/devices/${id}/ssh`)
    ws.binaryType = 'arraybuffer'
    ws.onopen = () => {
      setStatus('connected')
      term.focus()
    }
    ws.onmessage = (e) => term.write(new Uint8Array(e.data as ArrayBuffer))
    ws.onclose = () => setStatus('disconnected')
    const sub = term.onData((d) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(d)
    })

    return () => {
      sub.dispose()
      ws.close()
      term.dispose()
    }
  }, [id])

  return (
    <div className="page">
      <header className="bar">
        <Link to={`/devices/${id}`}>← Back</Link>
        <strong>Terminal</strong>
        <Version />
        <div className="spacer" />
        <ThemeToggle />
        <Link to={`/devices/${id}/files`}>Files</Link>
        <span className="muted">{status}</span>
      </header>
      <div className="termhost" ref={host} />
    </div>
  )
}

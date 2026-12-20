import { useEffect, useRef, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { Terminal as XTerm } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'
import ThemeToggle from '../components/ThemeToggle'
import Version from '../components/Version'
import GitHubLink from '../components/GitHubLink'
import Icon from '../components/Icons'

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
        <Link to={`/devices/${id}`} className="bar-link"><Icon name="arrow-left" size={16} />Back</Link>
        <strong className="bar-title">Terminal</strong>
        <div className="spacer" />
        <Link to={`/devices/${id}/files`} className="bar-link"><Icon name="folder" size={15} />Files</Link>
        <ThemeToggle />
        <GitHubLink />
        <Version />
        <span className={status === 'connected' ? 'pill on' : 'pill off'}>
          <span className={status === 'connected' ? 'dot on' : 'dot off'} />
          {status}
        </span>
      </header>
      <div className="termhost" ref={host} />
    </div>
  )
}

import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { api } from '../api'
import Icon from './Icons'

type LogEntry = {
  timestamp?: string
  source?: string
  level: string
  unit?: string
  container?: string
  message: string
}

type Source = 'system' | 'app' | 'docker' | 'nginx'
type LevelFilter = 'all' | 'info' | 'warn' | 'error'
type TimeRange = '15m' | '1h' | '6h' | '24h' | '7d' | 'all'

const LIMIT = 200
const MAX_LIVE_ENTRIES = 1000

function logTime(ts?: string) {
  if (!ts) return '—'
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ts
  return d.toLocaleString()
}

function sinceForRange(range: TimeRange) {
  const spans: Record<Exclude<TimeRange, 'all'>, number> = {
    '15m': 15 * 60 * 1000,
    '1h': 60 * 60 * 1000,
    '6h': 6 * 60 * 60 * 1000,
    '24h': 24 * 60 * 60 * 1000,
    '7d': 7 * 24 * 60 * 60 * 1000,
  }
  if (range === 'all') return ''
  return new Date(Date.now() - spans[range]).toISOString()
}

function entryMeta(entry: LogEntry) {
  return [entry.unit, entry.container].filter(Boolean).join(' · ')
}

export default function LogExplorer({ deviceId, online }: { deviceId: string; online: boolean }) {
  const [source, setSource] = useState<Source>('system')
  const [level, setLevel] = useState<LevelFilter>('all')
  const [range, setRange] = useState<TimeRange>('1h')
  const [query, setQuery] = useState('')
  const [appliedQuery, setAppliedQuery] = useState('')
  const [entries, setEntries] = useState<LogEntry[]>([])
  const [nextCursor, setNextCursor] = useState('')
  const [loading, setLoading] = useState(false)
  const [moreLoading, setMoreLoading] = useState(false)
  const [err, setErr] = useState('')
  const [refreshKey, setRefreshKey] = useState(0)
  const [copied, setCopied] = useState(-1)
  const [live, setLive] = useState(false)
  const [liveStatus, setLiveStatus] = useState<'off' | 'connecting' | 'connected' | 'reconnecting'>('off')
  const [paused, setPaused] = useState(false)
  const wsRef = useRef<WebSocket | null>(null)
  const liveRef = useRef(false)
  const reconnectRef = useRef<number | null>(null)
  const lastTsRef = useRef('')
  const pausedRef = useRef(false)
  const panelRef = useRef<HTMLDivElement | null>(null)

  const buildUrl = useCallback((cursor: string) => {
    const q = new URLSearchParams({
      source,
      level: level === 'all' ? 'all' : level.toUpperCase(),
      q: appliedQuery,
      limit: String(LIMIT),
    })
    const since = sinceForRange(range)
    if (since) q.set('since', since)
    if (cursor) q.set('cursor', cursor)
    return `/api/devices/${deviceId}/logs?${q.toString()}`
  }, [deviceId, source, level, range, appliedQuery])

  const buildStreamUrl = useCallback((cursor: string) => {
    const q = new URLSearchParams({
      source,
      level: level === 'all' ? 'all' : level.toUpperCase(),
      q: appliedQuery,
    })
    if (cursor) q.set('cursor', cursor)
    const scheme = window.location.protocol === 'https:' ? 'wss' : 'ws'
    return `${scheme}://${window.location.host}/api/devices/${deviceId}/logs/stream?${q.toString()}`
  }, [deviceId, source, level, appliedQuery])

  useEffect(() => {
    if (!online) {
      setEntries([])
      setNextCursor('')
      return
    }
    let cancelled = false
    setLoading(true)
    setErr('')
    setCopied(-1)
    api<{ entries: LogEntry[]; next_cursor?: string }>(buildUrl(''))
      .then((d) => {
        if (cancelled) return
        setEntries(d.entries || [])
        setNextCursor(d.next_cursor || '')
      })
      .catch((e) => {
        if (cancelled) return
        setEntries([])
        setNextCursor('')
        setErr((e as Error).message)
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => { cancelled = true }
  }, [online, buildUrl, refreshKey])

  async function loadMore() {
    if (!nextCursor || moreLoading) return
    setMoreLoading(true)
    setErr('')
    try {
      const d = await api<{ entries: LogEntry[]; next_cursor?: string }>(buildUrl(nextCursor))
      setEntries((cur) => [...cur, ...(d.entries || [])])
      setNextCursor(d.next_cursor || '')
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setMoreLoading(false)
    }
  }

  function search(e: FormEvent) {
    e.preventDefault()
    setAppliedQuery(query.trim())
    setRefreshKey((v) => v + 1)
  }

  async function copyEntry(entry: LogEntry, idx: number) {
    const text = `${entry.timestamp || ''} ${entry.level} ${entryMeta(entry)} ${entry.message}`.trim()
    try {
      await navigator.clipboard.writeText(text)
      setCopied(idx)
      window.setTimeout(() => setCopied((cur) => (cur === idx ? -1 : cur)), 1500)
    } catch {
      setErr('Clipboard tidak tersedia di browser ini.')
    }
  }

  function connectLive() {
    if (!liveRef.current) return
    const ws = new WebSocket(buildStreamUrl(lastTsRef.current))
    wsRef.current = ws
    ws.onopen = () => {
      if (wsRef.current !== ws) return
      setLiveStatus('connected')
    }
    ws.onmessage = (event) => {
      if (wsRef.current !== ws) return
      let entry: LogEntry
      try {
        entry = JSON.parse(String(event.data)) as LogEntry
      } catch {
        return
      }
      if (!entry || typeof entry.message !== 'string') return
      if (entry.timestamp && (!lastTsRef.current || entry.timestamp > lastTsRef.current)) {
        lastTsRef.current = entry.timestamp
      }
      setEntries((cur) => [entry, ...cur].slice(0, MAX_LIVE_ENTRIES))
      if (!pausedRef.current && panelRef.current) panelRef.current.scrollTop = 0
    }
    ws.onerror = () => {
      try { ws.close() } catch { /* ignore */ }
    }
    ws.onclose = () => {
      if (wsRef.current === ws) wsRef.current = null
      if (!liveRef.current) return
      setLiveStatus('reconnecting')
      reconnectRef.current = window.setTimeout(() => {
        reconnectRef.current = null
        connectLive()
      }, 3000)
    }
  }

  function startLive() {
    if (!online || liveRef.current) return
    liveRef.current = true
    setLive(true)
    setLiveStatus('connecting')
    setErr('')
    lastTsRef.current = entries[0]?.timestamp || ''
    pausedRef.current = false
    setPaused(false)
    connectLive()
  }

  function stopLive() {
    liveRef.current = false
    if (reconnectRef.current !== null) {
      window.clearTimeout(reconnectRef.current)
      reconnectRef.current = null
    }
    const ws = wsRef.current
    wsRef.current = null
    if (ws) {
      ws.onmessage = null
      ws.onerror = null
      ws.onclose = null
      ws.close()
    }
    setLive(false)
    setLiveStatus('off')
  }

  useEffect(() => {
    if (!liveRef.current) return
    stopLive()
    // Filters changed: live stream must reconnect with the new query.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [source, level, range, appliedQuery])

  useEffect(() => {
    if (!online && liveRef.current) stopLive()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [online])

  useEffect(() => () => {
    liveRef.current = false
    if (reconnectRef.current !== null) window.clearTimeout(reconnectRef.current)
    const ws = wsRef.current
    if (ws) {
      ws.onmessage = null
      ws.onerror = null
      ws.onclose = null
      ws.close()
    }
  }, [])

  function togglePause() {
    const next = !pausedRef.current
    pausedRef.current = next
    setPaused(next)
  }

  if (!online) {
    return (
      <div className="empty">
        <Icon name="logs" size={30} />
        <h3>Log Explorer</h3>
        <p>Perangkat offline. Log hanya bisa dibaca saat device online.</p>
      </div>
    )
  }

  return (
    <section className="card log-explorer-card">
      <div className="service-head">
        <div>
          <h3>Log Explorer</h3>
          <p className="muted">Cari log system, aplikasi, Docker, dan Nginx.</p>
        </div>
        <div className="log-head-actions">
          {live ? (
            <button type="button" className="ghost danger" onClick={stopLive}>Stop live</button>
          ) : (
            <button type="button" onClick={startLive} disabled={loading}>Start live</button>
          )}
          <button type="button" className="ghost" onClick={() => setRefreshKey((v) => v + 1)} disabled={loading}>Refresh</button>
        </div>
      </div>

      <div className="tabs log-source-tabs" role="tablist" aria-label="Log source">
        {([
          ['system', 'System'],
          ['app', 'App'],
          ['docker', 'Docker'],
          ['nginx', 'Nginx'],
        ] as const).map(([key, label]) => (
          <button
            key={key}
            type="button"
            role="tab"
            aria-selected={source === key}
            className={source === key ? 'tab active' : 'tab'}
            onClick={() => setSource(key)}
          >
            {label}
          </button>
        ))}
      </div>

      <form className="log-filters" onSubmit={search}>
        <label>
          <span>Level</span>
          <select value={level} onChange={(e) => setLevel(e.target.value as LevelFilter)}>
            <option value="all">All</option>
            <option value="info">INFO</option>
            <option value="warn">WARN</option>
            <option value="error">ERROR</option>
          </select>
        </label>
        <label>
          <span>Range</span>
          <select value={range} onChange={(e) => setRange(e.target.value as TimeRange)}>
            <option value="15m">15 menit</option>
            <option value="1h">1 jam</option>
            <option value="6h">6 jam</option>
            <option value="24h">24 jam</option>
            <option value="7d">7 hari</option>
            <option value="all">Semua</option>
          </select>
        </label>
        <label className="log-search-field">
          <span>Search</span>
          <span className="search">
            <Icon name="search" size={16} />
            <input placeholder="Keyword log…" value={query} onChange={(e) => setQuery(e.target.value)} />
          </span>
        </label>
        <button type="submit" disabled={loading}>Search</button>
      </form>

      {err && <div className="error">{err}</div>}
      <div className="log-meta">
        <span>{entries.length} entries</span>
        {loading && <span>Loading…</span>}
        {live && <span className={`log-live-status ${liveStatus}`}>Live · {liveStatus}</span>}
        {live && (
          <button type="button" className="ghost log-pause" onClick={togglePause}>
            {paused ? 'Resume scroll' : 'Pause scroll'}
          </button>
        )}
        {live && <span>buffer max {MAX_LIVE_ENTRIES}</span>}
      </div>

      {loading && entries.length === 0 ? (
        <p className="muted service-empty">Loading logs…</p>
      ) : entries.length === 0 ? (
        <p className="muted service-empty">Tidak ada log yang cocok dengan filter.</p>
      ) : (
        <div ref={panelRef} className="log-panel log-panel-large" role="log">
          {entries.map((entry, idx) => (
            <div key={`${entry.timestamp || idx}-${idx}`} className="log-line log-line-full">
              <span className="log-time">{logTime(entry.timestamp)}</span>
              <span className={`log-level ${entry.level.toLowerCase()}`}>{entry.level}</span>
              <span className="log-source">{entry.source || source}{entryMeta(entry) ? ` · ${entryMeta(entry)}` : ''}</span>
              <span className="log-message">{entry.message}</span>
              <button type="button" className="ghost log-copy" onClick={() => copyEntry(entry, idx)}>
                {copied === idx ? 'Copied' : 'Copy'}
              </button>
            </div>
          ))}
        </div>
      )}

      {nextCursor && (
        <button type="button" className="ghost log-more" onClick={loadMore} disabled={moreLoading}>
          {moreLoading ? 'Loading older…' : 'Load older'}
        </button>
      )}
    </section>
  )
}

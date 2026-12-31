import { useEffect, useMemo, useState } from 'react'
import { api } from '../api'
import { bytes } from '../deviceFormat'
import Icon from './Icons'

type ProcessInfo = {
  pid: number
  ppid: number
  name: string
  user: string
  uid: number
  command?: string
  state?: string
  cpu_percent: number
  memory_bytes: number
  threads?: number
}

type SortKey = 'cpu' | 'memory'
type SortDir = 'asc' | 'desc'

type ProcessRow = {
  process: ProcessInfo
  depth: number
}

function compareProcesses(a: ProcessInfo, b: ProcessInfo, key: SortKey, dir: SortDir) {
  const diff = key === 'cpu' ? a.cpu_percent - b.cpu_percent : a.memory_bytes - b.memory_bytes
  if (diff !== 0) return dir === 'desc' ? -diff : diff
  return a.pid - b.pid
}

export default function ProcessManager({ deviceId, online, canManage }: { deviceId: string; online: boolean; canManage: boolean }) {
  const [processes, setProcesses] = useState<ProcessInfo[]>([])
  const [loading, setLoading] = useState(false)
  const [err, setErr] = useState('')
  const [actionMsg, setActionMsg] = useState('')
  const [query, setQuery] = useState('')
  const [view, setView] = useState<'flat' | 'tree'>('flat')
  const [sortKey, setSortKey] = useState<SortKey>('cpu')
  const [sortDir, setSortDir] = useState<SortDir>('desc')
  const [refreshKey, setRefreshKey] = useState(0)
  const [pendingPid, setPendingPid] = useState<number | null>(null)

  useEffect(() => {
    if (!online) {
      setProcesses([])
      setErr('')
      setLoading(false)
      return
    }
    let cancelled = false
    async function load(initial: boolean) {
      if (initial) setLoading(true)
      try {
        const data = await api<{ processes: ProcessInfo[] }>(`/api/devices/${deviceId}/processes`)
        if (!cancelled) {
          setProcesses(data.processes || [])
          setErr('')
        }
      } catch (e) {
        if (!cancelled) {
          setErr((e as Error).message)
          if (initial) setProcesses([])
        }
      } finally {
        if (!cancelled && initial) setLoading(false)
      }
    }
    load(processes.length === 0)
    const timer = setInterval(() => load(false), 3000)
    return () => {
      cancelled = true
      clearInterval(timer)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [deviceId, online, refreshKey])

  function changeSort(next: SortKey) {
    if (sortKey === next) {
      setSortDir((dir) => (dir === 'desc' ? 'asc' : 'desc'))
    } else {
      setSortKey(next)
      setSortDir('desc')
    }
  }

  async function killProcess(process: ProcessInfo) {
    if (!canManage || pendingPid !== null || process.pid <= 1) return
    if (!confirm(`Kill process "${process.name}" (PID ${process.pid}) with SIGTERM?`)) return
    setPendingPid(process.pid)
    setActionMsg('')
    setErr('')
    try {
      const result = await api<{ message?: string }>(`/api/devices/${deviceId}/processes/${process.pid}/kill`, {
        method: 'POST',
        body: JSON.stringify({ signal: 'TERM' }),
      })
      setActionMsg(result.message || `SIGTERM sent to PID ${process.pid}.`)
      setRefreshKey((v) => v + 1)
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setPendingPid(null)
    }
  }

  const rows = useMemo<ProcessRow[]>(() => {
    const byPid = new Map<number, ProcessInfo>()
    for (const p of processes) byPid.set(p.pid, p)
    const q = query.trim().toLowerCase()
    const matches = (p: ProcessInfo) => !q || `${p.pid} ${p.ppid} ${p.name} ${p.user} ${p.command || ''}`.toLowerCase().includes(q)
    const visible = new Set<number>()
    if (!q) {
      for (const p of processes) visible.add(p.pid)
    } else {
      for (const p of processes) {
        if (!matches(p)) continue
        let current: ProcessInfo | undefined = p
        let guard = 0
        while (current && guard++ < 512) {
          if (visible.has(current.pid)) break
          visible.add(current.pid)
          const parent = byPid.get(current.ppid)
          if (!parent || parent.pid === current.pid) break
          current = parent
        }
      }
    }
    if (view === 'flat') {
      return processes
        .filter((p: ProcessInfo) => visible.has(p.pid))
        .sort((a: ProcessInfo, b: ProcessInfo) => compareProcesses(a, b, sortKey, sortDir))
        .map((process: ProcessInfo) => ({ process, depth: 0 }))
    }
    const children = new Map<number, ProcessInfo[]>()
    for (const p of processes) {
      const parent = byPid.get(p.ppid)
      if (!parent || parent.pid === p.pid) continue
      const list = children.get(parent.pid)
      if (list) list.push(p)
      else children.set(parent.pid, [p])
    }
    const roots = processes
      .filter((p) => {
        const parent = byPid.get(p.ppid)
        return !parent || parent.pid === p.pid
      })
      .sort((a, b) => compareProcesses(a, b, sortKey, sortDir))
    const result: ProcessRow[] = []
    const visited = new Set<number>()
    function walk(process: ProcessInfo, depth: number) {
      if (visited.has(process.pid) || !visible.has(process.pid)) return
      visited.add(process.pid)
      result.push({ process, depth })
      const kids = (children.get(process.pid) || []).filter((p) => visible.has(p.pid)).sort((a, b) => compareProcesses(a, b, sortKey, sortDir))
      for (const kid of kids) walk(kid, Math.min(depth + 1, 32))
    }
    for (const root of roots) walk(root, 0)
    for (const p of [...processes].sort((a, b) => compareProcesses(a, b, sortKey, sortDir))) {
      if (visible.has(p.pid) && !visited.has(p.pid)) walk(p, 0)
    }
    return result
  }, [processes, query, view, sortKey, sortDir])

  return (
    <section className="card process-card">
      <div className="service-head process-head">
        <div>
          <h3>Process Manager</h3>
          <p className="muted">{processes.length} process · CPU average since last refresh</p>
        </div>
        <button type="button" className="ghost" onClick={() => setRefreshKey((v) => v + 1)} disabled={!online || loading}>
          Refresh
        </button>
      </div>

      {!online ? (
        <p className="detail-offline">Perangkat offline. Process Manager tersedia saat perangkat online.</p>
      ) : (
        <>
          <div className="toolbar process-toolbar">
            <label className="search">
              <span className="sr-only">Search processes</span>
              <Icon name="search" size={16} />
              <input placeholder="Search processes…" value={query} onChange={(e) => setQuery(e.target.value)} />
            </label>
            <div className="tabs" role="group" aria-label="Process view">
              {(['flat', 'tree'] as const).map((mode) => (
                <button key={mode} type="button" className={view === mode ? 'tab active' : 'tab'} aria-pressed={view === mode} onClick={() => setView(mode)}>
                  {mode === 'flat' ? 'Flat' : 'Tree'}
                </button>
              ))}
            </div>
            <div className="tabs" role="group" aria-label="Sort processes">
              {(['cpu', 'memory'] as const).map((key) => (
                <button
                  key={key}
                  type="button"
                  className={sortKey === key ? 'tab active' : 'tab'}
                  aria-pressed={sortKey === key}
                  onClick={() => changeSort(key)}
                >
                  {key === 'cpu' ? 'CPU' : 'RAM'}{sortKey === key ? (sortDir === 'desc' ? ' ↓' : ' ↑') : ''}
                </button>
              ))}
            </div>
          </div>

          {err && <div className="error">{err}</div>}
          {actionMsg && <p className="success service-action-msg" role="status">{actionMsg}</p>}

          {loading && processes.length === 0 ? (
            <p className="muted service-empty">Loading processes…</p>
          ) : rows.length === 0 ? (
            <p className="muted service-empty">{processes.length === 0 ? 'Tidak ada proses yang terlihat.' : 'No processes match the filter.'}</p>
          ) : (
            <div className="process-table">
              <div className={canManage ? 'process-row process-row-manage process-row-head' : 'process-row process-row-head'} aria-hidden="true">
                <span>Process</span>
                <span>User</span>
                <span>CPU</span>
                <span>RAM</span>
                <span>Command</span>
                {canManage && <span>Action</span>}
              </div>
              <div className="process-body" role="list" aria-label="Process list">
                {rows.map(({ process: p, depth }) => (
                  <div key={p.pid} className={canManage ? 'process-row process-row-manage' : 'process-row'} role="listitem">
                    <div className="process-cell process-name-cell" data-label="Process">
                      <span className="process-tree" style={{ marginLeft: Math.max(0, depth - 1) * 16 }} aria-hidden="true">{depth > 0 ? '└' : ''}</span>
                      <span className="process-name-main">
                        <strong>{p.name || `PID ${p.pid}`}</strong>
                        <span className="muted">PID {p.pid} · PPID {p.ppid}</span>
                      </span>
                    </div>
                    <div className="process-cell process-user-cell" data-label="User">{p.user || '—'}</div>
                    <div className="process-cell process-num" data-label="CPU">{p.cpu_percent.toFixed(1)}%</div>
                    <div className="process-cell process-num" data-label="RAM">{bytes(p.memory_bytes)}</div>
                    <div className="process-cell process-command" data-label="Command" title={p.command}>{p.command || '—'}</div>
                    {canManage && (
                      <div className="process-cell process-action" data-label="Action">
                        <button
                          type="button"
                          className="ghost danger"
                          disabled={pendingPid !== null || p.pid <= 1}
                          aria-label={`Kill process ${p.name} PID ${p.pid}`}
                          onClick={() => killProcess(p)}
                        >
                          {pendingPid === p.pid ? 'Killing…' : 'Kill'}
                        </button>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </div>
          )}
        </>
      )}
    </section>
  )
}

import { useCallback, useEffect, useMemo, useState } from 'react'
import { api } from '../api'
import Icon from './Icons'

type ServiceUnit = {
  name: string
  load_state: string
  active_state: string
  sub_state: string
  description?: string
  unit_file_state?: string
}

type ServiceDetail = {
  name: string
  description?: string
  load_state?: string
  active_state?: string
  sub_state?: string
  unit_file_state?: string
  fragment_path?: string
  drop_in_paths?: string[]
  main_pid: number
  exec_main_start_timestamp?: string
  memory_current: number
  cpu_usage_nsec: number
  restart?: string
  restart_usec?: string
  requires?: string[]
  wants?: string[]
  after?: string[]
  before?: string[]
}

type LogEntry = {
  timestamp?: string
  source?: string
  level: string
  unit?: string
  message: string
}

function pillClass(state?: string) {
  if (state === 'active') return 'pill on'
  if (state === 'failed') return 'pill bad'
  return 'pill off'
}

function logTime(ts?: string) {
  if (!ts) return '—'
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ts
  return d.toLocaleString()
}

function formatBytes(n: number) {
  if (!n) return '—'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(v < 10 && i > 0 ? 1 : 0)}${units[i]}`
}

export default function ServiceManager({ deviceId, online, canManage }: { deviceId: string; online: boolean; canManage: boolean }) {
  const [units, setUnits] = useState<ServiceUnit[]>([])
  const [selected, setSelected] = useState('')
  const [detail, setDetail] = useState<ServiceDetail | null>(null)
  const [logs, setLogs] = useState<LogEntry[]>([])
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<'all' | 'active' | 'inactive'>('all')
  const [loading, setLoading] = useState(false)
  const [detailLoading, setDetailLoading] = useState(false)
  const [err, setErr] = useState('')
  const [refreshKey, setRefreshKey] = useState(0)
  const [pendingAction, setPendingAction] = useState('')
  const [actionMsg, setActionMsg] = useState('')

  const loadUnits = useCallback(async () => {
    if (!online) return
    setLoading(true)
    setErr('')
    try {
      const data = await api<{ units: ServiceUnit[] }>(`/api/devices/${deviceId}/services`)
      const list = data.units || []
      setUnits(list)
      setSelected((cur) => (cur && list.some((u) => u.name === cur) ? cur : list[0]?.name || ''))
    } catch (e) {
      setErr((e as Error).message)
      setUnits([])
      setSelected('')
    } finally {
      setLoading(false)
    }
  }, [deviceId, online])

  useEffect(() => {
    loadUnits()
  }, [loadUnits, refreshKey])

  useEffect(() => {
    if (!selected || !online) {
      setDetail(null)
      setLogs([])
      return
    }
    let cancelled = false
    setDetailLoading(true)
    Promise.all([
      api<ServiceDetail>(`/api/devices/${deviceId}/services/${encodeURIComponent(selected)}`),
      api<{ entries: LogEntry[] }>(`/api/devices/${deviceId}/services/${encodeURIComponent(selected)}/logs?lines=200`),
    ])
      .then(([d, l]) => {
        if (cancelled) return
        setDetail(d)
        setLogs(l.entries || [])
        setErr('')
      })
      .catch((e) => {
        if (cancelled) return
        setDetail(null)
        setLogs([])
        setErr((e as Error).message)
      })
      .finally(() => {
        if (!cancelled) setDetailLoading(false)
      })
    return () => { cancelled = true }
  }, [deviceId, selected, online, refreshKey])

  async function runAction(action: string) {
    if (!detail || pendingAction) return
    const destructive = ['stop', 'restart', 'disable'].includes(action)
    if (destructive && !confirm(`${action[0].toUpperCase() + action.slice(1)} service "${detail.name}"?`)) return
    setPendingAction(action)
    setActionMsg('')
    setErr('')
    try {
      await api(`/api/devices/${deviceId}/services/${encodeURIComponent(detail.name)}/action`, {
        method: 'POST',
        body: JSON.stringify({ action }),
      })
      setActionMsg(`Service ${detail.name} berhasil di-${action}.`)
      setRefreshKey((v) => v + 1)
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setPendingAction('')
    }
  }

  const shown = useMemo(() => {
    const q = query.trim().toLowerCase()
    return units.filter((u) => {
      if (filter === 'active' && u.active_state !== 'active') return false
      if (filter === 'inactive' && u.active_state === 'active') return false
      if (!q) return true
      return [u.name, u.description || '', u.active_state, u.sub_state].some((v) => v.toLowerCase().includes(q))
    })
  }, [units, query, filter])

  if (!online) {
    return (
      <div className="empty">
        <Icon name="server" size={30} />
        <h3>Service Manager</h3>
        <p>Perangkat offline. Service hanya bisa dibaca saat device online.</p>
      </div>
    )
  }

  return (
    <div className="service-layout">
      <section className="card service-list-card">
        <div className="service-head">
          <div>
            <h3>Services</h3>
            <p className="muted">{units.length} systemd unit</p>
          </div>
          <button type="button" className="ghost" onClick={() => setRefreshKey((v) => v + 1)} disabled={loading}>
            Refresh
          </button>
        </div>
        <div className="toolbar service-toolbar">
          <label className="search">
            <span className="sr-only">Search services</span>
            <Icon name="search" size={16} />
            <input placeholder="Search services…" value={query} onChange={(e) => setQuery(e.target.value)} />
          </label>
          <div className="tabs" role="group" aria-label="Filter services">
            {(['all', 'active', 'inactive'] as const).map((f) => (
              <button key={f} type="button" className={filter === f ? 'tab active' : 'tab'} onClick={() => setFilter(f)}>
                {f === 'all' ? 'All' : f === 'active' ? 'Active' : 'Inactive'}
              </button>
            ))}
          </div>
        </div>
        {err && !detailLoading && units.length === 0 && <div className="error">{err}</div>}
        {loading && units.length === 0 ? (
          <p className="muted service-empty">Loading services…</p>
        ) : shown.length === 0 ? (
          <p className="muted service-empty">No services match the filter.</p>
        ) : (
          <div className="service-list" role="list">
            {shown.map((u) => (
              <button
                key={u.name}
                type="button"
                role="listitem"
                className={u.name === selected ? 'service-row active' : 'service-row'}
                onClick={() => setSelected(u.name)}
              >
                <span className="service-row-main">
                  <strong>{u.name}</strong>
                  <span>{u.description || '—'}</span>
                </span>
                <span className="service-row-side">
                  <span className={pillClass(u.active_state)}>{u.active_state || u.load_state}</span>
                  <Icon name="chevron-right" size={15} />
                </span>
              </button>
            ))}
          </div>
        )}
      </section>

      <section className="card service-detail-card">
        {!selected ? (
          <p className="muted service-empty">Pilih service untuk melihat detail dan log.</p>
        ) : detailLoading && !detail ? (
          <p className="muted service-empty">Loading detail…</p>
        ) : detail ? (
          <>
            <div className="service-detail-head">
              <div>
                <h3>{detail.name}</h3>
                <p className="muted">{detail.description || '—'}</p>
              </div>
              <span className={pillClass(detail.active_state)}>{detail.active_state || 'unknown'}</span>
            </div>
            {canManage && (
            <div className="service-actions" aria-busy={pendingAction !== ''}>
              {detail.active_state === 'active' ? (
                <>
                  <button type="button" className="ghost" disabled={!!pendingAction} onClick={() => runAction('restart')}>
                    {pendingAction === 'restart' ? 'Restarting…' : 'Restart'}
                  </button>
                  <button type="button" className="ghost danger" disabled={!!pendingAction} onClick={() => runAction('stop')}>
                    {pendingAction === 'stop' ? 'Stopping…' : 'Stop'}
                  </button>
                </>
              ) : (
                <button type="button" disabled={!!pendingAction} onClick={() => runAction('start')}>
                  {pendingAction === 'start' ? 'Starting…' : 'Start'}
                </button>
              )}
              {detail.unit_file_state !== 'enabled' && (
                <button type="button" className="ghost" disabled={!!pendingAction} onClick={() => runAction('enable')}>
                  {pendingAction === 'enable' ? 'Enabling…' : 'Enable'}
                </button>
              )}
              {detail.unit_file_state === 'enabled' && (
                <button type="button" className="ghost" disabled={!!pendingAction} onClick={() => runAction('disable')}>
                  {pendingAction === 'disable' ? 'Disabling…' : 'Disable'}
                </button>
              )}
            </div>
            )}
            {actionMsg && <p className="success service-action-msg" role="status">{actionMsg}</p>}
            {err && <div className="error">{err}</div>}
            <div className="detail-rows service-rows">
              <div className="detail-row"><span>State</span><strong>{detail.active_state || '—'} ({detail.sub_state || '—'})</strong></div>
              <div className="detail-row"><span>Unit file</span><strong>{detail.unit_file_state || '—'}</strong></div>
              <div className="detail-row"><span>Main PID</span><strong>{detail.main_pid || '—'}</strong></div>
              <div className="detail-row"><span>Memory</span><strong>{formatBytes(detail.memory_current)}</strong></div>
              <div className="detail-row"><span>Restart policy</span><strong>{detail.restart || '—'}{detail.restart_usec ? ` · ${detail.restart_usec}` : ''}</strong></div>
              <div className="detail-row"><span>Fragment</span><code>{detail.fragment_path || '—'}</code></div>
              {detail.exec_main_start_timestamp && (
                <div className="detail-row"><span>Started</span><strong>{detail.exec_main_start_timestamp}</strong></div>
              )}
            </div>
            {(detail.requires?.length || detail.wants?.length || detail.after?.length || detail.before?.length) ? (
              <div className="service-deps">
                {detail.requires?.length ? <div><span className="dep-label">Requires</span><div className="dep-chips">{detail.requires.map((x) => <code key={x}>{x}</code>)}</div></div> : null}
                {detail.wants?.length ? <div><span className="dep-label">Wants</span><div className="dep-chips">{detail.wants.map((x) => <code key={x}>{x}</code>)}</div></div> : null}
                {detail.after?.length ? <div><span className="dep-label">After</span><div className="dep-chips">{detail.after.map((x) => <code key={x}>{x}</code>)}</div></div> : null}
                {detail.before?.length ? <div><span className="dep-label">Before</span><div className="dep-chips">{detail.before.map((x) => <code key={x}>{x}</code>)}</div></div> : null}
              </div>
            ) : null}
            <div className="service-logs-head">
              <h3>Journal logs</h3>
              <span className="muted">{logs.length} entries</span>
            </div>
            {logs.length === 0 ? (
              <p className="muted service-empty">No journal entries.</p>
            ) : (
              <div className="log-panel" role="log">
                {logs.map((entry, idx) => (
                  <div key={`${entry.timestamp || idx}-${idx}`} className="log-line">
                    <span className="log-time">{logTime(entry.timestamp)}</span>
                    <span className={`log-level ${entry.level.toLowerCase()}`}>{entry.level}</span>
                    <span className="log-message">{entry.message}</span>
                  </div>
                ))}
              </div>
            )}
          </>
        ) : (
          <p className="muted service-empty">{err || 'Detail service tidak tersedia.'}</p>
        )}
      </section>
    </div>
  )
}

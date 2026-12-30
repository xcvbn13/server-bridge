import { useCallback, useEffect, useMemo, useState } from 'react'
import { api } from '../api'
import { bytes } from '../deviceFormat'
import Icon from './Icons'
import DockerResources from './DockerResources'
import DockerCompose from './DockerCompose'

type DockerOverview = {
  available: boolean
  version?: string
  os?: string
  arch?: string
  containers: number
  running: number
  paused: number
  stopped: number
  images: number
}

type DockerContainer = {
  id: string
  names: string[]
  image: string
  command?: string
  created: number
  state: string
  status: string
  ports?: DockerPort[]
}

type DockerMount = {
  type?: string
  source?: string
  destination?: string
  rw: boolean
}

type DockerNetwork = {
  name: string
  ip_address?: string
  gateway?: string
}

type DockerInspect = {
  id: string
  name: string
  image?: string
  image_id?: string
  created?: string
  state?: string
  running: boolean
  paused: boolean
  restarting: boolean
  health?: string
  exit_code: number
  error?: string
  started_at?: string
  finished_at?: string
  command?: string[]
  entrypoint?: string[]
  env?: string[]
  working_dir?: string
  user?: string
  restart_policy?: string
  restart_max?: number
  privileged: boolean
  log_driver?: string
  memory_limit?: number
  nano_cpus?: number
  mounts?: DockerMount[]
  networks?: DockerNetwork[]
  ports?: string[]
}

type DockerStats = {
  cpu_percent: number
  mem_used: number
  mem_limit: number
  net_rx: number
  net_tx: number
  block_read: number
  block_write: number
  pids: number
}

type LogEntry = {
  timestamp?: string
  level: string
  message: string
}

function containerName(c: DockerContainer) {
  const raw = c.names?.[0] || c.id.slice(0, 12)
  return raw.replace(/^\//, '')
}

function stateClass(state?: string) {
  if (state === 'running') return 'pill on'
  if (state === 'exited' || state === 'dead') return 'pill bad'
  if (state === 'paused' || state === 'restarting') return 'pill warn'
  return 'pill off'
}

function logTime(ts?: string) {
  if (!ts) return '—'
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ts
  return d.toLocaleString()
}


export default function DockerManager({ deviceId, online, canManage }: { deviceId: string; online: boolean; canManage: boolean }) {
  const [overview, setOverview] = useState<DockerOverview | null>(null)
  const [containers, setContainers] = useState<DockerContainer[]>([])
  const [selected, setSelected] = useState('')
  const [inspect, setInspect] = useState<DockerInspect | null>(null)
  const [logs, setLogs] = useState<LogEntry[]>([])
  const [stats, setStats] = useState<DockerStats | null>(null)
  const [filter, setFilter] = useState<'all' | 'running'>('all')
  const [query, setQuery] = useState('')
  const [loading, setLoading] = useState(false)
  const [detailLoading, setDetailLoading] = useState(false)
  const [err, setErr] = useState('')
  const [refreshKey, setRefreshKey] = useState(0)
  const [pendingAction, setPendingAction] = useState('')
  const [actionMsg, setActionMsg] = useState('')
  const [subTab, setSubTab] = useState<'containers' | 'images' | 'volumes' | 'networks' | 'compose'>('containers')

  const loadContainers = useCallback(async () => {
    if (!online) return
    setLoading(true)
    setErr('')
    try {
      const [ov, list] = await Promise.all([
        api<DockerOverview>(`/api/devices/${deviceId}/docker/overview`),
        api<{ containers: DockerContainer[] }>(`/api/devices/${deviceId}/docker/containers?all=1`),
      ])
      setOverview(ov)
      const items = list.containers || []
      setContainers(items)
      setSelected((cur) => (cur && items.some((c) => c.id === cur) ? cur : items[0]?.id || ''))
    } catch (e) {
      setErr((e as Error).message)
      setOverview(null)
      setContainers([])
      setSelected('')
    } finally {
      setLoading(false)
    }
  }, [deviceId, online])

  useEffect(() => {
    loadContainers()
  }, [loadContainers, refreshKey])

  const loadStats = useCallback(async (id: string) => {
    try {
      const s = await api<DockerStats>(`/api/devices/${deviceId}/docker/containers/${encodeURIComponent(id)}/stats`)
      setStats(s)
    } catch {
      setStats(null)
    }
  }, [deviceId])

  useEffect(() => {
    if (!selected || !online) {
      setInspect(null)
      setLogs([])
      setStats(null)
      return
    }
    let cancelled = false
    setDetailLoading(true)
    setActionMsg('')
    Promise.all([
      api<DockerInspect>(`/api/devices/${deviceId}/docker/containers/${encodeURIComponent(selected)}`),
      api<{ entries: LogEntry[] }>(`/api/devices/${deviceId}/docker/containers/${encodeURIComponent(selected)}/logs?tail=200`),
      api<DockerStats>(`/api/devices/${deviceId}/docker/containers/${encodeURIComponent(selected)}/stats`),
    ])
      .then(([i, l, s]) => {
        if (cancelled) return
        setInspect(i)
        setLogs(l.entries || [])
        setStats(s)
        setErr('')
      })
      .catch((e) => {
        if (cancelled) return
        setInspect(null)
        setLogs([])
        setStats(null)
        setErr((e as Error).message)
      })
      .finally(() => {
        if (!cancelled) setDetailLoading(false)
      })
    const timer = window.setInterval(() => {
      if (!cancelled) loadStats(selected)
    }, 5000)
    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [deviceId, selected, online, refreshKey, loadStats])

  const shown = useMemo(() => {
    const q = query.trim().toLowerCase()
    return containers.filter((c) => {
      if (filter === 'running' && c.state !== 'running' && c.state !== 'paused' && c.state !== 'restarting') return false
      if (!q) return true
      return [c.id, containerName(c), c.image, c.state, c.status].some((v) => (v || '').toLowerCase().includes(q))
    })
  }, [containers, filter, query])

  async function runAction(action: string) {
    if (!inspect || pendingAction) return
    if (['stop', 'restart'].includes(action) && !confirm(`${action[0].toUpperCase() + action.slice(1)} container "${inspect.name}"?`)) return
    setPendingAction(action)
    setActionMsg('')
    setErr('')
    try {
      await api(`/api/devices/${deviceId}/docker/containers/${encodeURIComponent(inspect.id)}/action`, {
        method: 'POST',
        body: JSON.stringify({ action }),
      })
      setActionMsg(`Container ${inspect.name} berhasil di-${action}.`)
      setRefreshKey((v) => v + 1)
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setPendingAction('')
    }
  }

  if (!online) {
    return (
      <div className="empty">
        <Icon name="box" size={30} />
        <h3>Docker Management</h3>
        <p>Perangkat offline. Docker hanya bisa dibaca saat device online.</p>
      </div>
    )
  }

  if (!overview) {
    return (
      <div className="empty">
        <span className="module-icon"><Icon name="box" size={20} /></span>
        <h3>Docker Management</h3>
        <p>{loading ? 'Loading Docker…' : err || 'Docker daemon tidak tersedia di perangkat ini.'}</p>
        {!loading && (
          <button type="button" className="ghost" onClick={() => setRefreshKey((v) => v + 1)}>Refresh</button>
        )}
      </div>
    )
  }

  return (
    <>
      <div className="docker-overview">
        <div><span>Engine</span><strong>{overview.version || '—'}</strong></div>
        <div><span>Running</span><strong>{overview.running}</strong></div>
        <div><span>Containers</span><strong>{overview.containers}</strong></div>
        <div><span>Images</span><strong>{overview.images}</strong></div>
        <button type="button" className="ghost" onClick={() => setRefreshKey((v) => v + 1)} disabled={loading}>Refresh</button>
      </div>

      <div className="tabs detail-tabs docker-subtabs" role="tablist" aria-label="Docker resources">
        {([
          ['containers', 'Containers'],
          ['images', 'Images'],
          ['volumes', 'Volumes'],
          ['networks', 'Networks'],
          ['compose', 'Compose'],
        ] as const).map(([key, label]) => (
          <button
            key={key}
            type="button"
            role="tab"
            aria-selected={subTab === key}
            className={subTab === key ? 'tab active' : 'tab'}
            onClick={() => setSubTab(key)}
          >
            {label}
          </button>
        ))}
      </div>

      {subTab === 'compose' ? (
        <DockerCompose deviceId={deviceId} online={online} canManage={canManage} />
      ) : subTab !== 'containers' ? (
        <DockerResources kind={subTab} deviceId={deviceId} online={online} canManage={canManage} />
      ) : (
      <div className="service-layout">
        <section className="card service-list-card">
          <div className="service-head">
            <div>
              <h3>Containers</h3>
              <p className="muted">{containers.length} container · {overview.os || 'Docker'} {overview.arch || ''}</p>
            </div>
          </div>
          <div className="toolbar service-toolbar">
            <label className="search">
              <span className="sr-only">Search containers</span>
              <Icon name="search" size={16} />
              <input placeholder="Search containers…" value={query} onChange={(e) => setQuery(e.target.value)} />
            </label>
            <div className="tabs" role="group" aria-label="Filter containers">
              {(['all', 'running'] as const).map((f) => (
                <button key={f} type="button" className={filter === f ? 'tab active' : 'tab'} onClick={() => setFilter(f)}>
                  {f === 'all' ? 'All' : 'Running'}
                </button>
              ))}
            </div>
          </div>
          {err && containers.length === 0 && <div className="error">{err}</div>}
          {loading && containers.length === 0 ? (
            <p className="muted service-empty">Loading containers…</p>
          ) : shown.length === 0 ? (
            <p className="muted service-empty">No containers match the filter.</p>
          ) : (
            <div className="service-list" role="list">
              {shown.map((c) => {
                const name = containerName(c)
                return (
                  <button
                    key={c.id}
                    type="button"
                    role="listitem"
                    className={c.id === selected ? 'service-row active' : 'service-row'}
                    onClick={() => setSelected(c.id)}
                  >
                    <span className="service-row-main">
                      <strong>{name}</strong>
                      <span>{c.image} · {c.status}</span>
                    </span>
                    <span className="service-row-side">
                      <span className={stateClass(c.state)}>{c.state || 'unknown'}</span>
                      <Icon name="chevron-right" size={15} />
                    </span>
                  </button>
                )
              })}
            </div>
          )}
        </section>

        <section className="card service-detail-card">
          {!selected ? (
            <p className="muted service-empty">Pilih container untuk melihat detail, log, dan statistik.</p>
          ) : detailLoading && !inspect ? (
            <p className="muted service-empty">Loading container detail…</p>
          ) : inspect ? (
            <>
              <div className="service-detail-head">
                <div>
                  <h3>{inspect.name}</h3>
                  <p className="muted">{inspect.image || '—'} · {inspect.id.slice(0, 12)}</p>
                </div>
                <span className={stateClass(inspect.state)}>{inspect.state || 'unknown'}</span>
              </div>
              {canManage && (
                <div className="service-actions" aria-busy={pendingAction !== ''}>
                  {inspect.running && !inspect.paused && (
                    <>
                      <button type="button" className="ghost" disabled={!!pendingAction} onClick={() => runAction('restart')}>
                        {pendingAction === 'restart' ? 'Restarting…' : 'Restart'}
                      </button>
                      <button type="button" className="ghost" disabled={!!pendingAction} onClick={() => runAction('pause')}>
                        {pendingAction === 'pause' ? 'Pausing…' : 'Pause'}
                      </button>
                      <button type="button" className="ghost danger" disabled={!!pendingAction} onClick={() => runAction('stop')}>
                        {pendingAction === 'stop' ? 'Stopping…' : 'Stop'}
                      </button>
                    </>
                  )}
                  {inspect.running && inspect.paused && (
                    <>
                      <button type="button" disabled={!!pendingAction} onClick={() => runAction('unpause')}>
                        {pendingAction === 'unpause' ? 'Unpausing…' : 'Unpause'}
                      </button>
                      <button type="button" className="ghost danger" disabled={!!pendingAction} onClick={() => runAction('stop')}>
                        {pendingAction === 'stop' ? 'Stopping…' : 'Stop'}
                      </button>
                    </>
                  )}
                  {!inspect.running && (
                    <button type="button" disabled={!!pendingAction} onClick={() => runAction('start')}>
                      {pendingAction === 'start' ? 'Starting…' : 'Start'}
                    </button>
                  )}
                </div>
              )}
              {actionMsg && <p className="success service-action-msg" role="status">{actionMsg}</p>}
              {err && <div className="error">{err}</div>}

              {stats && (
                <div className="docker-stats">
                  <div><span>CPU</span><strong>{stats.cpu_percent.toFixed(1)}%</strong></div>
                  <div><span>Memory</span><strong>{bytes(stats.mem_used)}{stats.mem_limit ? ` / ${bytes(stats.mem_limit)}` : ''}</strong></div>
                  <div><span>Net I/O</span><strong>{bytes(stats.net_rx)} / {bytes(stats.net_tx)}</strong></div>
                  <div><span>Block I/O</span><strong>{bytes(stats.block_read)} / {bytes(stats.block_write)}</strong></div>
                  <div><span>PIDs</span><strong>{stats.pids}</strong></div>
                </div>
              )}

              <div className="detail-rows service-rows">
                <div className="detail-row"><span>State</span><strong>{inspect.state || '—'}{inspect.health ? ` · health ${inspect.health}` : ''}</strong></div>
                <div className="detail-row"><span>Restart policy</span><strong>{inspect.restart_policy || '—'}{inspect.restart_max ? ` (${inspect.restart_max})` : ''}</strong></div>
                <div className="detail-row"><span>Log driver</span><strong>{inspect.log_driver || '—'}</strong></div>
                <div className="detail-row"><span>Command</span><code>{(inspect.entrypoint || []).concat(inspect.command || []).join(' ') || '—'}</code></div>
                {inspect.ports?.length ? <div className="detail-row"><span>Ports</span><code>{inspect.ports.join(', ')}</code></div> : null}
                {inspect.networks?.length ? (
                  <div className="detail-row">
                    <span>Networks</span>
                    <strong>{inspect.networks.map((n) => `${n.name}${n.ip_address ? ` (${n.ip_address})` : ''}`).join(', ')}</strong>
                  </div>
                ) : null}
                {inspect.mounts?.length ? (
                  <div className="detail-row">
                    <span>Mounts</span>
                    <code>{inspect.mounts.map((m) => `${m.source || '?'} → ${m.destination || '?'}${m.rw ? '' : ' (ro)'}`).join('\n')}</code>
                  </div>
                ) : null}
                {inspect.env?.length ? (
                  <div className="detail-row detail-row-block">
                    <span>Environment</span>
                    <pre className="env-list">{inspect.env.join('\n')}</pre>
                  </div>
                ) : null}
              </div>

              <div className="service-logs-head">
                <h3>Container logs</h3>
                <span className="muted">{logs.length} entries</span>
              </div>
              {logs.length === 0 ? (
                <p className="muted service-empty">No container log entries.</p>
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
            <p className="muted service-empty">{err || 'Detail container tidak tersedia.'}</p>
          )}
        </section>
      </div>
      )}
    </>
  )
}

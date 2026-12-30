import { useCallback, useEffect, useMemo, useState } from 'react'
import { api } from '../api'
import Icon from './Icons'

type ComposeContainer = {
  id: string
  name: string
  image?: string
  state?: string
  status?: string
}

type ComposeService = {
  name: string
  state?: string
  containers: ComposeContainer[]
}

type ComposeProject = {
  name: string
  working_dir?: string
  config_files?: string[]
  services: ComposeService[]
}

type LogEntry = {
  timestamp?: string
  level: string
  container?: string
  message: string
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

export default function DockerCompose({ deviceId, online, canManage }: { deviceId: string; online: boolean; canManage: boolean }) {
  const [projects, setProjects] = useState<ComposeProject[]>([])
  const [selected, setSelected] = useState('')
  const [project, setProject] = useState<ComposeProject | null>(null)
  const [service, setService] = useState('')
  const [logs, setLogs] = useState<LogEntry[]>([])
  const [query, setQuery] = useState('')
  const [loading, setLoading] = useState(false)
  const [detailLoading, setDetailLoading] = useState(false)
  const [err, setErr] = useState('')
  const [refreshKey, setRefreshKey] = useState(0)
  const [pendingAction, setPendingAction] = useState('')
  const [actionMsg, setActionMsg] = useState('')

  const load = useCallback(async () => {
    if (!online) return
    setLoading(true)
    setErr('')
    try {
      const data = await api<{ projects: ComposeProject[] }>(`/api/devices/${deviceId}/docker/compose`)
      const list = data.projects || []
      setProjects(list)
      setSelected((cur) => (cur && list.some((p) => p.name === cur) ? cur : list[0]?.name || ''))
    } catch (e) {
      setErr((e as Error).message)
      setProjects([])
      setSelected('')
    } finally {
      setLoading(false)
    }
  }, [deviceId, online])

  useEffect(() => {
    load()
  }, [load, refreshKey])

  useEffect(() => {
    if (!selected || !online) {
      setProject(null)
      setService('')
      setLogs([])
      return
    }
    let cancelled = false
    setDetailLoading(true)
    api<ComposeProject>(`/api/devices/${deviceId}/docker/compose/${encodeURIComponent(selected)}`)
      .then((p) => {
        if (cancelled) return
        setProject(p)
        setService((cur) => (cur && p.services?.some((s) => s.name === cur) ? cur : p.services?.[0]?.name || ''))
        setErr('')
      })
      .catch((e) => {
        if (cancelled) return
        setProject(null)
        setErr((e as Error).message)
      })
      .finally(() => {
        if (!cancelled) setDetailLoading(false)
      })
    return () => { cancelled = true }
  }, [deviceId, selected, online, refreshKey])

  useEffect(() => {
    if (!project || !service || !online) {
      setLogs([])
      return
    }
    let cancelled = false
    api<{ entries: LogEntry[] }>(`/api/devices/${deviceId}/docker/compose/${encodeURIComponent(project.name)}/logs?service=${encodeURIComponent(service)}&tail=200`)
      .then((d) => {
        if (!cancelled) setLogs(d.entries || [])
      })
      .catch(() => {
        if (!cancelled) setLogs([])
      })
    return () => { cancelled = true }
  }, [deviceId, project, service, online, refreshKey])

  const shown = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return projects
    return projects.filter((p) => {
      if (p.name.toLowerCase().includes(q)) return true
      return p.services.some((s) => s.name.toLowerCase().includes(q) || s.containers.some((c) => c.name.toLowerCase().includes(q) || (c.image || '').toLowerCase().includes(q)))
    })
  }, [projects, query])

  async function runAction(action: string) {
    if (!project || pendingAction) return
    const label = action === 'up' ? 'up -d' : action
    if (!confirm(`Compose ${label} pada project "${project.name}"?`)) return
    setPendingAction(action)
    setActionMsg('')
    setErr('')
    try {
      await api(`/api/devices/${deviceId}/docker/compose/${encodeURIComponent(project.name)}/action`, {
        method: 'POST',
        body: JSON.stringify({ action }),
      })
      setActionMsg(`Compose ${label} selesai untuk ${project.name}.`)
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
        <h3>Docker Compose</h3>
        <p>Perangkat offline. Compose hanya tersedia saat device online.</p>
      </div>
    )
  }

  return (
    <div className="service-layout">
      <section className="card service-list-card">
        <div className="service-head">
          <div>
            <h3>Compose projects</h3>
            <p className="muted">{projects.length} project</p>
          </div>
          <button type="button" className="ghost" onClick={() => setRefreshKey((v) => v + 1)} disabled={loading}>Refresh</button>
        </div>
        <div className="toolbar service-toolbar">
          <label className="search">
            <span className="sr-only">Search Compose projects</span>
            <Icon name="search" size={16} />
            <input placeholder="Search projects…" value={query} onChange={(e) => setQuery(e.target.value)} />
          </label>
        </div>
        {err && projects.length === 0 && <div className="error">{err}</div>}
        {loading && projects.length === 0 ? (
          <p className="muted service-empty">Loading Compose projects…</p>
        ) : shown.length === 0 ? (
          <p className="muted service-empty">Tidak ada project Compose yang terdeteksi.</p>
        ) : (
          <div className="service-list" role="list">
            {shown.map((p) => (
              <button
                key={p.name}
                type="button"
                role="listitem"
                className={p.name === selected ? 'service-row active' : 'service-row'}
                onClick={() => setSelected(p.name)}
              >
                <span className="service-row-main">
                  <strong>{p.name}</strong>
                  <span>{p.services.length} service · {p.working_dir || '—'}</span>
                </span>
                <span className="service-row-side">
                  <Icon name="chevron-right" size={15} />
                </span>
              </button>
            ))}
          </div>
        )}
      </section>

      <section className="card service-detail-card">
        {!selected ? (
          <p className="muted service-empty">Pilih project Compose untuk melihat detail.</p>
        ) : detailLoading && !project ? (
          <p className="muted service-empty">Loading project detail…</p>
        ) : project ? (
          <>
            <div className="service-detail-head">
              <div>
                <h3>{project.name}</h3>
                <p className="muted">{project.working_dir || 'working directory tidak tersedia'}</p>
              </div>
              <span className="pill off">{project.services.length} services</span>
            </div>
            {canManage && (
              <div className="service-actions" aria-busy={pendingAction !== ''}>
                {(['up', 'restart', 'pull', 'stop', 'start', 'down'] as const).map((action) => (
                  <button
                    key={action}
                    type="button"
                    className={action === 'down' || action === 'stop' ? 'ghost danger' : 'ghost'}
                    disabled={!!pendingAction}
                    onClick={() => runAction(action)}
                  >
                    {pendingAction === action ? `${action}…` : action === 'up' ? 'Up -d' : action[0].toUpperCase() + action.slice(1)}
                  </button>
                ))}
              </div>
            )}
            {actionMsg && <p className="success service-action-msg" role="status">{actionMsg}</p>}
            {err && <div className="error">{err}</div>}

            {project.config_files?.length ? (
              <div className="detail-rows service-rows">
                <div className="detail-row"><span>Config files</span><code>{project.config_files.join('\n')}</code></div>
              </div>
            ) : null}

            <div className="service-logs-head">
              <h3>Services</h3>
              <span className="muted">{project.services.length} service</span>
            </div>
            <div className="compose-services" role="list">
              {project.services.map((s) => (
                <button
                  key={s.name}
                  type="button"
                  role="listitem"
                  className={s.name === service ? 'service-row active' : 'service-row'}
                  onClick={() => setService(s.name)}
                >
                  <span className="service-row-main">
                    <strong>{s.name}</strong>
                    <span>{s.containers.map((c) => c.name).join(', ') || '—'}</span>
                  </span>
                  <span className="service-row-side">
                    <span className={stateClass(s.state)}>{s.state || 'unknown'}</span>
                    {s.containers[0]?.image && <span className="compose-image">{s.containers[0].image}</span>}
                  </span>
                </button>
              ))}
            </div>

            <div className="service-logs-head">
              <h3>Service logs · {service || '—'}</h3>
              <span className="muted">{logs.length} entries</span>
            </div>
            {logs.length === 0 ? (
              <p className="muted service-empty">No log entries untuk service ini.</p>
            ) : (
              <div className="log-panel" role="log">
                {logs.map((entry, idx) => (
                  <div key={`${entry.timestamp || idx}-${idx}`} className="log-line">
                    <span className="log-time">{logTime(entry.timestamp)}</span>
                    <span className={`log-level ${entry.level.toLowerCase()}`}>{entry.level}</span>
                    <span className="log-message">{entry.container ? `[${entry.container}] ` : ''}{entry.message}</span>
                  </div>
                ))}
              </div>
            )}
          </>
        ) : (
          <p className="muted service-empty">{err || 'Detail project tidak tersedia.'}</p>
        )}
      </section>
    </div>
  )
}

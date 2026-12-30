import { useCallback, useEffect, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { api, type Device, type Metrics, type User } from '../api'
import Layout from '../components/Layout'
import Icon from '../components/Icons'
import { ago, bytes, Stat, uptime, usage } from '../deviceFormat'
import ServiceManager from '../components/ServiceManager'
import DockerManager from '../components/DockerManager'

const plannedModules = [
  {
    icon: 'server',
    phase: 'Phase 02',
    status: 'Available',
    title: 'Service Manager',
    description: 'Kelola service Linux tanpa masuk terminal.',
    items: ['List dan status systemd service', 'Start, stop, restart', 'Enable / disable', 'Journal logs, restart policy, dependency'],
  },
  {
    icon: 'box',
    phase: 'Phase 04–06',
    status: 'Available',
    title: 'Docker Management',
    description: 'Kelola container, image, volume, network, dan Compose dari browser.',
    items: ['Lifecycle container dan logs', 'Inspect dan resource usage', 'Image, volume, network', 'Docker Compose management'],
  },
  {
    icon: 'logs',
    phase: 'Phase 07–08',
    status: 'Planned',
    title: 'Log Explorer',
    description: 'Cari dan pantau log sistem maupun aplikasi secara terpusat.',
    items: ['System, app, Docker, Nginx logs', 'Filter level dan keyword', 'Range waktu dan pagination', 'Live streaming via WebSocket'],
  },
]

export default function DeviceDetail({ user, onLogout }: { user: User; onLogout: () => void }) {
  const { id } = useParams()
  const nav = useNavigate()
  const [device, setDevice] = useState<Device | null>(null)
  const [metrics, setMetrics] = useState<Metrics | null>(null)
  const [err, setErr] = useState('')
  const [loading, setLoading] = useState(true)
  const [params, setParams] = useSearchParams()
  const rawTab = params.get('tab')
  const tab: 'overview' | 'services' | 'docker' | 'logs' =
    rawTab === 'services' || rawTab === 'docker' || rawTab === 'logs' ? rawTab : 'overview'
  function setTab(next: 'overview' | 'services' | 'docker' | 'logs') {
    const q = new URLSearchParams(params)
    if (next === 'overview') q.delete('tab')
    else q.set('tab', next)
    setParams(q, { replace: true })
  }

  const load = useCallback(async () => {
    try {
      const list = await api<Device[]>('/api/devices')
      const found = list.find((d) => d.id === id)
      if (!found) {
        setDevice(null)
        setErr('Device not found')
        return
      }
      setDevice(found)
      setErr('')
      if (found.online) {
        const m = await api<Metrics>(`/api/devices/${found.id}/metrics`).catch(() => null)
        setMetrics(m)
      } else {
        setMetrics(null)
      }
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setLoading(false)
    }
  }, [id])

  useEffect(() => {
    load()
    const t = setInterval(load, 2000)
    return () => clearInterval(t)
  }, [load])

  async function rename() {
    if (!device) return
    setErr('')
    const name = prompt('Device name', device.name)?.trim()
    if (!name || name === device.name) return
    try {
      await api(`/api/devices/${device.id}`, { method: 'PATCH', body: JSON.stringify({ name }) })
      await load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function remove() {
    if (!device) return
    setErr('')
    if (!confirm(`Delete "${device.name}"? The Pi has to be enrolled again to reconnect.`)) return
    try {
      await api(`/api/devices/${device.id}`, { method: 'DELETE' })
      nav('/')
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  return (
    <Layout user={user} onLogout={onLogout}>
      {loading && !device ? (
        <div className="empty"><p>Loading device…</p></div>
      ) : !device ? (
        <div className="empty">
          <Icon name="monitor" size={30} />
          <h3>Device not found</h3>
          <p>{err || 'This device may have been removed.'}</p>
          <Link to="/" className="quick-link">Back to devices</Link>
        </div>
      ) : (
        <>
          <div className="page-head">
            <div>
              <div className="detail-title">
                <h2>{device.name}</h2>
                <span className={device.online ? 'pill on' : 'pill off'}>
                  <span className={device.online ? 'dot on' : 'dot off'} />
                  {device.online ? 'online' : 'offline'}
                </span>
              </div>
              <p className="subtitle">{device.hostname || 'unknown host'} · {device.os || 'unknown os'}</p>
            </div>
            <div className="spacer" />
            <button type="button" className="ghost" onClick={() => nav('/')}>
              <Icon name="arrow-left" size={16} />
              All devices
            </button>
          </div>

          {err && <div className="error">{err}</div>}

          <div className="tabs detail-tabs" role="tablist" aria-label="Device detail sections">
            {([
              ['overview', 'Overview'],
              ['services', 'Services'],
              ['docker', 'Docker'],
              ['logs', 'Logs'],
            ] as const).map(([key, label]) => (
              <button
                key={key}
                type="button"
                role="tab"
                aria-selected={tab === key}
                className={tab === key ? 'tab active' : 'tab'}
                onClick={() => setTab(key)}
              >
                {label}
              </button>
            ))}
          </div>

          {tab === 'overview' && (
            <>
              <div className="detail-grid">
                <section className="card detail-card">
                  <div className="detail-card-head">
                    <div>
                      <h3>Device overview</h3>
                      <p>Identitas perangkat dan metrik terbaru.</p>
                    </div>
                  </div>
                  <div className="detail-rows">
                    <div className="detail-row"><span>Hostname</span><strong>{device.hostname || '—'}</strong></div>
                    <div className="detail-row"><span>Operating system</span><strong>{device.os || '—'}</strong></div>
                    <div className="detail-row"><span>Last seen</span><strong>{ago(device.last_seen)}</strong></div>
                    <div className="detail-row"><span>Device ID</span><code>{device.id}</code></div>
                  </div>
                  {device.online && metrics ? (
                    <>
                      <div className="metrics detail-metrics">
                        <Stat label="CPU" value={`${metrics.cpu_percent.toFixed(0)}%`} pct={metrics.cpu_percent} />
                        <Stat label="RAM" value={`${usage(metrics.mem_used, metrics.mem_total).toFixed(0)}%`} pct={usage(metrics.mem_used, metrics.mem_total)} />
                        <Stat label="Disk" value={`${usage(metrics.disk_used, metrics.disk_total).toFixed(0)}%`} pct={usage(metrics.disk_used, metrics.disk_total)} />
                        <Stat label="Temp" value={metrics.temp_c ? `${metrics.temp_c.toFixed(0)}°C` : '—'} pct={metrics.temp_c} />
                      </div>
                      <p className="device-foot">
                        {bytes(metrics.mem_used)}/{bytes(metrics.mem_total)} RAM · swap {metrics.swap_total ? `${usage(metrics.swap_used, metrics.swap_total).toFixed(0)}%` : 'off'} · up {uptime(metrics.uptime_sec)}
                      </p>
                    </>
                  ) : (
                    <p className="detail-offline">Metric belum tersedia karena perangkat offline.</p>
                  )}
                </section>

                <section className="card detail-card">
                  <div className="detail-card-head">
                    <div>
                      <h3>Access & manage</h3>
                      <p>Buka remote tools atau kelola data perangkat.</p>
                    </div>
                  </div>
                  <div className="detail-action-list">
                    <button type="button" disabled={!device.online} onClick={() => nav(`/devices/${device.id}`)}>
                      Open desktop
                    </button>
                    {device.online && (
                      <>
                        <Link className="quick-link detail-tool-link" to={`/devices/${device.id}/terminal`}>
                          <Icon name="terminal" size={16} />
                          Terminal
                        </Link>
                        <Link className="quick-link detail-tool-link" to={`/devices/${device.id}/files`}>
                          <Icon name="folder" size={16} />
                          Files
                        </Link>
                      </>
                    )}
                  </div>
                  {device.can_manage && (
                    <>
                      <div className="detail-divider" />
                      <div className="detail-manage">
                        <button type="button" className="ghost" onClick={rename}>Rename</button>
                        <button type="button" className="ghost danger" onClick={remove}>Delete</button>
                      </div>
                    </>
                  )}
                </section>
              </div>

              <div className="section-head">
                <div>
                  <h3>Management modules</h3>
                  <p className="subtitle">Modul operasi perangkat dari browser.</p>
                </div>
              </div>
              <div className="module-grid">
                {plannedModules.map((m) => (
                  <article key={m.title} className="card module-card">
                    <div className="module-head">
                      <span className="module-icon"><Icon name={m.icon} size={18} /></span>
                      <span className={m.status === 'Available' ? 'pill on' : 'pill off'}>{m.status}</span>
                    </div>
                    <h3>{m.title}</h3>
                    <p>{m.description}</p>
                    <ul className="module-list">
                      {m.items.map((item) => <li key={item}>{item}</li>)}
                    </ul>
                    <span className="module-phase">{m.phase}</span>
                  </article>
                ))}
              </div>
            </>
          )}

          {tab === 'services' && <ServiceManager deviceId={device.id} online={device.online} canManage={!!device.can_manage} />}

          {tab === 'docker' && <DockerManager deviceId={device.id} online={device.online} canManage={!!device.can_manage} />}

          {tab === 'logs' && (() => {
            const module = plannedModules.find((m) => m.title === 'Log Explorer')!
            return (
              <div className="empty module-placeholder">
                <span className="module-icon"><Icon name={module.icon} size={20} /></span>
                <h3>{module.title}</h3>
                <p>{module.description}</p>
                <p className="module-phase">{module.status} · {module.phase}</p>
              </div>
            )
          })()}
        </>
      )}
    </Layout>
  )
}

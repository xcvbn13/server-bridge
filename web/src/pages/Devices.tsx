import { useCallback, useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { api, type Device, type Metrics, type User } from '../api'
import Layout from '../components/Layout'
import Copy from '../components/Copy'
import InstallCommand from '../components/InstallCommand'
import Icon from '../components/Icons'

function ago(ts: string | null) {
  if (!ts) return 'never'
  const s = Math.max(0, (Date.now() - new Date(ts).getTime()) / 1000)
  if (s < 60) return `${Math.round(s)}s ago`
  if (s < 3600) return `${Math.round(s / 60)}m ago`
  if (s < 86400) return `${Math.round(s / 3600)}h ago`
  return `${Math.round(s / 86400)}d ago`
}

function bytes(n: number) {
  if (!n) return '—'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${n.toFixed(n < 10 && i > 0 ? 1 : 0)}${units[i]}`
}

function usage(used: number, total: number) {
  return total > 0 ? Math.min(100, (used / total) * 100) : 0
}

function uptime(sec: number) {
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d}d ${h}h`
  if (h > 0) return `${h}h ${m}m`
  return `${m}m`
}

function Stat({ label, value, pct }: { label: string; value: string; pct: number }) {
  return (
    <div className="metric">
      <span>{label}</span>
      <b>{value}</b>
      <div className="usage-bar"><span style={{ width: `${Math.min(100, Math.max(0, pct))}%` }} /></div>
    </div>
  )
}

type Filter = 'all' | 'online' | 'offline'

export default function Devices({ user, onLogout }: { user: User; onLogout: () => void }) {
  const [devices, setDevices] = useState<Device[]>([])
  const [metrics, setMetrics] = useState<Record<string, Metrics>>({})
  const [err, setErr] = useState('')
  const [token, setToken] = useState('')
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<Filter>('all')
  const nav = useNavigate()

  const load = useCallback(async () => {
    try {
      const list = await api<Device[]>('/api/devices')
      setDevices(list)
      const online = list.filter((d) => d.online)
      const results = await Promise.allSettled(online.map((d) => api<Metrics>(`/api/devices/${d.id}/metrics`)))
      setMetrics((prev) => {
        const next = { ...prev }
        results.forEach((r, i) => {
          if (r.status === 'fulfilled') next[online[i].id] = r.value
        })
        return next
      })
    } catch (e) {
      setErr((e as Error).message)
    }
  }, [])

  useEffect(() => {
    load()
    const t = setInterval(load, 1000)
    return () => clearInterval(t)
  }, [load])

  async function addDevice() {
    setErr('')
    try {
      const r = await api<{ token: string }>('/api/join-tokens', { method: 'POST', body: '{}' })
      setToken(r.token)
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function rename(d: Device) {
    setErr('')
    const name = prompt('Device name', d.name)?.trim()
    if (!name || name === d.name) return
    try {
      await api(`/api/devices/${d.id}`, { method: 'PATCH', body: JSON.stringify({ name }) })
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function remove(d: Device) {
    setErr('')
    if (!confirm(`Delete "${d.name}"? The Pi has to be enrolled again to reconnect.`)) return
    try {
      await api(`/api/devices/${d.id}`, { method: 'DELETE' })
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  const manualCmd = token ? `sudo server-bridge agent --server ${location.origin} --token ${token}` : ''
  const online = devices.filter((d) => d.online)
  const offlineCount = devices.length - online.length
  const live = online.map((d) => metrics[d.id]).filter(Boolean) as Metrics[]
  const avgCpu = live.length ? live.reduce((sum, m) => sum + m.cpu_percent, 0) / live.length : 0
  const memUsed = live.reduce((sum, m) => sum + m.mem_used, 0)
  const memTotal = live.reduce((sum, m) => sum + m.mem_total, 0)
  const diskUsed = live.reduce((sum, m) => sum + m.disk_used, 0)
  const diskTotal = live.reduce((sum, m) => sum + m.disk_total, 0)
  const alerts = online.filter((d) => {
    const m = metrics[d.id]
    if (!m) return false
    return (
      m.cpu_percent >= 85 ||
      usage(m.mem_used, m.mem_total) >= 90 ||
      usage(m.disk_used, m.disk_total) >= 90 ||
      m.temp_c >= 75
    )
  }).length

  const q = query.trim().toLowerCase()
  const shown = devices.filter((d) => {
    if (filter === 'online' && !d.online) return false
    if (filter === 'offline' && d.online) return false
    if (!q) return true
    return [d.name, d.hostname, d.os].some((v) => (v || '').toLowerCase().includes(q))
  })

  return (
    <Layout user={user} onLogout={onLogout}>
      <div className="page-head">
        <div>
          <h2>Devices</h2>
          <p className="subtitle">
            {online.length} of {devices.length} device{devices.length === 1 ? '' : 's'} online
          </p>
        </div>
        <div className="spacer" />
        <button onClick={addDevice}>
          <Icon name="plus" />
          Add device
        </button>
      </div>

      {token && (
        <div className="card token">
          <p className="muted">Choose a desktop mode, then run this on the device (expires in 24h):</p>
          <InstallCommand token={token} />
          <p className="muted">…or enroll manually (restarts the agent; token is single-use):</p>
          <div className="cmd">
            <code>{manualCmd}</code>
            <Copy text={manualCmd} />
          </div>
          <div className="row">
            <button className="ghost" onClick={() => setToken('')}>Dismiss</button>
          </div>
        </div>
      )}

      {err && <div className="error">{err}</div>}

      {devices.length === 0 ? (
        <div className="empty">
          <Icon name="monitor" size={30} />
          <h3>No devices yet</h3>
          <p>Add a device, then run the enrollment command on the remote machine.</p>
        </div>
      ) : (
        <>
          <div className="summary">
            <div className="summary-card">
              <span className="summary-label">Devices online</span>
              <span className="summary-value">{online.length} <small>/ {devices.length}</small></span>
              <span className="summary-sub">{offlineCount} offline</span>
            </div>
            <div className="summary-card">
              <span className="summary-label">Average CPU</span>
              <span className="summary-value">{live.length ? `${avgCpu.toFixed(0)}%` : '—'}</span>
              <span className="summary-sub">{live.length} reporting metrics</span>
              <div className="usage-bar"><span style={{ width: `${avgCpu}%` }} /></div>
            </div>
            <div className="summary-card">
              <span className="summary-label">Memory in use</span>
              <span className="summary-value">{memTotal ? `${usage(memUsed, memTotal).toFixed(0)}%` : '—'}</span>
              <span className="summary-sub">{memTotal ? `${bytes(memUsed)} of ${bytes(memTotal)}` : 'no data'}</span>
              <div className="usage-bar"><span style={{ width: `${usage(memUsed, memTotal)}%` }} /></div>
            </div>
            <div className="summary-card">
              <span className="summary-label">Disk in use</span>
              <span className="summary-value">{diskTotal ? `${usage(diskUsed, diskTotal).toFixed(0)}%` : '—'}</span>
              <span className="summary-sub">{alerts ? `${alerts} device${alerts === 1 ? '' : 's'} need attention` : 'all metrics nominal'}</span>
              <div className="usage-bar"><span style={{ width: `${usage(diskUsed, diskTotal)}%` }} /></div>
            </div>
          </div>

          <div className="toolbar">
            <label className="search">
              <span className="sr-only">Search devices</span>
              <Icon name="search" size={16} />
              <input placeholder="Search by name, host, or OS…" value={query} onChange={(e) => setQuery(e.target.value)} />
            </label>
            <div className="tabs" role="group" aria-label="Filter devices">
              {(['all', 'online', 'offline'] as Filter[]).map((f) => (
                <button key={f} type="button" className={filter === f ? 'tab active' : 'tab'} onClick={() => setFilter(f)}>
                  {f === 'all' ? 'All' : f === 'online' ? 'Online' : 'Offline'}
                </button>
              ))}
            </div>
          </div>

          {shown.length === 0 ? (
            <div className="empty">
              <p>No devices match the current search or filter.</p>
            </div>
          ) : (
            <div className="grid">
              {shown.map((d) => (
                <div key={d.id} className="card device">
                  <div className="device-head">
                    <strong className="device-name">{d.name}</strong>
                    <div className="spacer" />
                    <span className={d.online ? 'pill on' : 'pill off'}>
                      <span className={d.online ? 'dot on' : 'dot off'} />
                      {d.online ? 'online' : 'offline'}
                    </span>
                  </div>
                  <p className="device-meta">{d.hostname || 'unknown host'} · {d.os || 'unknown os'}</p>
                  {d.online && metrics[d.id] ? (() => {
                    const m = metrics[d.id]
                    return (
                      <>
                        <div className="metrics">
                          <Stat label="CPU" value={`${m.cpu_percent.toFixed(0)}%`} pct={m.cpu_percent} />
                          <Stat label="RAM" value={`${usage(m.mem_used, m.mem_total).toFixed(0)}%`} pct={usage(m.mem_used, m.mem_total)} />
                          <Stat label="Disk" value={`${usage(m.disk_used, m.disk_total).toFixed(0)}%`} pct={usage(m.disk_used, m.disk_total)} />
                          <Stat label="Temp" value={m.temp_c ? `${m.temp_c.toFixed(0)}°C` : '—'} pct={m.temp_c} />
                        </div>
                        <p className="device-foot">
                          {bytes(m.mem_used)}/{bytes(m.mem_total)} RAM · swap {m.swap_total ? `${usage(m.swap_used, m.swap_total).toFixed(0)}%` : 'off'} · up {uptime(m.uptime_sec)}
                        </p>
                      </>
                    )
                  })() : (
                    <p className="device-foot">last seen {ago(d.last_seen)}</p>
                  )}
                  <div className="row card-actions">
                    {d.can_manage && (
                      <>
                        <button className="ghost" onClick={() => rename(d)}>Rename</button>
                        <button className="ghost danger" onClick={() => remove(d)}>Delete</button>
                      </>
                    )}
                    <div className="actions-right">
                      {d.online && (
                        <>
                          <Link className="quick-link" to={`/devices/${d.id}/terminal`} title="Open terminal">
                            <Icon name="terminal" size={15} />
                            Terminal
                          </Link>
                          <Link className="quick-link" to={`/devices/${d.id}/files`} title="Browse files">
                            <Icon name="folder" size={15} />
                            Files
                          </Link>
                        </>
                      )}
                      <button disabled={!d.online} onClick={() => nav(`/devices/${d.id}`)}>
                        {d.online ? 'Open desktop' : 'Offline'}
                      </button>
                    </div>
                  </div>
                </div>
              ))}
            </div>
          )}
        </>
      )}
    </Layout>
  )
}

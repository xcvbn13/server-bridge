import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { api } from '../api'
import { bytes } from '../deviceFormat'
import Icon from './Icons'

type Kind = 'images' | 'volumes' | 'networks'

type DockerImage = {
  id: string
  repo_tags?: string[]
  size: number
  created: number
}

type DockerImageInspect = {
  id: string
  repo_tags?: string[]
  repo_digests?: string[]
  architecture?: string
  os?: string
  size: number
  created?: string
  layer_count: number
  labels?: Record<string, string>
}

type DockerVolume = {
  name: string
  driver: string
  mountpoint?: string
  created_at?: string
  labels?: Record<string, string>
}

type DockerNetwork = {
  id: string
  name: string
  driver: string
  scope?: string
  created?: string
  subnets?: string[]
  containers?: string[]
}

function keyOf(kind: Kind, item: any) {
  return kind === 'volumes' ? item?.name || '' : item?.id || ''
}

function titleOf(kind: Kind, item: any) {
  if (kind === 'images') return item?.repo_tags?.[0] || (item?.id || '').replace(/^sha256:/, '').slice(0, 12) || '—'
  if (kind === 'volumes') return item?.name || '—'
  return item?.name || '—'
}

function subOf(kind: Kind, item: any) {
  if (kind === 'images') {
    const created = item?.created ? new Date(item.created * 1000).toLocaleDateString() : '—'
    return `${bytes(item?.size || 0)} · ${created}`
  }
  if (kind === 'volumes') return item?.driver || '—'
  return `${item?.driver || '—'}${item?.scope ? ` · ${item.scope}` : ''}`
}

export default function DockerResources({ kind, deviceId, online, canManage }: { kind: Kind; deviceId: string; online: boolean; canManage: boolean }) {
  const [items, setItems] = useState<any[]>([])
  const [selected, setSelected] = useState('')
  const [detail, setDetail] = useState<any | null>(null)
  const [query, setQuery] = useState('')
  const [loading, setLoading] = useState(false)
  const [detailLoading, setDetailLoading] = useState(false)
  const [err, setErr] = useState('')
  const [refreshKey, setRefreshKey] = useState(0)
  const [pending, setPending] = useState(false)
  const [actionMsg, setActionMsg] = useState('')
  const [name, setName] = useState('')
  const [driver, setDriver] = useState('')
  const [subnet, setSubnet] = useState('')
  const requestRef = useRef(0)

  const base = `/api/devices/${deviceId}/docker/${kind}`
  const listKey = kind === 'images' ? 'images' : kind === 'volumes' ? 'volumes' : 'networks'
  const label = kind === 'images' ? 'Image' : kind === 'volumes' ? 'Volume' : 'Network'

  const load = useCallback(async () => {
    if (!online) return
    const req = ++requestRef.current
    setLoading(true)
    setErr('')
    try {
      const data = await api<Record<string, any[]>>(base)
      if (req !== requestRef.current) return
      const list = data[listKey] || []
      setItems(list)
      const id = (item: any) => keyOf(kind, item)
      setSelected((cur) => (cur && list.some((i) => id(i) === cur) ? cur : list[0] ? id(list[0]) : ''))
    } catch (e) {
      if (req !== requestRef.current) return
      setErr((e as Error).message)
      setItems([])
      setSelected('')
    } finally {
      if (req === requestRef.current) setLoading(false)
    }
  }, [base, listKey, kind, online])

  useEffect(() => {
    load()
    return () => { requestRef.current++ }
  }, [load, refreshKey])

  useEffect(() => {
    if (!selected || !online) {
      setDetail(null)
      return
    }
    let cancelled = false
    setDetailLoading(true)
    api<any>(`${base}/${encodeURIComponent(selected)}`)
      .then((d) => {
        if (!cancelled) {
          setDetail(d)
          setErr('')
        }
      })
      .catch((e) => {
        if (!cancelled) {
          setDetail(null)
          setErr((e as Error).message)
        }
      })
      .finally(() => {
        if (!cancelled) setDetailLoading(false)
      })
    return () => { cancelled = true }
  }, [base, selected, online, refreshKey])

  const shown = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return items
    return items.filter((item) => JSON.stringify(item).toLowerCase().includes(q))
  }, [items, query])

  async function remove() {
    if (!selected || pending) return
    const extra = kind === 'volumes' ? ' Data volume akan hilang permanen.' : ''
    const what = kind === 'images' ? 'Image' : kind === 'volumes' ? 'Volume' : 'Network'
    if (!confirm(`${what} "${selected}" akan dihapus.${extra}`)) return
    setPending(true)
    setActionMsg('')
    setErr('')
    try {
      await api(`${base}/${encodeURIComponent(selected)}`, { method: 'DELETE' })
      setActionMsg(`${what} ${selected} removed.`)
      setRefreshKey((v) => v + 1)
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setPending(false)
    }
  }

  async function create(e: FormEvent) {
    e.preventDefault()
    if (!name.trim() || pending || kind === 'images') return
    setPending(true)
    setActionMsg('')
    setErr('')
    try {
      const body = kind === 'volumes' ? { name: name.trim(), driver: driver.trim() } : { name: name.trim(), driver: driver.trim(), subnet: subnet.trim() }
      await api(base, { method: 'POST', body: JSON.stringify(body) })
      setActionMsg(`${label} ${name.trim()} created.`)
      setName('')
      setRefreshKey((v) => v + 1)
    } catch (e2) {
      setErr((e2 as Error).message)
    } finally {
      setPending(false)
    }
  }

  if (!online) {
    return (
      <div className="empty">
        <Icon name="box" size={30} />
        <h3>Docker {label}s</h3>
        <p>Perangkat offline. Resource Docker hanya tersedia saat device online.</p>
      </div>
    )
  }

  return (
    <div className="resource-pane">
    <div className="service-layout">
      <section className="card service-list-card">
        <div className="service-head">
          <div>
            <h3>{label}s</h3>
            <p className="muted">{items.length} {label.toLowerCase()}</p>
          </div>
          <button type="button" className="ghost" onClick={() => setRefreshKey((v) => v + 1)} disabled={loading}>Refresh</button>
        </div>
        <div className="toolbar service-toolbar">
          <label className="search">
            <span className="sr-only">Search {label}s</span>
            <Icon name="search" size={16} />
            <input placeholder={`Search ${label.toLowerCase()}…`} value={query} onChange={(e) => setQuery(e.target.value)} />
          </label>
        </div>
        {canManage && kind !== 'images' && (
          <form className="resource-create" onSubmit={create}>
            <label>
              <span>Name</span>
              <input value={name} onChange={(e) => setName(e.target.value)} placeholder={kind === 'volumes' ? 'data' : 'backend'} required />
            </label>
            <label>
              <span>Driver</span>
              <input value={driver} onChange={(e) => setDriver(e.target.value)} placeholder={kind === 'volumes' ? 'local' : 'bridge'} />
            </label>
            {kind === 'networks' && (
              <label>
                <span>Subnet</span>
                <input value={subnet} onChange={(e) => setSubnet(e.target.value)} placeholder="10.1.0.0/24 (optional)" />
              </label>
            )}
            <button type="submit" disabled={pending || !name.trim()}>
              {pending ? 'Creating…' : `Create ${label.toLowerCase()}`}
            </button>
          </form>
        )}
        {err && items.length === 0 && <div className="error">{err}</div>}
        {loading && items.length === 0 ? (
          <p className="muted service-empty">Loading {label.toLowerCase()}s…</p>
        ) : shown.length === 0 ? (
          <p className="muted service-empty">No {label.toLowerCase()}s found.</p>
        ) : (
          <div className="service-list" role="list">
            {shown.map((item) => {
              const id = keyOf(kind, item)
              return (
                <button
                  key={id}
                  type="button"
                  role="listitem"
                  className={id === selected ? 'service-row active' : 'service-row'}
                  onClick={() => setSelected(id)}
                >
                  <span className="service-row-main">
                    <strong>{titleOf(kind, item)}</strong>
                    <span>{subOf(kind, item)}</span>
                  </span>
                  <span className="service-row-side">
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
          <p className="muted service-empty">Pilih {label.toLowerCase()} untuk melihat detail.</p>
        ) : detailLoading && !detail ? (
          <p className="muted service-empty">Loading detail…</p>
        ) : detail ? (
          <>
            <div className="service-detail-head">
              <div>
                <h3>{titleOf(kind, detail)}</h3>
                <p className="muted">{subOf(kind, detail)}</p>
              </div>
              {canManage && (
                <button type="button" className="ghost danger" disabled={pending} onClick={remove}>
                  {pending ? 'Removing…' : `Remove ${label.toLowerCase()}`}
                </button>
              )}
            </div>
            {actionMsg && <p className="success service-action-msg" role="status">{actionMsg}</p>}
            {err && <div className="error">{err}</div>}
            <div className="detail-rows service-rows">
              {kind === 'images' && (() => {
                const d = detail as DockerImageInspect
                return (
                  <>
                    <div className="detail-row"><span>ID</span><code>{d.id}</code></div>
                    <div className="detail-row"><span>Tags</span><strong>{d.repo_tags?.join(', ') || '—'}</strong></div>
                    <div className="detail-row"><span>Digest</span><code>{d.repo_digests?.join('\n') || '—'}</code></div>
                    <div className="detail-row"><span>Platform</span><strong>{d.os || '—'} / {d.architecture || '—'}</strong></div>
                    <div className="detail-row"><span>Size</span><strong>{bytes(d.size)}</strong></div>
                    <div className="detail-row"><span>Layers</span><strong>{d.layer_count}</strong></div>
                    {d.created && <div className="detail-row"><span>Created</span><strong>{d.created}</strong></div>}
                    {d.labels && Object.keys(d.labels).length > 0 && (
                      <div className="detail-row detail-row-block">
                        <span>Labels</span>
                        <pre className="env-list">{Object.entries(d.labels).map(([k, v]) => `${k}=${v}`).join('\n')}</pre>
                      </div>
                    )}
                  </>
                )
              })()}
              {kind === 'volumes' && (() => {
                const d = detail as DockerVolume
                return (
                  <>
                    <div className="detail-row"><span>Name</span><strong>{d.name}</strong></div>
                    <div className="detail-row"><span>Driver</span><strong>{d.driver}</strong></div>
                    <div className="detail-row"><span>Mountpoint</span><code>{d.mountpoint || '—'}</code></div>
                    {d.created_at && <div className="detail-row"><span>Created</span><strong>{d.created_at}</strong></div>}
                    {d.labels && Object.keys(d.labels).length > 0 && (
                      <div className="detail-row detail-row-block">
                        <span>Labels</span>
                        <pre className="env-list">{Object.entries(d.labels).map(([k, v]) => `${k}=${v}`).join('\n')}</pre>
                      </div>
                    )}
                  </>
                )
              })()}
              {kind === 'networks' && (() => {
                const d = detail as DockerNetwork
                return (
                  <>
                    <div className="detail-row"><span>Name</span><strong>{d.name}</strong></div>
                    <div className="detail-row"><span>ID</span><code>{d.id}</code></div>
                    <div className="detail-row"><span>Driver</span><strong>{d.driver}</strong></div>
                    <div className="detail-row"><span>Scope</span><strong>{d.scope || '—'}</strong></div>
                    <div className="detail-row"><span>Subnets</span><strong>{d.subnets?.join(', ') || '—'}</strong></div>
                    <div className="detail-row"><span>Containers</span><strong>{d.containers?.join(', ') || '—'}</strong></div>
                    {d.created && <div className="detail-row"><span>Created</span><strong>{d.created}</strong></div>}
                  </>
                )
              })()}
            </div>
          </>
        ) : (
          <p className="muted service-empty">{err || 'Detail tidak tersedia.'}</p>
        )}
      </section>
    </div>
    {(loading || detailLoading) && (
      <div className="resource-loading-overlay" role="status" aria-live="polite">
        <span className="spinner" aria-hidden="true" />
        <span>{loading ? `Memuat ${label.toLowerCase()}…` : 'Memuat detail…'}</span>
      </div>
    )}
    </div>
  )
}

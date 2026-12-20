import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { Link, useParams } from 'react-router-dom'
import { api, type Device, type GroupDetail } from '../api'
import Layout from '../components/Layout'
import type { User } from '../api'
import InstallCommand from '../components/InstallCommand'
import Icon from '../components/Icons'

export default function GroupView({ user, onLogout }: { user: User; onLogout: () => void }) {
  const { id } = useParams()
  const [group, setGroup] = useState<GroupDetail | null>(null)
  const [username, setUsername] = useState('')
  const [err, setErr] = useState('')
  const [token, setToken] = useState('')
  const [devices, setDevices] = useState<Device[]>([])
  const [deviceID, setDeviceID] = useState('')

  const load = useCallback(() => {
    Promise.all([api<GroupDetail>(`/api/groups/${id}`), api<Device[]>('/api/devices')])
      .then(([g, ds]) => {
        setGroup(g)
        setDevices(ds)
      })
      .catch((e) => setErr((e as Error).message))
  }, [id])

  useEffect(() => {
    load()
  }, [load])

  async function addMember(e: FormEvent) {
    e.preventDefault()
    setErr('')
    try {
      await api(`/api/groups/${id}/members`, { method: 'POST', body: JSON.stringify({ username }) })
      setUsername('')
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function removeMember(userId: string) {
    setErr('')
    try {
      await api(`/api/groups/${id}/members/${userId}`, { method: 'DELETE' })
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function removeDevice(d: Device) {
    setErr('')
    if (!confirm(`Delete "${d.name}"? The Pi has to be enrolled again to reconnect.`)) return
    try {
      await api(`/api/devices/${d.id}`, { method: 'DELETE' })
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function toPersonal(d: Device) {
    setErr('')
    if (!confirm(`Move "${d.name}" back to your personal account?`)) return
    try {
      await api(`/api/devices/${d.id}/personal`, { method: 'POST' })
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function addDevice() {
    setErr('')
    try {
      const r = await api<{ token: string }>('/api/join-tokens', {
        method: 'POST',
        body: JSON.stringify({ owner_group_id: id }),
      })
      setToken(r.token)
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function addExistingDevice() {
    if (!deviceID) return
    setErr('')
    try {
      await api(`/api/groups/${id}/devices`, {
        method: 'POST',
        body: JSON.stringify({ device_id: deviceID }),
      })
      setDeviceID('')
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  const personal = devices.filter((d) => d.owner_user_id === user.id && d.owner_user_id !== '')
  const groupDevices = devices.filter((d) => d.owner_group_id === id)

  return (
    <Layout user={user} onLogout={onLogout}>
      <p>
        <Link to="/groups" className="bar-link"><Icon name="arrow-left" size={16} />Groups</Link>
      </p>
      <div className="page-head">
        <div>
          <h2>{group?.name ?? 'Group'}</h2>
          <p className="subtitle">{groupDevices.length} device{groupDevices.length === 1 ? '' : 's'} · {group?.members.length ?? 0} member{group?.members.length === 1 ? '' : 's'}</p>
        </div>
        <div className="spacer" />
        <button onClick={addDevice}>
          <Icon name="plus" />
          Enroll new device
        </button>
      </div>

      {personal.length > 0 && (
        <div className="card form-card">
          <p className="section-label">Add a device you already enrolled into this group</p>
          <div className="row">
            <select aria-label="Device" value={deviceID} onChange={(e) => setDeviceID(e.target.value)} style={{ flex: '1 1 240px' }}>
              <option value="">Select a device…</option>
              {personal.map((d) => (
                <option key={d.id} value={d.id}>
                  {d.name} ({d.online ? 'online' : 'offline'})
                </option>
              ))}
            </select>
            <button disabled={!deviceID} onClick={addExistingDevice}>Add to group</button>
          </div>
          <p className="muted small">Group members get access to this device.</p>
        </div>
      )}

      {token && (
        <div className="card token">
          <p className="muted">Choose a desktop mode, then run this on the device to enroll it into this group (expires in 24h):</p>
          <InstallCommand token={token} />
          <div className="row">
            <button className="ghost" onClick={() => setToken('')}>Dismiss</button>
          </div>
        </div>
      )}

      {err && <div className="error">{err}</div>}

      <h3>Devices</h3>
      {groupDevices.length === 0 ? (
        <div className="empty">
          <Icon name="monitor" size={30} />
          <h3>No devices in this group yet</h3>
          <p>Enroll a new device or add one from your personal devices.</p>
        </div>
      ) : (
        <div className="grid">
          {groupDevices.map((d) => (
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
              <div className="row card-actions">
                {d.can_manage && (
                  <>
                    <button className="ghost" onClick={() => toPersonal(d)}>Move to personal</button>
                    <button className="ghost danger" onClick={() => removeDevice(d)}>Delete</button>
                  </>
                )}
                <div className="actions-right">
                  <Link to={`/devices/${d.id}`} className="button-link">
                    {d.online ? 'Open desktop' : 'View'}
                  </Link>
                </div>
              </div>
            </div>
          ))}
        </div>
      )}

      <h3>Members</h3>
      <form className="card form-card" onSubmit={addMember}>
        <div className="row">
          <label className="field" style={{ flex: '1 1 220px' }}>
            <span className="sr-only">Member username</span>
            <input placeholder="Member username" value={username} onChange={(e) => setUsername(e.target.value)} required />
          </label>
          <button type="submit">
            <Icon name="plus" />
            Add member
          </button>
        </div>
      </form>

      <div className="grid member-grid">
        {(group?.members ?? []).map((m) => (
          <div key={m.id} className="card">
            <div className="row">
              <span className="avatar" aria-hidden="true">{m.username.slice(0, 1).toUpperCase()}</span>
              <strong>{m.username}</strong>
              <div className="spacer" />
              <button className="ghost" onClick={() => removeMember(m.id)}>Remove</button>
            </div>
            <p className="muted small" style={{ marginTop: 8 }}>
              <span className="badge">{m.role}</span>
              {m.id === group?.owner_id ? ' · owner' : ''}
            </p>
          </div>
        ))}
      </div>
    </Layout>
  )
}

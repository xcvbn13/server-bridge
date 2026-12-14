import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { Link, useParams } from 'react-router-dom'
import { api, type Device, type GroupDetail } from '../api'
import Layout from '../components/Layout'
import type { User } from '../api'
import InstallCommand from '../components/InstallCommand'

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
        <Link to="/groups">← Groups</Link>
      </p>
      <div className="row">
        <h2>{group?.name ?? 'Group'}</h2>
        <div className="spacer" />
        <button onClick={addDevice}>Enroll new device</button>
      </div>

      {personal.length > 0 && (
        <div className="card" style={{ marginTop: 16 }}>
          <p className="muted">Add a device you already enrolled into this group:</p>
          <div className="row">
            <select value={deviceID} onChange={(e) => setDeviceID(e.target.value)}>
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
          <button className="ghost" onClick={() => setToken('')}>Dismiss</button>
        </div>
      )}

      {err && <div className="error">{err}</div>}

      <h3>Devices</h3>
      {groupDevices.length === 0 ? (
        <p className="muted">No devices in this group yet.</p>
      ) : (
        <div className="grid">
          {groupDevices.map((d) => (
            <div key={d.id} className="card device">
              <div className="row">
                <strong className="device-name">{d.name}</strong>
                <div className="spacer" />
                <span className={d.online ? 'pill on' : 'pill off'}>
                  <span className={d.online ? 'dot on' : 'dot off'} />
                  {d.online ? 'online' : 'offline'}
                </span>
              </div>
              <p className="muted small">{d.hostname || 'unknown host'} · {d.os || 'unknown os'}</p>
              <div className="row card-actions">
                {d.can_manage && (
                  <>
                    <button className="ghost" onClick={() => toPersonal(d)}>Move to personal</button>
                    <button className="ghost danger" onClick={() => removeDevice(d)}>Delete</button>
                  </>
                )}
                <div className="spacer" />
                <Link to={`/devices/${d.id}`} className="button-link">
                  {d.online ? 'Connect' : 'View'}
                </Link>
              </div>
            </div>
          ))}
        </div>
      )}

      <h3>Members</h3>
      <form className="row" onSubmit={addMember}>
        <input placeholder="member username" value={username} onChange={(e) => setUsername(e.target.value)} />
        <button type="submit">Add member</button>
      </form>

      <div className="grid">
        {(group?.members ?? []).map((m) => (
          <div key={m.id} className="card">
            <div className="row">
              <strong>{m.username}</strong>
              <div className="spacer" />
              <button className="ghost" onClick={() => removeMember(m.id)}>Remove</button>
            </div>
            <p className="muted">
              {m.role}
              {m.id === group?.owner_id ? ' · owner' : ''}
            </p>
          </div>
        ))}
      </div>
    </Layout>
  )
}

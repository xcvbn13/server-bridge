import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { api, type User } from '../api'
import Layout from '../components/Layout'
import Icon from '../components/Icons'

export default function Users({ user, onLogout }: { user: User; onLogout: () => void }) {
  const [users, setUsers] = useState<User[]>([])
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [role, setRole] = useState('user')
  const [err, setErr] = useState('')
  const [msg, setMsg] = useState('')
  const [editing, setEditing] = useState<string | null>(null)
  const [editUsername, setEditUsername] = useState('')
  const [editRole, setEditRole] = useState('user')

  const load = useCallback(() => {
    api<User[]>('/api/users')
      .then(setUsers)
      .catch((e) => setErr((e as Error).message))
  }, [])

  useEffect(load, [load])

  async function create(e: FormEvent) {
    e.preventDefault()
    setErr('')
    setMsg('')
    try {
      await api('/api/users', { method: 'POST', body: JSON.stringify({ username, password, role }) })
      setUsername('')
      setPassword('')
      setRole('user')
      setMsg('Account created')
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  function startEdit(u: User) {
    setErr('')
    setMsg('')
    setEditing(u.id)
    setEditUsername(u.username)
    setEditRole(u.role)
  }

  async function saveEdit(e: FormEvent, u: User) {
    e.preventDefault()
    setErr('')
    setMsg('')
    try {
      await api(`/api/users/${u.id}`, {
        method: 'PATCH',
        body: JSON.stringify({ username: editUsername, role: editRole }),
      })
      if (u.id === user.id) {
        window.location.assign('/')
        return
      }
      setMsg(`Updated ${editUsername}`)
      setEditing(null)
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function resetPassword(u: User) {
    setErr('')
    setMsg('')
    const pw = prompt(`New password for "${u.username}" (min 8):`)
    if (!pw) return
    try {
      await api(`/api/users/${u.id}/password`, { method: 'POST', body: JSON.stringify({ password: pw }) })
      setMsg(`Password reset for ${u.username}`)
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function remove(u: User) {
    setErr('')
    setMsg('')
    if (!confirm(`Delete "${u.username}"? Their personal devices, groups and sessions are removed too.`)) return
    try {
      await api(`/api/users/${u.id}`, { method: 'DELETE' })
      setMsg(`Deleted ${u.username}`)
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  return (
    <Layout user={user} onLogout={onLogout}>
      <div className="page-head">
        <div>
          <h2>Users</h2>
          <p className="subtitle">Registration is closed. Create accounts here and share the credentials.</p>
        </div>
      </div>

      <form className="card form-card" onSubmit={create}>
        <p className="section-label">Create account</p>
        <div className="form-grid">
          <label className="field">
            Username
            <input value={username} onChange={(e) => setUsername(e.target.value)} placeholder="username" autoComplete="off" required />
          </label>
          <label className="field">
            Password
            <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="min 8 characters" autoComplete="new-password" required />
          </label>
          <label className="field">
            Role
            <select value={role} onChange={(e) => setRole(e.target.value)}>
              <option value="user">User</option>
              <option value="admin">Admin</option>
            </select>
          </label>
        </div>
        <div className="row">
          <button type="submit">
            <Icon name="plus" />
            Create user
          </button>
        </div>
      </form>

      {err && <div className="error" role="alert">{err}</div>}
      {msg && <div className="success">{msg}</div>}

      <div className="grid">
        {users.map((u) => (
          <div key={u.id} className="card">
            {editing === u.id ? (
              <form onSubmit={(e) => saveEdit(e, u)} className="form-card" style={{ marginBottom: 0 }}>
                <div className="row">
                  <label className="field" style={{ flex: '1 1 140px' }}>
                    Username
                    <input aria-label="Username" value={editUsername} onChange={(e) => setEditUsername(e.target.value)} />
                  </label>
                  <label className="field" style={{ flex: '1 1 110px' }}>
                    Role
                    <select aria-label="Role" value={editRole} onChange={(e) => setEditRole(e.target.value)}>
                      <option value="user">User</option>
                      <option value="admin">Admin</option>
                    </select>
                  </label>
                </div>
                <div className="row">
                  <button type="submit">Save</button>
                  <button type="button" className="ghost" onClick={() => setEditing(null)}>Cancel</button>
                </div>
              </form>
            ) : (
              <>
                <div className="row">
                  <span className="avatar" aria-hidden="true">{u.username.slice(0, 1).toUpperCase()}</span>
                  <strong>{u.username}</strong>
                  <div className="spacer" />
                  <span className="badge">{u.role}</span>
                </div>
                <div className="row card-actions">
                  <button className="ghost" onClick={() => startEdit(u)}>Edit</button>
                  <button className="ghost" onClick={() => resetPassword(u)}>Reset password</button>
                  {u.id !== user.id && (
                    <button className="ghost danger" onClick={() => remove(u)}>Delete</button>
                  )}
                </div>
              </>
            )}
          </div>
        ))}
      </div>
    </Layout>
  )
}

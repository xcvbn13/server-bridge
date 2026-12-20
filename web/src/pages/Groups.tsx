import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { api, type Group } from '../api'
import Layout from '../components/Layout'
import Icon from '../components/Icons'
import type { User } from '../api'

export default function Groups({ user, onLogout }: { user: User; onLogout: () => void }) {
  const [groups, setGroups] = useState<Group[]>([])
  const [name, setName] = useState('')
  const [err, setErr] = useState('')

  const load = useCallback(() => {
    api<Group[]>('/api/groups')
      .then(setGroups)
      .catch((e) => setErr((e as Error).message))
  }, [])

  useEffect(() => {
    load()
  }, [load])

  async function create(e: FormEvent) {
    e.preventDefault()
    setErr('')
    try {
      await api('/api/groups', { method: 'POST', body: JSON.stringify({ name }) })
      setName('')
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  return (
    <Layout user={user} onLogout={onLogout}>
      <div className="page-head">
        <div>
          <h2>Groups</h2>
          <p className="subtitle">Devices enrolled in a group are reachable by every member.</p>
        </div>
      </div>

      <form className="card form-card" onSubmit={create}>
        <label className="field">
          New group name
          <input value={name} onChange={(e) => setName(e.target.value)} placeholder="e.g. Lab machines" required />
        </label>
        <div className="row">
          <button type="submit">
            <Icon name="plus" />
            Create group
          </button>
        </div>
      </form>

      {err && <div className="error">{err}</div>}

      {(groups ?? []).length === 0 ? (
        <div className="empty">
          <Icon name="users" size={30} />
          <h3>No groups yet</h3>
          <p>Create a group to share devices with other users.</p>
        </div>
      ) : (
        <div className="grid">
          {groups.map((g) => (
            <Link key={g.id} to={`/groups/${g.id}`} className="card list-card">
              <div className="list-card-head">
                <span className="list-card-icon"><Icon name="users" /></span>
                <strong>{g.name}</strong>
                <div className="spacer" />
                <Icon name="chevron-right" size={16} />
              </div>
              <p className="muted">{g.members} member{g.members === 1 ? '' : 's'}</p>
            </Link>
          ))}
        </div>
      )}
    </Layout>
  )
}

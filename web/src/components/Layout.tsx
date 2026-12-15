import type { ReactNode } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { api, type User } from '../api'
import ThemeToggle from './ThemeToggle'

export default function Layout({ children, user, onLogout }: { children: ReactNode; user?: User; onLogout?: () => void }) {
  const nav = useNavigate()
  async function logout() {
    await api('/api/auth/logout', { method: 'POST' }).catch(() => {})
    onLogout?.()
    nav('/login')
  }
  return (
    <div className="page">
      <header className="bar">
        <Link to="/" className="brand" aria-label="Server Bridge home">
          <img src="/favicon.png" alt="" width="38" height="38" />
          <strong>Server Bridge</strong>
        </Link>
        <Link to="/">Devices</Link>
        <Link to="/groups">Groups</Link>
        {user?.role === 'admin' && <Link to="/users">Users</Link>}
        <div className="spacer" />
        <ThemeToggle />
        {user && <span className="muted">{user.username}</span>}
        {onLogout && (
          <button className="ghost" onClick={logout}>
            Sign out
          </button>
        )}
      </header>
      <main className="pagebody">{children}</main>
    </div>
  )
}

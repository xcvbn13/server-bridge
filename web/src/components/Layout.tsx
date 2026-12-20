import type { ReactNode } from 'react'
import { Link, NavLink, useNavigate } from 'react-router-dom'
import { api, type User } from '../api'
import ThemeToggle from './ThemeToggle'
import Version from './Version'
import GitHubLink from './GitHubLink'
import Icon from './Icons'

export default function Layout({ children, user, onLogout }: { children: ReactNode; user?: User; onLogout?: () => void }) {
  const nav = useNavigate()
  async function logout() {
    await api('/api/auth/logout', { method: 'POST' }).catch(() => {})
    onLogout?.()
    nav('/login')
  }
  return (
    <div className="shell">
      <aside className="sidebar">
        <Link to="/" className="brand" aria-label="Server Bridge home">
          <img src="/logo.webp" alt="" width="40" height="40" />
          <span className="brand-text">
            <strong>Server Bridge</strong>
            <span>Remote access</span>
          </span>
        </Link>
        <nav className="nav" aria-label="Primary">
          <NavLink to="/" end>
            <Icon name="monitor" />
            Devices
          </NavLink>
          <NavLink to="/groups">
            <Icon name="users" />
            Groups
          </NavLink>
          {user?.role === 'admin' && (
            <NavLink to="/users">
              <Icon name="user" />
              Users
            </NavLink>
          )}
        </nav>
        <div className="sidebar-foot">
          <Version />
          <GitHubLink />
        </div>
      </aside>
      <div className="content">
        <header className="topbar">
          <div className="spacer" />
          <ThemeToggle />
          {user && (
            <span className="user-chip">
              <span className="avatar" aria-hidden="true">{user.username.slice(0, 1).toUpperCase()}</span>
              <span>{user.username}</span>
            </span>
          )}
          {onLogout && (
            <button className="ghost" onClick={logout} title="Sign out">
              <Icon name="logout" />
              Sign out
            </button>
          )}
        </header>
        <main className="pagebody">{children}</main>
      </div>
    </div>
  )
}

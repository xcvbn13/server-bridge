import { useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { api, type User } from '../api'
import ThemeToggle from '../components/ThemeToggle'
import Version from '../components/Version'
import GitHubLink from '../components/GitHubLink'

export default function Login({ onLogin }: { onLogin: (u: User) => void }) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [err, setErr] = useState('')
  const nav = useNavigate()

  async function submit(e: FormEvent) {
    e.preventDefault()
    setErr('')
    try {
      const u = await api<User>('/api/auth/login', {
        method: 'POST',
        body: JSON.stringify({ username, password }),
      })
      onLogin(u)
      nav('/')
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  return (
    <div className="center">
      <div className="theme-fixed"><ThemeToggle /></div>
      <div className="auth-shell">
        <form className="card auth" onSubmit={submit}>
          <div className="auth-head">
            <img className="auth-logo" src="/logo.webp" alt="" width="52" height="52" />
            <div>
              <h1>Server Bridge</h1>
              <p className="muted">Sign in to reach your devices.</p>
            </div>
          </div>
          <label className="field">
            Username
            <input
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              autoComplete="username"
              autoFocus
              required
            />
          </label>
          <label className="field">
            Password
            <input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoComplete="current-password"
              required
            />
          </label>
          {err && <div className="error" role="alert">{err}</div>}
          <button type="submit">Sign in</button>
          <p className="muted auth-note">
            Registration is closed. To create an account, contact{' '}
            <a href="mailto:imamyabunaiya13@gmail.com">imamyabunaiya13@gmail.com</a>.
          </p>
          <div className="auth-foot">
            <Version />
            <GitHubLink />
          </div>
        </form>
      </div>
    </div>
  )
}

import { useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { api, type User } from '../api'
import ThemeToggle from '../components/ThemeToggle'
import Version from '../components/Version'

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
      <form className="card auth" onSubmit={submit}>
        <img className="auth-logo" src="/logo.webp" alt="Server Bridge" width="230" height="230" />
        <h1 className="sr-only">Server Bridge</h1>
        <p className="muted">Sign in to reach your devices.</p>
        <input placeholder="username" value={username} onChange={(e) => setUsername(e.target.value)} autoFocus />
        <input type="password" placeholder="password" value={password} onChange={(e) => setPassword(e.target.value)} />
        {err && <div className="error">{err}</div>}
        <button type="submit">Sign in</button>
        <p className="muted">
          Registration is closed. To create an account, please contact{' '}
          <a href="mailto:imamyabunaiya13@gmail.com">imamyabunaiya13@gmail.com</a>.
        </p>
        <Version />
      </form>
    </div>
  )
}

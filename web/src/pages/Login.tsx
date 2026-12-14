import { useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { api, type User } from '../api'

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
      <form className="card auth" onSubmit={submit}>
        <h1>Server Bridge</h1>
        <p className="muted">Sign in to reach your devices.</p>
        <input placeholder="username" value={username} onChange={(e) => setUsername(e.target.value)} autoFocus />
        <input type="password" placeholder="password" value={password} onChange={(e) => setPassword(e.target.value)} />
        {err && <div className="error">{err}</div>}
        <button type="submit">Sign in</button>
        <p className="muted">
          Registrasi ditutup. Untuk membuat akun, hubungi{' '}
          <a href="mailto:imamyabunaiya13@gmail.com">imamyabunaiya13@gmail.com</a>.
        </p>
      </form>
    </div>
  )
}

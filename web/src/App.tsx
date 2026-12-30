import { useEffect, useState } from 'react'
import { Navigate, Route, Routes } from 'react-router-dom'
import { api, type User } from './api'
import Login from './pages/Login'
import Users from './pages/Users'
import Devices from './pages/Devices'
import DeviceView from './pages/DeviceView'
import DeviceDetail from './pages/DeviceDetail'
import Groups from './pages/Groups'
import GroupView from './pages/GroupView'
import Terminal from './pages/Terminal'
import Files from './pages/Files'

export default function App() {
  const [user, setUser] = useState<User | null>(null)
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    api<User>('/api/me')
      .then(setUser)
      .catch(() => setUser(null))
      .finally(() => setLoading(false))
  }, [])

  if (loading) return <div className="center">loading…</div>

  const guard = (el: JSX.Element) => (user ? el : <Navigate to="/login" replace />)
  const authPage = (el: JSX.Element) => (user ? <Navigate to="/" replace /> : el)
  const adminPage = (el: JSX.Element) =>
    !user ? <Navigate to="/login" replace /> : user.role === 'admin' ? el : <Navigate to="/" replace />

  return (
    <Routes>
      <Route path="/login" element={authPage(<Login onLogin={setUser} />)} />
      <Route path="/" element={guard(<Devices user={user!} onLogout={() => setUser(null)} />)} />
      <Route path="/users" element={adminPage(<Users user={user!} onLogout={() => setUser(null)} />)} />
      <Route path="/groups" element={guard(<Groups user={user!} onLogout={() => setUser(null)} />)} />
      <Route path="/groups/:id" element={guard(<GroupView user={user!} onLogout={() => setUser(null)} />)} />
      <Route path="/devices/:id" element={guard(<DeviceView />)} />
      <Route path="/devices/:id/details" element={guard(<DeviceDetail user={user!} onLogout={() => setUser(null)} />)} />
      <Route path="/devices/:id/terminal" element={guard(<Terminal />)} />
      <Route path="/devices/:id/files" element={guard(<Files />)} />
      <Route path="*" element={<Navigate to="/" replace />} />
    </Routes>
  )
}

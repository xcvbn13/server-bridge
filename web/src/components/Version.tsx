import { useEffect, useState } from 'react'
import { api } from '../api'

export default function Version() {
  const [version, setVersion] = useState('')
  useEffect(() => {
    api<{ version: string }>('/api/version')
      .then((r) => setVersion(r.version || ''))
      .catch(() => {})
  }, [])
  if (!version) return null
  return <span className="version" title="Server Bridge version">{version}</span>
}

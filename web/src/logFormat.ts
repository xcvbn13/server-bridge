export function logTime(ts?: string) {
  if (!ts) return '—'
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ts
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

export function logLevelClass(level?: string) {
  const l = (level || 'INFO').toUpperCase()
  if (l === 'ERROR' || l === 'FATAL' || l === 'CRITICAL') return 'error'
  if (l === 'WARN' || l === 'WARNING') return 'warn'
  return 'info'
}

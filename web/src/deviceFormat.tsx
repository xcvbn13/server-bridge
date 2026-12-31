export function ago(ts: string | null) {
  if (!ts) return 'never'
  const s = Math.max(0, (Date.now() - new Date(ts).getTime()) / 1000)
  if (s < 60) return `${Math.round(s)}s ago`
  if (s < 3600) return `${Math.round(s / 60)}m ago`
  if (s < 86400) return `${Math.round(s / 3600)}h ago`
  return `${Math.round(s / 86400)}d ago`
}

export function bytes(n: number) {
  if (!n) return '—'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${n.toFixed(n < 10 && i > 0 ? 1 : 0)}${units[i]}`
}

export function usage(used: number, total: number) {
  return total > 0 ? Math.min(100, (used / total) * 100) : 0
}

export function uptime(sec: number) {
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d}d ${h}h`
  if (h > 0) return `${h}h ${m}m`
  return `${m}m`
}

export function Stat({ label, value, pct }: { label: string; value: string; pct: number }) {
  return (
    <div className="metric">
      <span>{label}</span>
      <b>{value}</b>
      <div className="usage-bar"><span style={{ width: `${Math.min(100, Math.max(0, pct))}%` }} /></div>
    </div>
  )
}

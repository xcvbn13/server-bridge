import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { api, type FSEntry } from '../api'
import ThemeToggle from '../components/ThemeToggle'
import Version from '../components/Version'
import GitHubLink from '../components/GitHubLink'
import Icon from '../components/Icons'

function join(dir: string, name: string) {
  return dir === '/' ? `/${name}` : `${dir}/${name}`
}

function parent(dir: string) {
  const parts = dir.split('/').filter(Boolean)
  parts.pop()
  return '/' + parts.join('/')
}

function crumbs(dir: string) {
  const items = [{ label: 'Root', path: '/' }]
  let path = ''
  for (const part of dir.split('/').filter(Boolean)) {
    path += '/' + part
    items.push({ label: part, path })
  }
  return items
}

function bytes(n: number) {
  if (!n) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${n.toFixed(n < 10 && i > 0 ? 1 : 0)} ${units[i]}`
}

function date(ts: number) {
  if (!ts) return '—'
  return new Date(ts * 1000).toLocaleString(undefined, {
    year: 'numeric',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  })
}

export default function Files() {
  const { id } = useParams()
  const [dir, setDir] = useState('/')
  const [entries, setEntries] = useState<FSEntry[]>([])
  const [err, setErr] = useState('')
  const upload = useRef<HTMLInputElement>(null)

  const load = useCallback(
    (path: string) => {
      setErr('')
      api<{ entries: FSEntry[] }>(`/api/devices/${id}/fs/list?path=${encodeURIComponent(path)}`)
        .then((r) => {
          setEntries(r.entries ?? [])
          setDir(path)
        })
        .catch((e) => setErr((e as Error).message))
    },
    [id],
  )

  useEffect(() => {
    load('/')
  }, [load])

  async function doUpload(file: File) {
    setErr('')
    try {
      const res = await fetch(`/api/devices/${id}/fs/upload?path=${encodeURIComponent(join(dir, file.name))}`, {
        method: 'POST',
        credentials: 'same-origin',
        body: file,
      })
      if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error || res.statusText)
      load(dir)
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function mkdir() {
    const name = prompt('New folder name')
    if (!name) return
    await post('mkdir', join(dir, name))
  }

  async function remove(path: string) {
    if (!confirm(`Delete ${path}? This cannot be undone.`)) return
    await post('delete', path)
  }

  async function post(op: string, path: string) {
    setErr('')
    try {
      const res = await fetch(`/api/devices/${id}/fs/${op}?path=${encodeURIComponent(path)}`, {
        method: 'POST',
        credentials: 'same-origin',
      })
      if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error || res.statusText)
      load(dir)
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  const ordered = [...entries].sort((a, b) => {
    if (a.dir !== b.dir) return a.dir ? -1 : 1
    return a.name.localeCompare(b.name)
  })
  const trail = crumbs(dir)

  return (
    <div className="page files-page">
      <header className="bar">
        <Link to={`/devices/${id}`} className="bar-link"><Icon name="arrow-left" size={16} />Back</Link>
        <strong className="bar-title">Files</strong>
        <div className="spacer" />
        <Link to={`/devices/${id}/terminal`} className="bar-link"><Icon name="terminal" size={15} />Terminal</Link>
        <ThemeToggle />
        <GitHubLink />
        <Version />
      </header>

      <main className="pagebody">
        <div className="toolbar files-toolbar">
          <button className="ghost" disabled={dir === '/'} onClick={() => load(parent(dir))}>↑ Up</button>
          <nav className="crumbs" aria-label="Current folder">
            {trail.map((c, i) => (
              <span key={c.path} className="crumbs">
                {i > 0 && <span className="crumb-sep"><Icon name="chevron-right" size={13} /></span>}
                <button
                  type="button"
                  className={i === trail.length - 1 ? 'crumb current' : 'crumb'}
                  onClick={() => load(c.path)}
                  disabled={i === trail.length - 1}
                  aria-current={i === trail.length - 1 ? 'page' : undefined}
                >
                  {c.label}
                </button>
              </span>
            ))}
          </nav>
          <div className="spacer" />
          <button className="ghost" onClick={mkdir}>
            <Icon name="plus" size={15} />
            New folder
          </button>
          <input
            ref={upload}
            type="file"
            style={{ display: 'none' }}
            onChange={(e) => {
              const f = e.target.files?.[0]
              if (f) doUpload(f)
              e.target.value = ''
            }}
          />
          <button onClick={() => upload.current?.click()}>Upload</button>
        </div>

        {err && <div className="error" role="alert">{err}</div>}

        <div className="files-wrap">
          <table className="files">
            <thead>
              <tr>
                <th>Name</th>
                <th>Size</th>
                <th>Modified</th>
                <th className="right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {ordered.map((e) => {
                const full = join(dir, e.name)
                return (
                  <tr key={e.name}>
                    <td className="name-cell">
                      {e.dir ? (
                        <button className="link" onClick={() => load(full)}>
                          <Icon name="folder" size={16} />
                          {e.name}
                        </button>
                      ) : (
                        <a href={`/api/devices/${id}/fs/download?path=${encodeURIComponent(full)}`}>
                          <Icon name="file" size={16} />
                          {e.name}
                        </a>
                      )}
                    </td>
                    <td className="muted">{e.dir ? '—' : bytes(e.size)}</td>
                    <td className="muted">{date(e.mtime)}</td>
                    <td>
                      <div className="file-actions">
                        <button className="ghost danger" onClick={() => remove(full)}>Delete</button>
                      </div>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
          {ordered.length === 0 && (
            <div className="empty" style={{ border: 0, margin: 0 }}>
              <Icon name="folder" size={28} />
              <h3>Empty folder</h3>
              <p>Upload a file or create a folder to get started.</p>
            </div>
          )}
        </div>
      </main>
    </div>
  )
}

import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { api, type FSEntry } from '../api'
import ThemeToggle from '../components/ThemeToggle'
import Version from '../components/Version'

function join(dir: string, name: string) {
  return dir === '/' ? `/${name}` : `${dir}/${name}`
}

function parent(dir: string) {
  const parts = dir.split('/').filter(Boolean)
  parts.pop()
  return '/' + parts.join('/')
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

  return (
    <div className="page">
      <header className="bar">
        <Link to={`/devices/${id}`}>← Back</Link>
        <strong>Files</strong>
        <Version />
        <div className="spacer" />
        <ThemeToggle />
        <Link to={`/devices/${id}/terminal`}>Terminal</Link>
      </header>

      <main className="pagebody">
        <div className="row">
          <button className="ghost" disabled={dir === '/'} onClick={() => load(parent(dir))}>↑ Up</button>
          <code className="path">{dir}</code>
          <div className="spacer" />
          <button className="ghost" onClick={mkdir}>New folder</button>
          <input
            ref={upload}
            type="file"
            style={{ display: 'none' }}
            onChange={(e) => e.target.files?.[0] && doUpload(e.target.files[0])}
          />
          <button onClick={() => upload.current?.click()}>Upload</button>
        </div>

        {err && <div className="error">{err}</div>}

        <table className="files">
          <tbody>
            {entries.map((e) => {
              const full = join(dir, e.name)
              return (
                <tr key={e.name}>
                  <td>
                    {e.dir ? (
                      <button className="link" onClick={() => load(full)}>📁 {e.name}</button>
                    ) : (
                      <a href={`/api/devices/${id}/fs/download?path=${encodeURIComponent(full)}`}>📄 {e.name}</a>
                    )}
                  </td>
                  <td className="muted right">{e.dir ? '' : `${e.size} B`}</td>
                  <td className="right">
                    <button className="ghost" onClick={() => remove(full)}>Delete</button>
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
        {entries.length === 0 && <p className="muted">Empty folder.</p>}
      </main>
    </div>
  )
}

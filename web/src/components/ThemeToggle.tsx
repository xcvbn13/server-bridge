import { useState } from 'react'
import Icon from './Icons'

function current() {
  return document.documentElement.dataset.theme === 'light' ? 'light' : 'dark'
}

export default function ThemeToggle() {
  const [theme, setTheme] = useState(current)
  function toggle() {
    const next = theme === 'dark' ? 'light' : 'dark'
    document.documentElement.dataset.theme = next
    localStorage.setItem('theme', next)
    document.querySelector('meta[name="theme-color"]')?.setAttribute('content', next === 'light' ? '#f4f6fa' : '#0c1017')
    setTheme(next)
  }
  const label = `Switch to ${theme === 'dark' ? 'light' : 'dark'} mode`
  return (
    <button type="button" className="icon-btn" onClick={toggle} title={label} aria-label={label}>
      <Icon name={theme === 'dark' ? 'sun' : 'moon'} />
    </button>
  )
}

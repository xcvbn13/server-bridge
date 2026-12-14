import { useState } from 'react'
import Copy from './Copy'

const modes = {
  auto: {
    label: 'Auto detect',
    warning: 'Detects the desktop only during installation. If no supported desktop is found, only the agent is installed; later session changes require reinstalling with another mode.',
  },
  hybrid: {
    label: 'Hybrid (Wayland + X11)',
    warning: 'Installs both VNC backends and runs only one. Supported Wayland is preferred, with X11 as fallback. GNOME/KDE Wayland still requires an X11 session.',
  },
  wayland: {
    label: 'Wayland only',
    warning: 'Supports labwc, wayfire, and weston only. There is no X11 fallback; GNOME/KDE Wayland or an inactive session leaves remote desktop unavailable.',
  },
  x11: {
    label: 'X11 only',
    warning: 'Shares the active Xorg session and ignores Wayland. The session must remain logged in; switching to Wayland requires reinstalling with hybrid or Wayland mode.',
  },
  dummy: {
    label: 'Dummy X11 (headless)',
    warning: 'Creates a 1920×1080 virtual display and enables LightDM autologin when available. Requires a desktop and LightDM; restarting the display manager or rebooting will disconnect the active desktop session.',
  },
  none: {
    label: 'None (no remote desktop)',
    warning: 'Skips VNC installation completely. Terminal, file transfer, and monitoring remain available, but the desktop cannot be opened until the installer is rerun with a desktop mode.',
  },
} as const

type Mode = keyof typeof modes

export default function InstallCommand({ token }: { token: string }) {
  const [mode, setMode] = useState<Mode>('auto')
  const command = `curl -fsSL ${location.origin}/install.sh | sudo bash -s -- --server ${location.origin} --token ${token} --mode ${mode}`

  return (
    <>
      <label className="muted small install-mode">
        Desktop mode
        <select value={mode} onChange={(e) => setMode(e.target.value as Mode)}>
          {Object.entries(modes).map(([value, item]) => (
            <option key={value} value={value}>{item.label}</option>
          ))}
        </select>
      </label>
      <p className="install-warning" aria-live="polite">
        <strong>{modes[mode].label}:</strong> {modes[mode].warning}
      </p>
      <div className="cmd">
        <code>{command}</code>
        <Copy text={command} />
      </div>
    </>
  )
}

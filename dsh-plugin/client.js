// Settings → Computer Use page and the composer mirror button.
window.__ModuleLoader__.load({
  id: 'dsh-computer-use',
  factory(require) {
    const React = require('react')
    const h = React.createElement
    const PKG = 'computer-use'
    const STATUS_PATH = '/computer-use/status'
    const VIEW_PATH = '/computer-use/view'
    const REFRESH_MS = 10000

    const colors = {
      text: 'var(--dsw-alias-label-primary, #111827)',
      muted: 'var(--dsw-alias-label-secondary, #6b7280)',
      line: 'var(--dsw-alias-settings-card-stroke, #e5e7eb)',
      card: 'var(--dsw-alias-settings-card-fill, transparent)',
      accent: 'var(--dsw-alias-accent-fill, #2563eb)',
      danger: 'var(--dsw-alias-danger-fill, #dc2626)',
      ok: 'var(--dsw-alias-success-fill, #15803d)',
      elevated: 'var(--dsw-alias-bg-elevated, #ffffff)',
    }
    const mono = 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace'

    const styles = {
      root: { display: 'flex', flexDirection: 'column', gap: 12, color: colors.text },
      head: { display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' },
      title: { margin: 0, fontSize: 18, lineHeight: 1.3, fontWeight: 600 },
      intro: { margin: 0, fontSize: 13, color: colors.muted, lineHeight: 1.5 },
      card: {
        border: `1px solid ${colors.line}`, background: colors.card, borderRadius: 12,
        padding: 16, display: 'flex', flexDirection: 'column', gap: 10,
      },
      cardHead: { display: 'flex', alignItems: 'center', gap: 8 },
      cardTitle: { margin: 0, fontSize: 13, fontWeight: 600 },
      row: { display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' },
      grow: { flex: 1, minWidth: 0 },
      label: { fontSize: 13, fontWeight: 500 },
      muted: { color: colors.muted, fontSize: 12, margin: 0, lineHeight: 1.5 },
      mono: { fontFamily: mono, fontSize: 12 },
      btn: {
        padding: '6px 10px', borderRadius: 8, cursor: 'pointer', fontSize: 13,
        border: `1px solid ${colors.line}`, background: 'transparent', color: colors.text,
      },
      primary: {
        padding: '7px 14px', borderRadius: 8, cursor: 'pointer', fontSize: 13,
        border: `1px solid ${colors.accent}`, background: colors.accent, color: '#fff',
      },
      badge: {
        fontSize: 11, padding: '2px 8px', borderRadius: 999,
        border: `1px solid ${colors.line}`, color: colors.muted,
      },
      err: { color: colors.danger, fontSize: 12, margin: 0 },
      ok: { color: colors.ok, fontSize: 12, margin: 0 },
      dot: { width: 8, height: 8, borderRadius: 999, flex: '0 0 auto' },
      checkRow: { display: 'flex', alignItems: 'flex-start', gap: 8 },
      groupTitle: {
        fontSize: 11, fontWeight: 600, letterSpacing: '0.03em', textTransform: 'uppercase',
        color: colors.muted, margin: '6px 0 0',
      },
      cmdRow: { display: 'flex', alignItems: 'baseline', gap: 8, fontSize: 12 },
      cmdPath: { color: colors.muted, fontSize: 11, fontFamily: mono, wordBreak: 'break-all' },
      switch: {
        position: 'relative', width: 40, height: 22, borderRadius: 999, padding: 0, cursor: 'pointer',
        border: `1px solid ${colors.line}`, background: 'rgba(127,127,127,0.20)', flex: '0 0 auto',
        transition: 'background 120ms ease',
      },
      switchOn: { background: colors.accent, borderColor: colors.accent },
      knob: {
        position: 'absolute', top: 2, left: 2, width: 16, height: 16, borderRadius: 999,
        background: '#fff', transition: 'transform 120ms ease', boxShadow: '0 1px 2px rgba(0,0,0,0.25)',
      },
      knobOn: { transform: 'translateX(18px)' },
      mirrorWrap: { position: 'relative', display: 'inline-flex' },
      mirrorBtn: {
        display: 'inline-flex', alignItems: 'center', gap: 6, height: 28, padding: '0 8px',
        borderRadius: 8, border: '1px solid transparent', background: 'transparent', color: colors.text,
        cursor: 'pointer', fontSize: 12, fontFamily: 'inherit', whiteSpace: 'nowrap',
      },
      mirrorBtnHover: { background: 'rgba(127,127,127,0.14)', borderColor: colors.line },
      mirrorBtnBusy: { opacity: 0.6, cursor: 'progress' },
      popover: {
        position: 'absolute', bottom: 'calc(100% + 8px)', right: 0, zIndex: 30,
        width: 260, padding: '8px 10px', borderRadius: 8, fontSize: 12, lineHeight: 1.45,
        border: `1px solid ${colors.line}`, background: colors.elevated, color: colors.text,
        boxShadow: '0 6px 18px rgba(0,0,0,0.18)',
      },
      popoverError: { borderColor: colors.danger, color: colors.danger },
    }

    function useForm(form) {
      const subscribe = React.useCallback((notify) => form.subscribe(notify), [form])
      const read = React.useCallback(() => form.getSnapshot(), [form])
      return React.useSyncExternalStore(subscribe, read, read)
    }

    function isEnabled(snapshot) {
      const value = snapshot?.value && typeof snapshot.value === 'object' ? snapshot.value : {}
      return value.enabled !== false
    }

    async function readJson(response) {
      try {
        return await response.json()
      } catch {
        return {}
      }
    }

    async function fetchStatus() {
      const response = await fetch(STATUS_PATH, {
        credentials: 'same-origin',
        headers: { accept: 'application/json' },
      })
      const body = await readJson(response)
      if (!response.ok || body.ok !== true) {
        throw new Error(body.error || body.message || `HTTP ${response.status}`)
      }
      return body
    }

    async function openMirror() {
      const response = await fetch(VIEW_PATH, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { accept: 'application/json', 'content-type': 'application/json' },
        body: '{}',
      })
      const body = await readJson(response)
      if (!response.ok || body.ok !== true) {
        throw new Error(body.error || body.message || `HTTP ${response.status}`)
      }
      return body
    }

    function MonitorIcon(props) {
      const size = props.size ?? 16
      return h('svg', { width: size, height: size, viewBox: '0 0 16 16', fill: 'none', 'aria-hidden': true, focusable: false },
        h('rect', { x: 1.8, y: 2.5, width: 12.4, height: 8.6, rx: 1.6, stroke: 'currentColor', strokeWidth: 1.4 }),
        h('path', { d: 'M5.5 13.5h5M8 11.1v2.4', stroke: 'currentColor', strokeWidth: 1.4, strokeLinecap: 'round' }))
    }

    function Dot(props) {
      return h('span', {
        style: { ...styles.dot, background: props.ok ? colors.ok : colors.danger },
        'aria-hidden': true,
      })
    }

    function CheckRow(props) {
      return h('div', { style: styles.checkRow },
        h('span', { style: { paddingTop: 4, display: 'inline-flex' } }, h(Dot, { ok: props.ok })),
        h('div', { style: styles.grow },
          h('div', { style: styles.label }, props.label),
          h('div', { style: styles.muted }, props.detail)))
    }

    // ---- Main-screen button (composer, next to the model selector) ------------

    function MirrorButton(props) {
      const form = props.form
      const snapshot = useForm(form)
      const enabled = isEnabled(snapshot)
      const [busy, setBusy] = React.useState(false)
      const [hover, setHover] = React.useState(false)
      const [message, setMessage] = React.useState(null)
      const timerRef = React.useRef(null)

      React.useEffect(() => () => {
        if (timerRef.current !== null) clearTimeout(timerRef.current)
      }, [])

      if (!enabled) return null

      const show = (kind, text) => {
        setMessage({ kind, text })
        if (timerRef.current !== null) clearTimeout(timerRef.current)
        timerRef.current = setTimeout(() => setMessage(null), 6000)
      }

      const onClick = async (event) => {
        event.preventDefault()
        event.stopPropagation()
        if (busy) return
        setBusy(true)
        try {
          const result = await openMirror()
          if (result.alreadyOpen) show('info', 'The agent screen window is already open.')
          else setMessage(null)
        } catch (error) {
          show('error', String(error?.message ?? error))
        } finally {
          setBusy(false)
        }
      }

      const buttonStyle = {
        ...styles.mirrorBtn,
        ...(hover && !busy ? styles.mirrorBtnHover : {}),
        ...(busy ? styles.mirrorBtnBusy : {}),
      }

      return h('div', { style: styles.mirrorWrap },
        h('button', {
          type: 'button',
          style: buttonStyle,
          title: 'View agent screen (:99) in a window on your desktop',
          'aria-label': 'View agent screen (:99)',
          'aria-busy': busy || undefined,
          disabled: busy,
          onMouseEnter: () => setHover(true),
          onMouseLeave: () => setHover(false),
          onMouseDown: (event) => event.preventDefault(),
          onClick,
        }, h(MonitorIcon, { size: 15 }), h('span', null, busy ? 'Opening…' : 'Agent screen')),
        message === null ? null : h('div', {
          role: message.kind === 'error' ? 'alert' : 'status',
          style: message.kind === 'error' ? { ...styles.popover, ...styles.popoverError } : styles.popover,
        }, message.text))
    }

    // ---- Settings page ---------------------------------------------------------

    function Toggle(props) {
      return h('button', {
        type: 'button',
        role: 'switch',
        'aria-checked': props.checked,
        'aria-label': props.label,
        disabled: props.disabled,
        onClick: props.onChange,
        style: { ...styles.switch, ...(props.checked ? styles.switchOn : {}), ...(props.disabled ? { opacity: 0.55, cursor: 'not-allowed' } : {}) },
      }, h('span', { style: { ...styles.knob, ...(props.checked ? styles.knobOn : {}) } }))
    }

    function ConfigPage(props) {
      const form = props.form
      const snapshot = useForm(form)
      const enabled = isEnabled(snapshot)
      const writable = snapshot.writable !== false

      const [saving, setSaving] = React.useState(false)
      const [saveError, setSaveError] = React.useState('')
      const [saveNotice, setSaveNotice] = React.useState('')

      const [status, setStatus] = React.useState(null)
      const [loading, setLoading] = React.useState(true)
      const [statusError, setStatusError] = React.useState('')

      const [mirrorBusy, setMirrorBusy] = React.useState(false)
      const [mirrorError, setMirrorError] = React.useState('')
      const [mirrorNotice, setMirrorNotice] = React.useState('')

      const refresh = React.useCallback(async (quiet) => {
        if (!quiet) setLoading(true)
        try {
          const next = await fetchStatus()
          setStatus(next)
          setStatusError('')
        } catch (error) {
          setStatusError(String(error?.message ?? error))
        } finally {
          setLoading(false)
        }
      }, [])

      React.useEffect(() => {
        void refresh(false)
        const timer = setInterval(() => {
          if (document.visibilityState === 'visible') void refresh(true)
        }, REFRESH_MS)
        return () => clearInterval(timer)
      }, [refresh])

      const toggle = async () => {
        if (saving || !writable) return
        const next = !enabled
        setSaving(true)
        setSaveError('')
        setSaveNotice('')
        try {
          const accepted = await form.set('enabled', next)
          if (!accepted) throw new Error('The settings host refused the change.')
          setSaveNotice(next
            ? 'Computer use enabled: tools, routing rule and mirror button are active again.'
            : 'Computer use disabled: mcp__computer-use__* tools are hidden from agents, the routing rule and mirror button are off.')
          void refresh(true)
        } catch (error) {
          setSaveError(String(error?.message ?? error))
        } finally {
          setSaving(false)
        }
      }

      const startMirror = async () => {
        if (mirrorBusy) return
        setMirrorBusy(true)
        setMirrorError('')
        setMirrorNotice('')
        try {
          const result = await openMirror()
          setMirrorNotice(result.alreadyOpen ? 'The mirror window is already open.' : `Mirror window opened (pid ${result.pid}).`)
          void refresh(true)
        } catch (error) {
          setMirrorError(String(error?.message ?? error))
        } finally {
          setMirrorBusy(false)
        }
      }

      const checks = Array.isArray(status?.checks) ? status.checks : []
      const commands = Array.isArray(status?.commands) ? status.commands : []
      const groups = []
      for (const cmd of commands) {
        let group = groups.find((item) => item.name === cmd.group)
        if (group === undefined) {
          group = { name: cmd.group, items: [] }
          groups.push(group)
        }
        group.items.push(cmd)
      }
      const missing = commands.filter((cmd) => cmd.ok !== true).length
      const viewerRunning = status?.viewer?.running === true

      return h('div', { style: styles.root },
        h('div', { style: styles.head },
          h('h2', { style: styles.title }, 'Computer Use'),
          h('span', { style: styles.badge }, enabled ? 'enabled' : 'disabled')),
        h('p', { style: styles.intro },
          'Gives agents tools for the isolated agent screen :99 (default) and, only when needed, your real desktop :0. ',
          'Disabling hides mcp__computer-use__* tools from agents, removes the routing rule from the system prompt and hides the mirror button.'),

        h('section', { style: styles.card },
          h('div', { style: styles.row },
            h('div', { style: styles.grow },
              h('div', { style: styles.label, id: 'cu-enable-label' }, 'Enable computer use'),
              h('div', { style: styles.muted },
                'Show the computer-use MCP tools to agents and the “Agent screen” button next to the model selector.')),
            h(Toggle, {
              checked: enabled,
              disabled: !writable || saving,
              label: 'Enable computer use',
              onChange: toggle,
            })),
          saving ? h('p', { style: styles.muted, role: 'status' }, 'Saving…') : null,
          saveNotice ? h('p', { style: styles.ok, role: 'status' }, saveNotice) : null,
          saveError ? h('p', { style: styles.err, role: 'alert' }, saveError) : null,
          !writable ? h('p', { style: styles.muted }, 'The settings document is read-only.') : null),

        h('section', { style: styles.card },
          h('div', { style: styles.cardHead },
            h('h3', { style: { ...styles.cardTitle, ...styles.grow } }, 'Status'),
            h('button', {
              type: 'button', style: styles.btn, disabled: loading,
              onClick: () => { void refresh(false) },
            }, loading ? 'Checking…' : 'Refresh')),
          loading && status === null ? h('p', { style: styles.muted, role: 'status' }, 'Checking services and display…') : null,
          statusError ? h('p', { style: styles.err, role: 'alert' }, `Status check failed: ${statusError}`) : null,
          checks.map((check) => h(CheckRow, { key: check.id, ok: check.ok === true, label: check.label, detail: check.detail })),
          h('p', { style: styles.muted },
            `Mirror viewer: ${viewerRunning ? `open (pid ${status.viewer.pid})` : 'closed'}`
            + (status?.checkedAt ? ` · checked ${new Date(status.checkedAt).toLocaleTimeString()}` : '')),

          h('div', { style: { ...styles.row, marginTop: 2 } },
            h('button', {
              type: 'button', style: styles.primary, disabled: mirrorBusy || !enabled,
              title: enabled ? 'Open the :99 agent screen in an interactive window on your desktop' : 'Enable computer use first',
              onClick: startMirror,
            }, mirrorBusy ? 'Opening…' : 'Open agent screen window'),
            h('span', { style: styles.muted }, 'Interactive TigerVNC window on :0: clicks and keys go to :99 (requires tigervnc).')),
          mirrorNotice ? h('p', { style: styles.ok, role: 'status' }, mirrorNotice) : null,
          mirrorError ? h('p', { style: styles.err, role: 'alert' }, mirrorError) : null),

        h('section', { style: styles.card },
          h('div', { style: styles.cardHead },
            h('h3', { style: { ...styles.cardTitle, ...styles.grow } }, 'Packages and commands'),
            h('span', { style: styles.badge }, missing === 0 ? 'all present' : `${missing} missing`)),
          status === null && loading ? h('p', { style: styles.muted, role: 'status' }, 'Checking packages in PATH…') : null,
          groups.map((group) => h('div', { key: group.name },
            h('div', { style: styles.groupTitle }, group.name),
            group.items.map((cmd) => h('div', { key: cmd.name, style: styles.cmdRow },
              h(Dot, { ok: cmd.ok === true }),
              h('span', { style: { ...styles.mono, minWidth: 96 } }, cmd.name),
              h('span', { style: { ...styles.grow, color: colors.muted } }, cmd.label),
              cmd.ok === true
                ? h('span', { style: styles.cmdPath, title: cmd.path }, cmd.path)
                : h('span', { style: { ...styles.cmdPath, color: colors.danger } },
                  cmd.hint ? `missing — ${cmd.hint}` : 'missing')))))))
    }

    return {
      inject: ['slots', 'configForms'],
      apply(ctx) {
        ctx.effect(() => ctx.configForms.whileServed([PKG], () => {
          const disposers = []
          disposers.push(ctx.slots.inject('settings.section', () => ctx.slots.register({
            name: 'settings.section', id: 'computer-use', order: 15, label: 'Computer Use',
            inject: () => ({ form: ctx.configForms.get(PKG) }),
          }, ConfigPage)))
          disposers.push(ctx.slots.inject('settings.section.icon', () => ctx.slots.register({
            name: 'settings.section.icon', id: 'computer-use', order: 15, label: 'Computer Use',
          }, MonitorIcon)))
          disposers.push(ctx.slots.inject('conversation.input.right', () => ctx.slots.register({
            name: 'conversation.input.right', id: 'computer-use-mirror', order: 10, label: 'Agent screen',
            inject: () => ({ form: ctx.configForms.get(PKG) }),
          }, MirrorButton)))
          return () => {
            for (const dispose of disposers.reverse()) {
              try {
                if (typeof dispose === 'function') dispose()
              } catch {}
            }
          }
        }), 'dsh-computer-use:settings')
      },
      __test: { isEnabled },
    }
  },
})

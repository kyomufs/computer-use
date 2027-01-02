// dsh-computer-use: host half of the DSH plugin.
//  - system prompt: when to use :99 (agent screen) and when :0 (user desktop)
//  - GET  /computer-use/status: services, display, mirror, packages
//  - POST /computer-use/view: opens the :99 mirror in a window on :0
//  - config.enabled=false: unloads the computer-use MCP entry and masks tools

import { execFile, spawn } from 'node:child_process'
import { accessSync, constants, existsSync, readdirSync } from 'node:fs'
import net from 'node:net'
import z from '@deepseek-ai/schemastery'

export const name = 'dsh-computer-use'
export const inject = ['systemPrompt', 'webServer']

export const Config = z.object({
  enabled: z.boolean().default(true).description('Enable computer-use tools').volatile(),
})

const MCP_ID = 'mcp-computer-use'
const MCP_PREFIX = 'mcp__computer-use__'
const MIRROR_PORT = 5999
const STATUS_PATH = '/computer-use/status'
const VIEW_PATH = '/computer-use/view'
const PROMPT_ORDER = 18001
const VIEWER_ARGS = ['-Shared', `127.0.0.1:${MIRROR_PORT}`]

export const ROUTING_TEXT = `## Computer use — agent screen :99

Computer-use tools (mcp__computer-use__*) take a required \`screen\` argument: \`"agent"\` is the agent's own isolated screen :99; \`"user"\` is the user's real desktop :0 (Hyprland/Wayland). Tools are loaded on demand: call mcp__computer-use__load_tools before using them.

- Work on \`screen: "agent"\` (:99) by default: launch apps, browse, take screenshots, inspect and drive UI there.
- Use \`screen: "user"\` (:0) only when the task concerns something that exists only on the real desktop (a Wayland/Hyprland app, the user's live session state) or when the user explicitly asks you to work on :0.
- Always follow the user: if they name :0 or :99, use that screen.
- Coordinates in \`windows\`/input are logical compositor coordinates. \`windows\` reports \`workspace\`, \`on_active_workspace\`, \`on_screen\`, \`visible\` and \`occluded_by\`: a window on another workspace has \`on_screen:false\` and is not visible on screenshots of the current screen.
- Reading the screen: start with \`observe\` (read-only; \`auto\` tries AT-SPI \`snapshot\`, then fast compact OCR, then a JPEG frame; \`include_image:false\` skips the frame when text is enough). For semantic work use \`observe\` mode \`a11y\` or \`snapshot\`/\`find\` directly; for OCR-only use \`observe\` mode \`ocr\` (compact \`text\` + flat \`lines[]\` with \`text\`, \`confidence\`, \`bbox_logical\` in global logical coordinates; \`fast\` defaults true; \`detail:"full"\` adds nested blocks/words). OCR is cached by frame content and parameters. Prefer \`screen\` with **no \`window_id\`** so full-screen OCR reads all visible windows reliably; use \`window_id\` only for the focused window on the active workspace (:99 captures it directly, :0 crops the screen) and for window-relative input; \`occluded\`/\`occluded_by\` describe geometric overlap. To read a window on another workspace, focus it or ask for its workspace first.
- Seeing images: for visual understanding (layout, graphics, non-text cues), find the window via \`windows\`, call \`screenshot\` / \`window_screenshot\` (model image is JPEG ≤1280px by default; \`path\` stays the original PNG; pass \`format:"png", max_width:0\` for lossless), and open it with the profile's vision tools (\`vision_describe\`, \`vision_ocr\` from dsh-vision-lite) or your native image input. Use \`vision_ocr\` or \`ocr\`/\`observe\` for text and \`bbox_logical\`. If a vision call stalls or the backend is unavailable, fall back to \`observe\`/\`ocr\` instead of retrying blindly.
- \`window_screenshot\` / \`screenshot\` return a local \`path\`, the JPEG model image (≤1280px by default) and metadata \`source_rect_logical\`, \`image_px\`, \`monitor\`, \`scale\`, \`transform\`, \`occluded\`/\`occluded_by\`. To click an exact OCR line manually, use the center of \`bbox_logical\`; for window-relative clicks subtract the window origin or use \`click\` with \`target_text\` and \`window_id\`.
- Recording: when the user asks to record a screen or a demo, call \`record\` (\`action\`: \`start\`/\`stop\`/\`status\`). \`start\` needs \`screen\` (\`"agent"\` for :99, \`"user"\` for :0) and writes MP4 (H.264) to the returned \`path\` (or pass \`recording_id\` to \`stop\`); \`duration_sec\` 0 means until \`stop\` (max 600). On :99 the default is 10 fps via xwd+ffmpeg; on :0 it is 30 fps via wf-recorder and needs \`confirm: true\` — confirm only when the user asked to record their desktop. Optional \`fps\`, \`region\` \`{x,y,w,h}\`; \`monitor\` (name) and \`audio\` are user-only and \`monitor\` cannot be combined with \`region\`. While recording on :0 the overlay shows a red \`REC mm:ss\` pill; \`status\` lists active and recent recordings.
- Pass \`window_id\` to \`click\`/\`drag\`/\`scroll\`/\`type\`/\`key\` to use window-relative coordinates; the server focuses the window and checks focus before input. \`click\` accepts either \`x,y\` or \`target_text\` (case-insensitive OCR match; optional \`match_index\` for duplicates, \`fast\` defaults true, \`window_id\` for window-relative); when the label is known, prefer \`target_text\` to avoid a separate screenshot/OCR round-trip. Use \`focus_window\` with exactly one of \`window_id\`/\`title\`/\`app\`; \`displays\` lists monitors and \`capabilities\` reports what the screen supports.
- Input on :0 needs \`confirm: true\` in confirm mode; never confirm user-screen actions the user did not ask for. For repeated related actions use \`grant_access\` (window or \`"*"\` session, action list, TTL), pass the returned \`lease_id\` instead of separate confirms, and \`revoke_access\` when done. Use \`batch\` for up to 50 sequential input/focus steps under one confirm or lease; it stops on the first error. Inside \`actions\` you can mix write steps with read-only \`wait_for\`/\`assert\` steps (window, active_window, AT-SPI text or OCR text; \`timeout_ms\`/\`poll_ms\`/\`ms\` for wait_for); assert failure or wait timeout stops the batch with the step number and batch_id. The batch caches the window list (TTL 500 ms), so several actions on the same window avoid repeated window enumeration. Add \`observe:{kind:"screenshot"|"ocr", settle_ms}\` to \`batch\` to get one final frame (JPEG ≤1280px by default) or OCR in the same call instead of a separate read round-trip. For mixed or long text on :0 use \`type\` with \`paste:true\` (wl-copy + Ctrl+V, no layout switch; :99 returns UNSUPPORTED). \`read\` mode never allows input.`

const COMMANDS = [
  { name: 'computer-used', label: 'computer-used', group: 'Runtime', hint: 'put computer-used on PATH' },
  { name: 'agent-desktop', label: 'agent-desktop', group: 'Runtime', hint: 'install agent-desktop on PATH' },
  { name: 'Xvfb', label: 'Xvfb', group: 'Agent screen' },
  { name: 'dbus-daemon', label: 'dbus-daemon', group: 'Agent screen' },
  { name: 'openbox', label: 'openbox', group: 'Agent screen' },
  { name: 'xdpyinfo', label: 'xdpyinfo', group: 'Agent screen' },
  { name: 'xdotool', label: 'xdotool', group: 'Agent screen' },
  { name: 'wmctrl', label: 'wmctrl', group: 'Agent screen' },
  { name: 'import', label: 'ImageMagick import', group: 'Agent screen' },
  { name: 'xterm', label: 'xterm', group: 'Agent screen' },
  { name: 'x11vnc', label: 'x11vnc', group: 'Mirror' },
  { name: 'vncviewer', label: 'vncviewer (TigerVNC)', group: 'Mirror', hint: 'install TigerVNC or another VNC viewer' },
  { name: 'ydotool', label: 'ydotool', group: 'User desktop (:0)' },
  { name: 'ydotoold', label: 'ydotoold', group: 'User desktop (:0)' },
  { name: 'grim', label: 'grim', group: 'User desktop (:0)' },
  { name: 'hyprctl', label: 'hyprctl', group: 'User desktop (:0)' },
  { name: 'tesseract', label: 'tesseract OCR (the ocr tool, eng+rus)', group: 'OCR', hint: 'install tesseract with eng+rus language data' },
  { name: 'computer-use-overlay', label: 'computer-use-overlay (indicator on :0)', group: 'Overlay', hint: 'install computer-use-overlay on PATH' },
  { name: 'ffmpeg', label: 'ffmpeg (record on :99)', group: 'Recording', hint: 'install ffmpeg' },
  { name: 'xwd', label: 'xwd (screen capture for :99 recording)', group: 'Recording', hint: 'install xwd (x11-apps)' },
  { name: 'wf-recorder', label: 'wf-recorder (record on :0)', group: 'Recording', hint: 'install wf-recorder' },
  { name: 'timeout', label: 'timeout (duration_sec for :0 recording)', group: 'Recording' },
]

const EXTRA_BIN_DIRS = [
  `${process.env.HOME ?? ''}/.agent/bin`,
  '/run/current-system/sw/bin',
  '/etc/profiles/per-user/' + (process.env.USER ?? '') + '/bin',
]

const uid = () => (typeof process.getuid === 'function' ? process.getuid() : 1000)
const runtimeDir = () => `/run/user/${uid()}`

function waylandDisplay() {
  try {
    const names = readdirSync(runtimeDir())
    if (names.includes('wayland-1')) return 'wayland-1'
    return names.find((name) => /^wayland-\d+$/.test(name)) ?? 'wayland-1'
  } catch {
    return 'wayland-1'
  }
}

function findCommand(cmd) {
  const dirs = [...(process.env.PATH ?? '').split(':'), ...EXTRA_BIN_DIRS].filter(Boolean)
  for (const dir of new Set(dirs)) {
    const full = `${dir}/${cmd}`
    try {
      accessSync(full, constants.X_OK)
      return full
    } catch {}
  }
  return null
}

function userEnv() {
  return {
    ...process.env,
    XDG_RUNTIME_DIR: runtimeDir(),
    DBUS_SESSION_BUS_ADDRESS: `unix:path=${runtimeDir()}/bus`,
  }
}

function desktopEnv() {
  return {
    ...userEnv(),
    WAYLAND_DISPLAY: waylandDisplay(),
    DISPLAY: ':0',
    XDG_SESSION_TYPE: 'wayland',
  }
}

function run(file, args, { env, timeout = 4000 } = {}) {
  return new Promise((resolve) => {
    execFile(file, args, { env, timeout, encoding: 'utf8' }, (error, stdout, stderr) => {
      resolve({
        ok: !error,
        code: error?.code ?? 0,
        stdout: String(stdout ?? '').trim(),
        stderr: String(stderr ?? '').trim(),
      })
    })
  })
}

function checkTcp(port, host = '127.0.0.1', timeout = 1200) {
  return new Promise((resolve) => {
    const socket = net.connect({ port, host })
    let settled = false
    const done = (ok) => {
      if (settled) return
      settled = true
      socket.destroy()
      resolve(ok)
    }
    socket.setTimeout(timeout)
    socket.once('connect', () => done(true))
    socket.once('timeout', () => done(false))
    socket.once('error', () => done(false))
  })
}

function sendJson(res, status, body) {
  res.statusCode = status
  res.setHeader('content-type', 'application/json; charset=utf-8')
  res.setHeader('cache-control', 'no-store')
  res.end(JSON.stringify(body))
}

function forbidden(res) {
  sendJson(res, 403, { code: 'forbidden', message: 'owner access required' })
}

function methodNotAllowed(res, allowed) {
  res.setHeader('allow', allowed)
  sendJson(res, 405, { code: 'method-not-allowed', message: `method not allowed; use ${allowed}` })
}

let viewer = null

const viewerAlive = () => viewer !== null && viewer.exitCode === null && viewer.signalCode === null

async function openViewer() {
  if (viewerAlive()) {
    return { status: 200, body: { ok: true, alreadyOpen: true, pid: viewer.pid } }
  }
  const viewerPath = findCommand('vncviewer')
  if (viewerPath === null) {
    return {
      status: 503,
      body: {
        ok: false,
        code: 'viewer-missing',
        error: 'vncviewer is not installed. Add pkgs.tigervnc to the computer-use NixOS module and rebuild.',
      },
    }
  }
  if (!(await checkTcp(MIRROR_PORT))) {
    return {
      status: 503,
      body: {
        ok: false,
        code: 'mirror-unavailable',
        error: `The :99 mirror is not listening on 127.0.0.1:${MIRROR_PORT}. Restart agent-screen.service.`,
      },
    }
  }
  const child = spawn(viewerPath, VIEWER_ARGS, { detached: true, stdio: 'ignore', env: desktopEnv() })
  let spawnError = null
  await new Promise((resolve) => {
    child.once('spawn', resolve)
    child.once('error', (error) => {
      spawnError = error
      resolve()
    })
  })
  if (spawnError !== null || child.pid === undefined) {
    return {
      status: 500,
      body: { ok: false, code: 'viewer-failed', error: `Cannot start vncviewer: ${spawnError?.message ?? 'unknown error'}` },
    }
  }
  child.once('exit', () => {
    if (viewer === child) viewer = null
  })
  child.unref()
  viewer = child
  return {
    status: 200,
    body: { ok: true, alreadyOpen: false, pid: child.pid, command: `${viewerPath} ${VIEWER_ARGS.join(' ')}` },
  }
}

async function collectStatus(config) {
  const systemctl = findCommand('systemctl')
  const env = userEnv()
  const [agentScreen, ydotoold, overlay, mirror] = await Promise.all([
    systemctl === null ? null : run(systemctl, ['--user', 'is-active', 'agent-screen'], { env }),
    systemctl === null ? null : run(systemctl, ['--user', 'is-active', 'ydotoold'], { env }),
    systemctl === null ? null : run(systemctl, ['--user', 'is-active', 'computer-use-overlay'], { env }),
    checkTcp(MIRROR_PORT),
  ])
  const serviceCheck = (id, label, result) => {
    if (result === null) return { id, label, ok: false, detail: 'systemctl not found' }
    const state = result.stdout.split('\n').pop() || (result.ok ? 'active' : 'inactive')
    return { id, label, ok: result.ok && state === 'active', detail: state }
  }

  const display99 = existsSync('/tmp/.X11-unix/X99')
  const wayland = waylandDisplay()
  const x0 = existsSync('/tmp/.X11-unix/X0')
  const waylandSocket = existsSync(`${runtimeDir()}/${wayland}`)

  const checks = [
    serviceCheck('agent-screen', 'Agent screen service (agent-screen.service)', agentScreen),
    serviceCheck('ydotoold', 'Input daemon (ydotoold.service)', ydotoold),
    serviceCheck('overlay', 'Overlay on :0 (computer-use-overlay.service)', overlay),
    {
      id: 'display-99',
      label: 'Virtual display :99',
      ok: display99,
      detail: display99 ? 'X socket /tmp/.X11-unix/X99' : 'not running (start agent-screen.service)',
    },
    {
      id: 'mirror',
      label: `Mirror stream 127.0.0.1:${MIRROR_PORT}`,
      ok: mirror,
      detail: mirror ? 'listening' : 'not listening (x11vnc in agent-screen.service)',
    },
    {
      id: 'desktop-0',
      label: 'Your desktop :0 (Wayland + XWayland)',
      ok: x0 && waylandSocket,
      detail: x0 && waylandSocket
        ? `${wayland} + XWayland :0`
        : `${x0 ? '' : 'no X socket /tmp/.X11-unix/X0 '}${waylandSocket ? '' : `no ${runtimeDir()}/${wayland}`}`.trim(),
    },
  ]

  const commands = COMMANDS.map((cmd) => {
    const path = findCommand(cmd.name)
    return { name: cmd.name, label: cmd.label, group: cmd.group, ok: path !== null, path: path ?? '', ...(cmd.hint === undefined ? {} : { hint: cmd.hint }) }
  })

  return {
    ok: true,
    enabled: config.enabled.get(),
    checkedAt: new Date().toISOString(),
    checks,
    commands,
    viewer: { running: viewerAlive(), pid: viewerAlive() ? viewer.pid : null },
  }
}

async function syncMcpEntry(manager, enabled) {
  try {
    const rows = await manager.listPlugins()
    const row = Array.isArray(rows)
      ? rows.find((item) => item.patchId === MCP_ID || item.entryId === MCP_ID || item.entryId === `include:${MCP_ID}`)
      : undefined
    if (row === undefined || row.enabled === enabled) return
    const res = await manager.setPluginEnabled(row.entryId, enabled)
    if (res?.application === 'failed') {
      const reason = res.error?.diagnostic ?? res.error?.code ?? 'unknown error'
      console.warn(`[dsh-computer-use] cannot toggle ${MCP_ID}: ${reason}`)
    }
  } catch (error) {
    console.warn(`[dsh-computer-use] cannot toggle ${MCP_ID}: ${error?.message ?? error}`)
  }
}

export function apply(ctx, config) {
  ctx.inject(['systemPrompt'], (scope) => {
    scope.systemPrompt.section({
      name: 'computer-use:routing',
      order: PROMPT_ORDER,
      interpolate: false,
      text: () => (config.enabled.get() ? ROUTING_TEXT : ''),
    })
  })

  ctx.inject(['tools'], (scope) => {
    scope.tools.guard((exec) => {
      if (config.enabled.get()) return undefined
      const toolName = exec?.name
      if (typeof toolName === 'string' && toolName.startsWith(MCP_PREFIX)) {
        return { reason: 'Computer use is disabled in Settings → Computer Use.' }
      }
      return undefined
    })
  })

  ctx.inject(['pluginManager'], (scope) => {
    const manager = scope.pluginManager
    let current = config.enabled.get()
    void syncMcpEntry(manager, current)
    // The Loader delivers `loader/volatile-update` only to listeners on the
    // updated entry's own fiber context, so listen on `ctx`, not on `scope`.
    ctx.on('loader/volatile-update', () => {
      const next = config.enabled.get()
      if (next === current) return
      current = next
      // The Loader emits this inside an HMR transaction. Calling
      // pluginManager.setPluginEnabled there would fail with "HMR transactions
      // cannot be nested", and the transaction's AsyncLocalStorage context
      // survives plain timers. Leave the context explicitly when HMR is on.
      const run = () => { void syncMcpEntry(manager, next) }
      const hmr = ctx.get('hmr')
      if (hmr !== undefined && hmr.executing !== undefined) hmr.executing.exit(run)
      else setTimeout(run, 25)
    })
  })

  ctx.inject(['webServer'], (scope) => {
    scope.effect(() => scope.webServer.register({
      kind: 'exact',
      auth: 'required',
      path: STATUS_PATH,
      handler: async (req, res, peer) => {
        if (peer?.principal.kind !== 'owner') return forbidden(res)
        if (req.method !== 'GET') return methodNotAllowed(res, 'GET')
        try {
          sendJson(res, 200, await collectStatus(config))
        } catch (error) {
          sendJson(res, 500, { ok: false, error: String(error?.message ?? error) })
        }
      },
    }), 'dsh-computer-use: GET /computer-use/status')

    scope.effect(() => scope.webServer.register({
      kind: 'exact',
      auth: 'required',
      path: VIEW_PATH,
      handler: async (req, res, peer) => {
        if (peer?.principal.kind !== 'owner') return forbidden(res)
        if (req.method !== 'POST') return methodNotAllowed(res, 'POST')
        if (!config.enabled.get()) {
          return sendJson(res, 409, { ok: false, code: 'disabled', error: 'Computer use is turned off in Settings → Computer Use.' })
        }
        const result = await openViewer()
        sendJson(res, result.status, result.body)
      },
    }), 'dsh-computer-use: POST /computer-use/view')
  })
}

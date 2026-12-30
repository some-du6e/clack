// Clack's Slick runtime: the `$slick` module, each plugin's SlickAPI and the
// renderer lifecycle. Slick (https://github.com/3kh0/slick) is GPLv3; this is
// Clack's own implementation of its plugin contract, on top of the TautAPI
// internals (globalThis.__taut) that already run Slack-shaped state, patches,
// thunks and composer hooks against Clack's native UI. All files in js/ are
// concatenated in name order into one function scope (slick.go).

const G = globalThis
const T = G.__taut
const TA = G.TautAPI
const host = G.__clack || {}
const S = (G.__slick = G.__slick || {})

// Go's __clack.slick_* host functions are taken off the global as soon as
// this sees them, so plugin code can't call them around the checks below
// (plugins share one realm, so that is hardening, not isolation; the Go
// side checks what matters: see host.go).
const hostFns = Object.create(null)
const apply = Reflect.apply
function takeHost(key) {
  const fn = host[key]
  if (typeof fn === 'function') {
    hostFns[key] = fn
    try {
      delete host[key]
    } catch {}
  }
  return hostFns[key]
}
for (const key of Object.keys(host)) if (key.startsWith('slick_')) takeHost(key)

/** calls Go host function slick_<name> */
function go(name, ...args) {
  const fn = hostFns['slick_' + name] ?? takeHost('slick_' + name)
  if (typeof fn !== 'function') throw new Error(`[slick] host function slick_${name} is missing`)
  return apply(fn, undefined, args)
}

const errorText = (err) => (err instanceof Error ? err.message : String(err))
const clone = (v) => (v === undefined ? undefined : JSON.parse(JSON.stringify(v)))

// ---- $slick ----

const PLUGIN_APIS = Object.freeze([
  'redux',
  'notifications',
  'rtm',
  'messages',
  'members',
  'channels',
  'blocks',
  'files',
  'elements',
  'menu',
  'modal',
  'react',
  'onMessageSendDelta',
  'onMessageSendBlocks',
  'addSendCheck',
])

class SlickPlugin {
  static authors = ''
  static defaultEnabled = false
  static settings = {}
  static requiredAPIs = PLUGIN_APIS
  static liveSettings = []
  static relaunchSettings = []

  log = (...args) => {
    console.log(`[slick] [${this.constructor.pluginName}]`, ...args)
  }

  constructor(api, config) {
    this.api = api
    this.config = config
  }

  stop() {}

  onSettingsChange(_changed) {}
}

const slickModule = Object.freeze({ __esModule: true, PLUGIN_APIS, SlickPlugin, default: SlickPlugin })
S.module = slickModule
S.SlickPlugin = SlickPlugin

// ---- loading user plugin files ----

// A QuickJS timeout interrupt unwinds past factoryFrom's finally block;
// restore the global queue property so an interrupted load leaves nothing behind.
let activeQueue = null
function restoreQueue(entry) {
  if (entry.previous) Object.defineProperty(G, entry.queue, entry.previous)
  else delete G[entry.queue]
}
host.onInterrupt?.(() => {
  while (activeQueue) {
    const entry = activeQueue
    activeQueue = entry.parent
    restoreQueue(entry)
  }
})

/** runs a plugin file, which pushes one factory onto globalThis[queue] */
function factoryFrom(code, queue, what) {
  const previous = Object.getOwnPropertyDescriptor(G, queue)
  const found = []
  const entry = { queue, previous, parent: activeQueue }
  activeQueue = entry
  G[queue] = found
  try {
    new Function(code)()
  } finally {
    if (activeQueue === entry) activeQueue = entry.parent
    restoreQueue(entry)
  }
  if (found.length !== 1 || typeof found[0] !== 'function') throw new Error(`That file is not a Slick ${what}.`)
  return found[0]
}

const PLUGIN_ID = /^[A-Za-z0-9_.-]{1,100}$/

function rendererClass(code) {
  const factory = factoryFrom(code, '__slickPlugins', 'plugin')
  const PluginClass = factory((name) => {
    if (name === '$slick') return slickModule
    throw new Error(`user plugins can only import $slick, not ${name}`)
  })
  if (!PluginClass) throw new Error('the file has no default-exported plugin class')
  if (typeof PluginClass !== 'function' || !(PluginClass.prototype instanceof SlickPlugin)) {
    throw new Error('plugin does not extend SlickPlugin')
  }
  if (typeof PluginClass.id !== 'string' || !PLUGIN_ID.test(PluginClass.id)) {
    throw new Error(`plugin has an invalid id: ${String(PluginClass.id)}`)
  }
  return PluginClass
}

const strings = (v) => (Array.isArray(v) ? v.filter((x) => typeof x === 'string') : [])

function describe(PluginClass) {
  const settings = PluginClass.settings && typeof PluginClass.settings === 'object' ? PluginClass.settings : {}
  return {
    id: PluginClass.id,
    name: typeof PluginClass.pluginName === 'string' && PluginClass.pluginName ? PluginClass.pluginName : PluginClass.id,
    description: typeof PluginClass.description === 'string' ? PluginClass.description : '',
    category: typeof PluginClass.category === 'string' ? PluginClass.category : null,
    authors: typeof PluginClass.authors === 'string' ? PluginClass.authors : '',
    defaultEnabled: PluginClass.defaultEnabled === true,
    settings: clone(settings),
    liveSettings: strings(PluginClass.liveSettings),
    relaunchSettings: strings(PluginClass.relaunchSettings),
    requiredAPIs: Array.isArray(PluginClass.requiredAPIs) ? strings(PluginClass.requiredAPIs) : [...PLUGIN_APIS],
  }
}

/** id → {Class, instance, scope, config, running, main} */
const plugins = new Map()

/** Go → JS: evaluates a renderer file and returns its metadata */
S.load = (code) => {
  const PluginClass = rendererClass(code)
  const id = PluginClass.id
  const existing = plugins.get(id)
  if (existing?.instance) throw new Error(`${id} is running; stop it before loading new code`)
  plugins.set(id, { ...(existing || {}), Class: PluginClass, instance: null, scope: null })
  return describe(PluginClass)
}

/** Go → JS: just the metadata of a file, without keeping it */
S.describe = (code) => describe(rendererClass(code))

S.unload = async (id) => {
  const entry = plugins.get(id)
  if (!entry) return
  const main = entry.main
  const ctx = main?.ctx
  const current = () => plugins.get(id) === entry && !entry.instance && entry.main === main
  await S.stop(id)
  // A replacement can start during either asynchronous stop hook.
  if (!current() || main?.ctx !== ctx) return
  await S.stopMain(id)
  if (current() && !main?.ctx) plugins.delete(id)
}

// ---- scopes (Slick's: dispose aborts, then reverses registrations) ----

function createScope() {
  let active = true
  const controller = new AbortController()
  const cleanups = new Set()
  return {
    signal: controller.signal,
    track(cleanup) {
      let pending = typeof cleanup === 'function' ? cleanup : null
      const once = () => {
        const run = pending
        if (!run) return
        pending = null
        cleanups.delete(once)
        run()
      }
      if (active) cleanups.add(once)
      else once()
      return once
    },
    dispose() {
      if (!active) return
      active = false
      controller.abort()
      for (const cleanup of [...cleanups].reverse()) {
        try {
          cleanup()
        } catch (err) {
          console.error('[slick] error disposing plugin resource:', err)
        }
      }
    },
  }
}

const LIFECYCLE_MS = 5000
function withTimeout(id, phase, promise) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`[slick] ${id} ${phase} timed out after ${LIFECYCLE_MS}ms`)), LIFECYCLE_MS)
    Promise.resolve(promise).then(
      (v) => {
        clearTimeout(timer)
        resolve(v)
      },
      (e) => {
        clearTimeout(timer)
        reject(e)
      }
    )
  })
}

// ---- lifecycle (Go owns config, order and files; see manager.go) ----

/** Go → JS: start with resolved settings; null, or the error to show */
S.start = async (id, settings) => {
  const entry = plugins.get(id)
  if (!entry?.Class) return `${id} is not loaded`
  if (entry.instance) {
    await S.stop(id)
    if (plugins.get(id) !== entry || entry.instance) return null
  }
  const scope = createScope()
  let instance
  try {
    const config = { ...settings }
    const api = createScopedAPI(entry, id, scope)
    instance = new entry.Class(api, config)
    entry.config = config
    entry.instance = instance
    entry.scope = scope
    await withTimeout(id, 'start', Promise.resolve().then(() => instance.start()))
    // A stop or restart may have taken ownership while start was pending.
    if (entry.scope !== scope) return null
    entry.running = true
    console.log(`[slick] started ${id}`)
    panelPage.update((n) => n + 1)
    return null
  } catch (err) {
    console.error(`[slick] ${id} failed to start:`, err)
    if (entry.scope === scope) await S.stop(id)
    else scope.dispose() // constructor failure, or already stopped
    return errorText(err)
  }
}

/** Go → JS: stop; registrations are disposed before stop() runs, like Slick */
S.stop = async (id) => {
  const entry = plugins.get(id)
  if (!entry) return null
  const { instance, scope } = entry
  entry.instance = null
  entry.scope = null
  entry.running = false
  scope?.dispose()
  panelPage.update((n) => n + 1)
  if (!instance) return null
  try {
    await withTimeout(id, 'stop', Promise.resolve().then(() => instance.stop()))
  } catch (err) {
    console.error(`[slick] ${id} failed to stop cleanly:`, err)
    return errorText(err)
  } finally {
    console.log(`[slick] stopped ${id}`)
  }
  return null
}

/** Go → JS: live settings, every changed key in liveSettings: mutate config in place and call onSettingsChange */
S.live = async (id, settings, changed) => {
  const entry = plugins.get(id)
  if (!entry?.instance) return 'not running'
  Object.assign(entry.config, settings)
  try {
    await withTimeout(id, 'onSettingsChange', Promise.resolve().then(() => entry.instance.onSettingsChange(changed)))
    console.log(`[slick] ${id} applied live settings: ${changed.join(', ')}`)
  } catch (err) {
    console.error(`[slick] ${id} onSettingsChange failed:`, err)
  }
  panelPage.update((n) => n + 1)
  mainSettingsChanged(id, settings)
  return null
}

S.running = () => [...plugins].filter(([, p]) => p.instance).map(([id]) => id)

/**
 * Go → JS, once per runtime: Slack's page around the plugins. Slack's
 * linked stylesheet holds the rules Clack's natives follow (slackc's
 * NativeTransitionsCSS: Snappy collapses the transitions it finds there),
 * and the client's shell elements Clack draws natively are mirrored for
 * DOM queries (Snappy waits for .p-client_workspace before it reads
 * styles). The mirrors draw nothing; what a plugin puts in them is drawn
 * in their place.
 */
let slackSheet = null
S.setPage = (href, css) => {
  const d = G.document
  if (!d?.head || !d.body) return
  if (css) {
    if (!slackSheet) {
      slackSheet = d.createElement('link')
      slackSheet.setAttribute('rel', 'stylesheet')
    }
    host.setSheetText?.(slackSheet, css)
    if (href) slackSheet.setAttribute('href', href)
    if (!slackSheet.isConnected) d.head.insertBefore(slackSheet, d.head.firstChild) // before plugins' styles
  }
  if (!d.querySelector('.p-client_workspace')) {
    const mirror = (cls) => {
      const e = d.createElement('div')
      e.className = cls
      host.markNative?.(e)
      return e
    }
    const client = mirror('p-client_container')
    const ia = mirror('p-ia4_client_container p-ia4_client p-ia')
    const wrap = mirror('p-client_workspace_wrapper')
    wrap.appendChild(mirror('p-client_workspace'))
    ia.appendChild(wrap)
    client.appendChild(ia)
    d.body.insertBefore(client, d.body.firstChild)
  }
}

/**
 * Go → JS: route the UI shows, for location-based lookups
 * (getCurrentChannelId, the active team) and Slack's view state
 * (Taut's setView: ChatTabs' current tab)
 */
S.setRoute = (team, channel, thread, tabView) => {
  const path = team ? `/client/${team}${channel ? '/' + channel : ''}` : '/client'
  try {
    if (G.location?.pathname !== path) G.history?.replaceState?.(G.history.state ?? null, '', path)
  } catch (err) {
    console.warn('[slick] could not set the route', err)
  }
  // tabView: the channel's header tab the window shows (Slick.SetTabView's
  // JSON), "" for the channel itself
  let tab = null
  if (tabView) {
    try {
      tab = JSON.parse(tabView)
    } catch {}
  }
  T.setView?.(channel || '', thread || '', tab)
}

S.introspect = () => ({
  running: S.running(),
  mains: [...plugins].filter(([, p]) => p.main?.running).map(([id]) => id),
  deltaTransforms: deltaTransforms.size,
  documentListeners: documentListeners.size,
  exportHooks: [...exportHooks].flatMap(([name, wraps]) => wraps.map(() => name)),
  mainListeners: [...plugins].reduce((n, [, p]) => n + (p.mainListeners?.size ?? 0), 0),
  protocols: [...protocols.keys()],
  netRules: netRules.size,
  notificationFilters: notificationFilters.size,
  switches: [...switches],
  messageActions: messageActions.size,
  messageMenu: uninstallMessageMenu !== null,
  panels: Object.keys(pluginPanels.get()),
})

// Slick's preload bridge (app/bridge.ts getBridge), for first-party plugins
// built with Slick's shared code bundled in (Snappy reads loader / settings)
const bridge = Object.freeze({
  loader: 'electron',
  loaderVersion: 'clack',
  bridgeVersion: 1,
  safeMode: false,
  paths: {},
  get initialSettings() {
    return go('settingsText')
  },
  readSettings: async () => go('settingsText'),
  writeSettings: async () => false,
  onSettingsChange: () => () => {},
  readUserCss: async () => '',
  writeUserCss: async () => false,
  onUserCssChange: () => () => {},
  openFile: async (title, accept) => (await go('openFile', title ?? '', accept ?? '')) ?? '',
  openCssEditor: async () => false,
  blobStore: (ns) => blobStore(ns),
  plugin: (id) => ({ call: (method, ...args) => callMain(id, method, args), on: (event, cb) => onMainEvent(id, event, cb) }),
  fetch: (url, init) => bridgeFetch(url, init),
})
if (!G.SlickBridge) Object.defineProperty(G, 'SlickBridge', { value: Object.freeze({ claim: () => bridge }), configurable: true })

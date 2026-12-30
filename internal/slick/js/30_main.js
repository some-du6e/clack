// Privileged halves (a plugin's main.ts, SlickMainPlugin): Slick runs them in
// Electron's main process. Clack runs them here, with a MainCtx whose
// capabilities are Go host functions (privileged HTTP, the secret store,
// files, the OS browser) and Clack's own equivalents (notification filters
// over the showNotification thunk, protocol handlers and request rules over
// fetch). Renderer ↔ main traffic is cloned like IPC.

const CAPABILITIES = new Set(['protocol', 'requests', 'frames', 'notifications', 'switches', 'shell', 'net', 'media', 'dialog', 'cookies', 'secrets'])

// ---- what main halves can require ----

const pathShim = (() => {
  const normalize = (p) => {
    const abs = p.startsWith('/')
    const out = []
    for (const part of p.split('/')) {
      if (!part || part === '.') continue
      if (part === '..') out.pop()
      else out.push(part)
    }
    return (abs ? '/' : '') + out.join('/') || (abs ? '/' : '.')
  }
  const basename = (p, ext) => {
    const b = String(p).replace(/\/+$/, '').split('/').pop() ?? ''
    return ext && b.endsWith(ext) ? b.slice(0, -ext.length) : b
  }
  const extname = (p) => {
    const b = basename(p)
    const i = b.lastIndexOf('.')
    return i > 0 ? b.slice(i) : ''
  }
  const shim = {
    sep: '/',
    delimiter: ':',
    normalize,
    join: (...parts) => normalize(parts.filter((x) => x !== '').join('/')),
    resolve: (...parts) => {
      let p = ''
      for (const part of parts) p = part.startsWith('/') ? part : p ? p + '/' + part : part
      return normalize(p.startsWith('/') ? p : go('os', 'cwd') + '/' + p)
    },
    dirname: (p) => {
      const s = String(p).replace(/\/+$/, '')
      const i = s.lastIndexOf('/')
      return i < 0 ? '.' : i === 0 ? '/' : s.slice(0, i)
    },
    basename,
    extname,
    parse: (p) => {
      const s = String(p)
      const root = s.startsWith('/') ? '/' : ''
      const trimmed = s.length > 1 ? s.replace(/\/+$/, '') : s
      const i = trimmed.lastIndexOf('/')
      const dir = i < 0 ? '' : i === 0 ? '/' : trimmed.slice(0, i)
      const base = i < 0 ? trimmed : trimmed.slice(i + 1)
      const dot = base.lastIndexOf('.')
      const ext = dot > 0 ? base.slice(dot) : ''
      const name = ext ? base.slice(0, dot) : base
      return { root, dir, base, ext, name }
    },
    isAbsolute: (p) => String(p).startsWith('/'),
    relative: (from, to) => {
      const a = normalize(from).split('/').filter(Boolean)
      const b = normalize(to).split('/').filter(Boolean)
      let i = 0
      while (i < a.length && a[i] === b[i]) i++
      return [...a.slice(i).map(() => '..'), ...b.slice(i)].join('/')
    },
  }
  shim.posix = shim
  return shim
})()

class FileStream {
  constructor(path) {
    this.path = path
  }
}

const statOf = (path) => {
  const st = go('fs', 'stat', String(path))
  if (!st) {
    const err = new Error(`ENOENT: no such file or directory, stat '${path}'`)
    err.code = 'ENOENT'
    throw err
  }
  return { ...st, isFile: () => st.file, isDirectory: () => st.dir, mtime: new Date(st.mtimeMs) }
}
const readBytes = (path) => {
  const b64 = go('fs', 'read', String(path))
  if (b64 === null || b64 === undefined) {
    const err = new Error(`ENOENT: no such file or directory, open '${path}'`)
    err.code = 'ENOENT'
    throw err
  }
  return Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))
}
const unsupported = (what) => () => {
  throw new Error(`[slick] ${what} is not available to plugins in Clack`)
}
const fsShim = {
  existsSync: (p) => !!go('fs', 'stat', String(p)),
  statSync: statOf,
  realpathSync: (p) => {
    const r = go('fs', 'realpath', String(p))
    if (!r) {
      const err = new Error(`ENOENT: no such file or directory, realpath '${p}'`)
      err.code = 'ENOENT'
      throw err
    }
    return r
  },
  readFileSync: (p, enc) => {
    const bytes = readBytes(p)
    return enc ? new TextDecoder().decode(bytes) : bytes
  },
  createReadStream: (p) => new FileStream(String(p)),
  writeFileSync: unsupported('fs.writeFileSync'),
  mkdirSync: unsupported('fs.mkdirSync'),
}
fsShim.realpathSync.native = fsShim.realpathSync
fsShim.promises = {
  stat: async (p) => statOf(p),
  readFile: async (p, enc) => fsShim.readFileSync(p, typeof enc === 'object' ? enc?.encoding : enc),
  realpath: async (p) => fsShim.realpathSync(p),
  access: async (p) => void statOf(p),
  mkdtemp: unsupported('fs.mkdtemp'),
  writeFile: unsupported('fs.writeFile'),
  rm: unsupported('fs.rm'),
  copyFile: unsupported('fs.copyFile'),
}
const streamShim = {
  Readable: {
    toWeb(stream) {
      const bytes = stream instanceof FileStream ? readBytes(stream.path) : new Uint8Array()
      return new ReadableStream({
        start(c) {
          c.enqueue(bytes)
          c.close()
        },
      })
    },
  },
}
const osShim = {
  homedir: () => go('os', 'home'),
  tmpdir: () => go('os', 'tmp'),
  platform: () => go('os', 'platform'),
  arch: () => go('os', 'arch'),
  EOL: '\n',
}
let badgeCount = 0
let dockBadge = ''
const electronShim = {
  app: {
    isReady: () => true,
    whenReady: () => Promise.resolve(),
    getPath: (name) => go('os', name === 'home' ? 'home' : 'tmp'),
    getVersion: () => '0.0.0',
    getAppMetrics: () => [],
    commandLine: Object.freeze({
      getSwitchValue: () => '',
      hasSwitch: () => false,
      appendSwitch() {},
      appendArgument() {},
    }),
    // Clack runs as a packaged app: Slick's dev-build fallbacks (its dev
    // tile for the Dock) don't apply
    isPackaged: true,
    // the app badge is Clack's own (dock.go): a main half's count is
    // accepted and kept, never drawn (SelfCare clears it during a break)
    getBadgeCount: () => badgeCount,
    setBadgeCount: (n) => {
      badgeCount = Number.isFinite(+n) && +n > 0 ? Math.floor(+n) : 0
      return true
    },
    // the app's events (appEvents): 'browser-window-focus' as Clack's
    // window takes the focus; Clack's window exists before any main half,
    // so 'browser-window-created' never comes
    on: (e, f) => (appEvents.on(e, f), electronShim.app),
    addListener: (e, f) => (appEvents.on(e, f), electronShim.app),
    once: (e, f) => (appEvents.once(e, f), electronShim.app),
    off: (e, f) => (appEvents.off(e, f), electronShim.app),
    removeListener: (e, f) => (appEvents.off(e, f), electronShim.app),
    listenerCount: (e) => appEvents.listenerCount(e),
    // macOS only, as Electron's: setIcon is Clack's Dock icon (null puts
    // Clack's own back); the badge is kept like the count above and the
    // bounce is Clack's own (notify.go), so a main half's does nothing
    get dock() {
      if (processFor().platform !== 'darwin') return undefined
      return (dockShim ??= {
        setIcon: (image) => void go('appIcon', imagePNG(image)),
        getBadge: () => dockBadge,
        setBadge: (text) => void (dockBadge = String(text ?? '')),
        bounce: () => 0,
        cancelBounce() {},
        isVisible: () => true,
        show: () => Promise.resolve(),
        hide() {},
      })
    },
  },
  // the session's spellchecker is Clack's composer spellcheck: off here
  // turns it off whatever webapp_spellcheck says (Snappy's "Disable
  // composer spellcheck"), on leaves it to the pref
  session: {
    defaultSession: {
      setSpellCheckerEnabled: (on) => void go('spellchecker', !!on),
      isSpellCheckerEnabled: () => go('spellchecker') === true,
      get spellCheckerEnabled() {
        return go('spellchecker') === true
      },
      set spellCheckerEnabled(on) {
        go('spellchecker', !!on)
      },
      setSpellCheckerLanguages() {},
      webRequest: { onBeforeRequest() {} },
    },
  },
  shell: {
    openExternal: async (url) => void go('openURL', new URL(String(url)).href),
    showItemInFolder() {},
  },
  webContents: { getAllWebContents: () => [] },
  // Clack's one window (clackWindow, below)
  BrowserWindow: {
    getAllWindows: () => [clackWindow()],
    getFocusedWindow: () => (go('focused') === true ? clackWindow() : null),
    fromWebContents: () => clackWindow(),
  },
}
let dockShim

// Slick #575's main half (BetterHuddles) takes these from electron. Clack
// has no system-wide shortcuts, so register says no, as Electron does for a
// key another app has. The screen lock isn't told to plugins: powerMonitor
// keeps listeners and never calls them.
const globalShortcut = {
  register: () => false,
  registerAll() {},
  isRegistered: () => false,
  unregister() {},
  unregisterAll() {},
}
const defaultDisplay = Object.freeze({
  id: 1,
  bounds: Object.freeze({ x: 0, y: 0, width: 1920, height: 1080 }),
  workArea: Object.freeze({ x: 0, y: 0, width: 1920, height: 1080 }),
  scaleFactor: 1,
})
const screen = Object.freeze({
  getPrimaryDisplay: () => defaultDisplay,
  getAllDisplays: () => [defaultDisplay],
  getDisplayNearestPoint: () => defaultDisplay,
  getDisplayMatching: () => defaultDisplay,
})
const desktopCapturer = Object.freeze({
  getSources: async () => [],
})

// the rest of Node's builtins: loadable, and a clear error when a main half
// actually uses a part Clack doesn't offer (CustomSounds' macOS afconvert)
const notInClack = (what) => (...args) => {
  const err = new Error(`[slick] ${what} is not available to plugins in Clack`)
  err.code = 'ENOSYS'
  const cb = args.findLast?.((a) => typeof a === 'function')
  if (cb) {
    queueMicrotask(() => cb(err))
    return undefined
  }
  throw err
}
const stubModule = (name) =>
  new Proxy(
    {},
    {
      get: (_t, key) => (key === '__esModule' ? false : key === 'default' ? stubModule(name) : typeof key === 'symbol' ? undefined : notInClack(`${name}.${String(key)}`)),
    }
  )
const promisify = (fn) => (...args) =>
  new Promise((resolve, reject) => fn(...args, (err, ...out) => (err ? reject(err) : resolve(out.length > 1 ? out : out[0]))))
const utilShim = { promisify, inspect: (v) => (typeof v === 'string' ? v : JSON.stringify(v)), format: (...a) => a.join(' '), TextEncoder, TextDecoder }
class Hash {
  #alg
  #parts = []
  constructor(alg) {
    this.#alg = String(alg).toLowerCase()
  }
  update(data) {
    this.#parts.push(typeof data === 'string' ? new TextEncoder().encode(data) : new Uint8Array(data.buffer ?? data, data.byteOffset ?? 0, data.byteLength ?? data.length))
    return this
  }
  digest(enc) {
    let bin = ''
    for (const p of this.#parts) for (let i = 0; i < p.length; i += 0x8000) bin += String.fromCharCode(...p.subarray(i, i + 0x8000))
    const hex = go('hash', this.#alg, btoa(bin))
    if (enc === 'hex') return hex
    const bytes = Uint8Array.from(hex.match(/../g) ?? [], (h) => parseInt(h, 16))
    if (enc === 'base64') return btoa(String.fromCharCode(...bytes))
    return bytes
  }
}
const cryptoShim = { createHash: (alg) => new Hash(alg), randomUUID: () => crypto.randomUUID(), randomBytes: (n) => crypto.getRandomValues(new Uint8Array(n)), webcrypto: crypto }
class EventEmitter {
  #l = new Map()
  on(e, f) {
    if (!this.#l.has(e)) this.#l.set(e, [])
    this.#l.get(e).push(f)
    return this
  }
  addListener(e, f) {
    return this.on(e, f)
  }
  once(e, f) {
    const g = (...a) => {
      this.off(e, g)
      f(...a)
    }
    return this.on(e, g)
  }
  off(e, f) {
    this.#l.set(e, (this.#l.get(e) ?? []).filter((x) => x !== f))
    return this
  }
  removeListener(e, f) {
    return this.off(e, f)
  }
  listenerCount(e) {
    return this.#l.get(e)?.length ?? 0
  }
  emit(e, ...a) {
    const ls = this.#l.get(e) ?? []
    for (const f of [...ls]) f(...a)
    return ls.length > 0
  }
}
const appEvents = new EventEmitter()
const powerMonitor = new EventEmitter()

// ---- nativeTheme: Clack's mode (the window's dark mode, SetDark) ----
class NativeTheme extends EventEmitter {
  themeSource = 'system'
  get shouldUseDarkColors() {
    return go('nativeTheme') === true
  }
  get shouldUseHighContrastColors() {
    return false
  }
  get shouldUseInvertedColorScheme() {
    return false
  }
  get inForcedColorsMode() {
    return false
  }
}
const nativeTheme = new NativeTheme()

// ---- systemPreferences: macOS's user defaults ----
const zeroOf = { string: '', boolean: false, integer: 0, float: 0, double: 0, url: '', array: [], dictionary: {} }
const systemPreferences = {
  getUserDefault: (key, type) => go('userDefault', String(key), String(type)) ?? structuredClone(zeroOf[type] ?? null),
  on() {
    return systemPreferences
  },
  off() {
    return systemPreferences
  },
  subscribeNotification: () => 0,
  unsubscribeNotification() {},
}

// ---- nativeImage: Electron's images, whose work is Go's (nativeimage.go) ----
// An image is its PNG (base64) and size; the empty image holds none.
const toB64 = (bytes) => {
  const b = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes?.buffer ?? bytes ?? [], bytes?.byteOffset ?? 0, bytes?.byteLength)
  let bin = ''
  for (let i = 0; i < b.length; i += 0x8000) bin += String.fromCharCode(...b.subarray(i, i + 0x8000))
  return btoa(bin)
}
const fromB64 = (s) => Uint8Array.from(atob(s ?? ''), (c) => c.charCodeAt(0))
const imageData = new WeakMap() // NativeImage → {png, w, h}
const imagePNG = (image) => imageData.get(image)?.png ?? null
class NativeImage {
  constructor(img) {
    imageData.set(this, img && typeof img.png === 'string' && img.png ? img : null)
  }
  isEmpty() {
    return !imageData.get(this)
  }
  getSize() {
    const d = imageData.get(this)
    return { width: d?.w ?? 0, height: d?.h ?? 0 }
  }
  getAspectRatio() {
    const { width, height } = this.getSize()
    return height ? width / height : 1
  }
  resize(options = {}) {
    const d = imageData.get(this)
    if (!d) return new NativeImage(null)
    return new NativeImage(go('image', 'resize', d, Math.floor(+options.width || 0), Math.floor(+options.height || 0), String(options.quality ?? 'best')))
  }
  toPNG() {
    return fromB64(imagePNG(this))
  }
  toDataURL() {
    return 'data:image/png;base64,' + (imagePNG(this) ?? '')
  }
  toBitmap() {
    const d = imageData.get(this)
    return d ? fromB64(go('image', 'bitmap', d)) : new Uint8Array()
  }
  getBitmap() {
    return this.toBitmap()
  }
  isTemplateImage() {
    return false
  }
  setTemplateImage() {}
}
// owner is the main half asking: a file it reads is one it may (host.go
// imageFile: a file the user picked for it, Slack's installed icons)
function nativeImageFor(owner) {
  return {
    NativeImage,
    createEmpty: () => new NativeImage(null),
    createFromDataURL: (url) => new NativeImage(go('image', 'fromDataURL', String(url))),
    createFromPath: (path) => new NativeImage(go('image', 'fromPath', owner(), String(path))),
    createFromBuffer: (buffer) => new NativeImage(go('image', 'fromBuffer', toB64(buffer))),
    createFromBitmap(buffer, options) {
      const img = go('image', 'fromBitmap', toB64(buffer), Math.floor(+options?.width || 0), Math.floor(+options?.height || 0))
      if (!img) throw new Error('invalid buffer size')
      return new NativeImage(img)
    },
    async createThumbnailFromPath(path, size) {
      const img = go('image', 'thumbnail', owner(), String(path), Math.floor(+size?.width || 0), Math.floor(+size?.height || 0))
      if (!img?.png) throw new Error(img?.error ?? 'Failed to get thumbnail from local thumbnail cache')
      return new NativeImage(img)
    },
  }
}

// ---- Clack's window, as a BrowserWindow ----
// Its icon is Clack's window icon (setIcon: Windows and Linux, as
// Electron's; null puts Clack's own back), its webContents the page's.
let clackWin
function clackWindow() {
  return (clackWin ??= Object.freeze({
    id: 1,
    webContents: fakeSender,
    isDestroyed: () => false,
    isFocused: () => go('focused') === true,
    isVisible: () => true,
    isMinimized: () => false,
    restore() {},
    show() {},
    showInactive() {},
    focus() {},
    getBounds: () => ({ x: 0, y: 0, width: 1280, height: 800 }),
    getContentBounds: () => ({ x: 0, y: 0, width: 1280, height: 800 }),
    setAlwaysOnTop() {},
    getTitle: () => fakeSender.getTitle(),
    setIcon(image) {
      if (processFor().platform !== 'darwin') go('appIcon', imagePNG(image))
    },
    on() {
      return clackWindow()
    },
    once() {
      return clackWindow()
    },
    off() {
      return clackWindow()
    },
    removeListener() {
      return clackWindow()
    },
  }))
}

const urlShim = {
  URL,
  URLSearchParams,
  fileURLToPath: (u) => decodeURIComponent(new URL(String(u)).pathname),
  pathToFileURL: (p) => new URL('file://' + encodeURI(pathShim.resolve(p))),
}

const processShim = {
  platform: 'linux',
  arch: 'x64',
  pid: 1,
  execPath: '',
  env: {},
  argv: [],
  versions: { node: '24.0.0', electron: '0.0.0-clack' },
  // Electron's; no macOS version, so a main half that checks for one
  // before loading a native addon leaves it alone (Clack loads none)
  getSystemVersion: () => '0.0.0',
  version: 'v24.0.0',
  cwd: () => go('os', 'cwd'),
  nextTick: (fn, ...args) => queueMicrotask(() => fn(...args)),
  on() {
    return processShim
  },
  off() {
    return processShim
  },
  once() {
    return processShim
  },
  emitWarning: (w) => console.warn(String(w)),
}
let processReady = false
function processFor() {
  if (!processReady) {
    processReady = true
    try {
      // Node's names (win32, x64), as Electron's process has them
      processShim.platform = go('os', 'platform')
      processShim.arch = go('os', 'arch') || processShim.arch
      processShim.pid = go('os', 'pid') || processShim.pid
      // the installed Slack's, where Slick's main halves read Slack's own
      // files (CustomAppIcon's Slack icon); "" without one
      processShim.resourcesPath = go('os', 'resources') ?? ''
    } catch {}
  }
  return processShim
}
const bufferShim = {
  Buffer: {
    from: (v, enc) => (typeof v === 'string' ? (enc === 'base64' ? Uint8Array.from(atob(v), (c) => c.charCodeAt(0)) : new TextEncoder().encode(v)) : new Uint8Array(v)),
    alloc: (size, fill = 0) => {
      const b = new Uint8Array(Math.max(0, Math.floor(+size || 0)))
      if (typeof fill === 'number' && fill !== 0) b.fill(fill)
      return b
    },
    concat: (list, totalLength) => {
      const parts = Array.isArray(list) ? list.map((x) => (x instanceof Uint8Array ? x : new Uint8Array(x))) : []
      const total = totalLength !== undefined ? Math.max(0, Math.floor(+totalLength || 0)) : parts.reduce((n, p) => n + p.length, 0)
      const out = new Uint8Array(total)
      let offset = 0
      for (const p of parts) {
        if (offset >= total) break
        const slice = offset + p.length > total ? p.subarray(0, total - offset) : p
        out.set(slice, offset)
        offset += slice.length
      }
      return out
    },
    isBuffer: (v) => v instanceof Uint8Array,
    byteLength: (s) => new TextEncoder().encode(String(s)).length,
  },
}

// each main half's electron module, kept by its owner(), one per main-half
// file (mainPluginFrom): its nativeImage asks whose it is when it reads a
// file, since a bundle requires electron before it says (its id comes once
// the file has run). Kept by the id instead, every main half got the first
// one's module, and its reads that main half's picks.
const electronOf = new WeakMap()
function electronFor(owner) {
  let e = electronOf.get(owner)
  if (!e) electronOf.set(owner, (e = { ...electronShim, nativeImage: nativeImageFor(owner), nativeTheme, systemPreferences, globalShortcut, powerMonitor, screen, desktopCapturer }))
  return e
}
const noOwner = () => ''

function requireMain(name, owner = noOwner) {
  switch (name.replace(/^node:/, '')) {
    case 'process':
      return processFor()
    case 'buffer':
      return bufferShim
    case 'util':
      return utilShim
    case 'crypto':
      return cryptoShim
    case 'events':
      return Object.assign(EventEmitter, { EventEmitter, default: EventEmitter })
    case 'url':
      return urlShim
    case 'module':
      // createRequire is for native addons (.node), which Clack can't load
      return {
        createRequire: () => (what) => {
          if (/\.node$/.test(String(what))) throw new Error(`[slick] native addons can't load in Clack: ${what}`)
          return requireMain(String(what), owner)
        },
      }
    case 'child_process':
    case 'zlib':
    case 'http':
    case 'https':
    case 'net':
    case 'tls':
    case 'dgram':
    case 'worker_threads':
    case 'readline':
    case 'vm':
      return stubModule(name.replace(/^node:/, ''))
    case 'fs':
      return fsShim
    case 'fs/promises':
      return fsShim.promises
    case 'path':
    case 'path/posix':
      return pathShim
    case 'os':
      return osShim
    case 'stream':
      return streamShim
    case 'electron':
      return electronFor(owner)
    case '$slick':
      return slickModule
  }
  throw new Error(`[slick] main halves can't require ${name} in Clack`)
}

// ---- request rules and protocols, applied to fetch ----

const protocols = new Map() // scheme → {id, handler}
const netRules = new Set() // {id, patterns, block?, handler?}
const switches = new Set()

/** Chrome match patterns ("*://*.example.com/*", "<all_urls>") */
function matchPattern(pattern, url) {
  if (pattern === '<all_urls>') return true
  const m = /^(\*|[a-z][a-z0-9+.-]*):\/\/([^/]*)(\/.*)?$/i.exec(pattern)
  if (!m) return false
  let u
  try {
    u = new URL(url)
  } catch {
    return false
  }
  const [, scheme, hostPat, pathPat = '/*'] = m
  const proto = u.protocol.slice(0, -1)
  if (scheme === '*' ? proto !== 'http' && proto !== 'https' : scheme.toLowerCase() !== proto) return false
  if (hostPat !== '*') {
    if (hostPat.startsWith('*.')) {
      const base = hostPat.slice(2).toLowerCase()
      if (u.hostname !== base && !u.hostname.endsWith('.' + base)) return false
    } else if (u.hostname !== hostPat.toLowerCase().replace(/:\d+$/, '')) return false
  }
  const re = new RegExp('^' + pathPat.split('*').map((s) => s.replace(/[.+?^${}()|[\]\\]/g, '\\$&')).join('.*') + '$')
  return re.test(u.pathname + u.search)
}

const pageFetch = G.fetch
async function ruledFetch(input, init) {
  const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input?.url
  if (typeof url === 'string') {
    const scheme = url.slice(0, Math.max(0, url.indexOf(':'))).toLowerCase()
    const proto = protocols.get(scheme)
    if (proto) {
      const req = input instanceof Request ? input : new Request(url, init)
      return proto.handler(req)
    }
    for (const rule of netRules) {
      if (!rule.patterns.some((p) => matchPattern(p, url))) continue
      if (rule.block) throw new TypeError('Failed to fetch')
      const out = rule.handler?.({ url, method: init?.method ?? 'GET', resourceType: 'xhr' })
      if (out?.cancel) throw new TypeError('Failed to fetch')
      if (out?.redirectURL && out.redirectURL !== url) return ruledFetch(out.redirectURL, init)
    }
  }
  return pageFetch(input, init)
}
function syncFetchHook() {
  G.fetch = protocols.size || netRules.size ? ruledFetch : pageFetch
}

// ---- notifications: the filter chain over the toasts Clack shows ----
//
// Slick patches Electron's Notification.prototype.show in Slack's main
// process (src/desktop/pluginHost.ts installNotificationFilter): each
// filter sees the notification as it is about to show (title, subtitle,
// body, silent: Electron's NotificationConstructorOptions, after Slack's
// renderer made them), and one that doesn't permit it keeps it from
// showing; the sound and the dock bounce Slack's renderer starts stay.
// Clack asks at the same point for its own toasts, before one goes to the
// system with the title and body it shows (S.allowNotification from
// slick.AllowNotification, ui notify.go): their showNotification
// arguments carry _clackToast, so the thunk's patch lets them by. Anything
// else showNotification is dispatched with (a plugin's, a test's) is
// asked over its arguments as it comes, as Slick's patch sees every
// notification Slack shows: round 3 asked only at the finished toast, and
// such a toast skipped the filters (Streamer Mode, Shut Up Slackbot).
// Filtering only the arguments, a followed thread's reply (Slack's
// {message: the event, modelObject, options}) had no title or body for
// them. Go knows how many filters there are, and with none there's no
// patch: no toast and no dispatch asks JS.

const notificationFilters = new Set()
let unpatchNotifications
function syncNotificationPatch() {
  try {
    go('notificationFilters', notificationFilters.size)
  } catch (err) {
    console.error('[slick] notification filters:', err)
  }
  if (notificationFilters.size && !unpatchNotifications) {
    unpatchNotifications = TA.redux.patchThunk('showNotification', (original) => (...args) => {
      const opts = args[0] || {}
      if (opts._clackToast) return original(...args) // asked at the finished toast
      const message = opts.message
      const body = typeof message === 'string' ? message : (message?.text ?? opts.body ?? '')
      // Electron's NotificationConstructorOptions, from the arguments
      if (!S.allowNotification({ ...opts, title: opts.title ?? '', subtitle: opts.subtitle, body, silent: opts.silent })) return () => undefined
      return original(...args)
    })
  } else if (!notificationFilters.size && unpatchNotifications) {
    unpatchNotifications()
    unpatchNotifications = undefined
  }
}
S.allowNotification = (options) => {
  for (const f of [...notificationFilters]) {
    let permitted = true
    try {
      permitted = f.predicate(options)
    } catch (err) {
      console.error(`[slick] ${f.id} notification filter threw:`, err)
    }
    if (!permitted) return false
  }
  return true
}

// ---- the renderer side of main.call / main.on ----

// Electron's WebContents for Clack's one Slack window: rpc handlers get it
// as `sender` (event.sender in Slick's slick:plugin-rpc handler), window()
// as window.webContents. 'before-input-event' sees the window's keydown and
// keyup (preventDefault keeps the key from the page). Clack's window is never
// destroyed or navigated while main halves run, so 'destroyed' and
// 'did-start-navigation' listeners are kept and never called.
const toInput = (ev) => ({
  type: ev.type === 'keydown' ? 'keyDown' : 'keyUp',
  key: ev.key,
  code: ev.code,
  isAutoRepeat: !!ev.repeat,
  isComposing: !!ev.isComposing,
  shift: !!ev.shiftKey,
  control: !!ev.ctrlKey,
  alt: !!ev.altKey,
  meta: !!ev.metaKey,
  location: ev.location ?? 0,
  modifiers: [ev.shiftKey && 'shift', ev.ctrlKey && 'control', ev.altKey && 'alt', ev.metaKey && 'meta', ev.repeat && 'isautorepeat'].filter(Boolean),
})
class WebContents extends EventEmitter {
  id = 1
  // the page's main frame; nothing opened it, and it has no window name
  // (Slick's pop-outs are told apart by theirs)
  mainFrame = Object.freeze({ name: '', processId: 1, routingId: 1, url: 'https://app.slack.com/client' })
  opener = null
  // ses.fetch: the same path as MainCtx.net.fetch (no Slack cookie added)
  session = Object.freeze({ fetch: (input, init) => pageFetch(input, init) })
  #onKey = (ev) => {
    let prevented = false
    const event = {
      preventDefault: () => void (prevented = true),
      get defaultPrevented() {
        return prevented
      },
    }
    try {
      this.emit('before-input-event', event, toInput(ev))
    } catch (err) {
      console.error('[slick] before-input-event listener threw:', err)
    }
    if (prevented) {
      ev.preventDefault()
      ev.stopImmediatePropagation()
    }
  }
  #keys = false
  #syncKeys() {
    const want = this.listenerCount('before-input-event') > 0
    if (want === this.#keys) return
    this.#keys = want
    for (const type of ['keydown', 'keyup']) G[want ? 'addEventListener' : 'removeEventListener']?.(type, this.#onKey, true)
  }
  on(e, f) {
    super.on(e, f)
    if (e === 'before-input-event') this.#syncKeys()
    return this
  }
  off(e, f) {
    super.off(e, f)
    if (e === 'before-input-event') this.#syncKeys()
    return this
  }
  getURL() {
    return G.location?.href ?? 'https://app.slack.com/client'
  }
  getTitle() {
    return G.document?.title ?? 'Slack'
  }
  isDestroyed() {
    return false
  }
  isLoading() {
    return false
  }
  getZoomFactor() {
    return 1
  }
  // Clack plays its own sounds natively: a main half's mute is kept, and
  // changes nothing (SelfCare mutes the window during a break)
  #muted = false
  isAudioMuted() {
    return this.#muted
  }
  setAudioMuted(muted) {
    this.#muted = !!muted
  }
  send() {}
  async executeJavaScript(code) {
    return (0, eval)(code)
  }
}
const fakeSender = Object.freeze(new WebContents())

async function callMain(id, method, args) {
  const entry = plugins.get(id)
  const main = entry?.main
  if (!main) throw new Error(`[slick] no main module for ${id}`)
  if (!main.running) throw new Error(`[slick] ${id} is disabled`)
  const rpc = main.plugin.rpc ?? {}
  if (!Object.hasOwn(rpc, method)) throw new Error(`[slick] unknown method: ${id}.${method}`)
  return clone(await rpc[method](main.ctx, clone(args) ?? [], fakeSender))
}

function onMainEvent(id, event, cb) {
  const entry = plugins.get(id)
  if (!entry) return () => {}
  entry.mainListeners ??= new Map()
  let set = entry.mainListeners.get(event)
  if (!set) entry.mainListeners.set(event, (set = new Set()))
  set.add(cb)
  return () => {
    set.delete(cb)
    if (!set.size) entry.mainListeners.delete(event)
  }
}

function emitToRenderer(id, event, payload) {
  const set = plugins.get(id)?.mainListeners?.get(event)
  if (!set) return
  const copy = clone(payload)
  queueMicrotask(() => {
    for (const cb of [...set]) {
      try {
        cb(copy)
      } catch (err) {
        console.error(`[slick] ${id} main event listener threw:`, err)
      }
    }
  })
}

// ---- MainCtx ----

// schemes a main half can't take over: the web's own, Slack's, and what
// Clack or a browser handles itself
const RESERVED_SCHEMES = new Set(['http', 'https', 'ws', 'wss', 'file', 'ftp', 'data', 'blob', 'about', 'javascript', 'vbscript', 'mailto', 'tel', 'sms', 'slack', 'clack', 'chrome', 'chrome-extension', 'devtools', 'view-source', 'filesystem', 'intent', 'content', 'app', 'electron'])
const SCHEME = /^[a-z][a-z0-9+.-]{0,63}$/
const setHas = Set.prototype.has

function createMainCtx(id, main, boot = false) {
  // A failed or stopped ready() can keep running after its deadline. Its
  // callbacks must not install new global hooks in a later activation.
  const active = () => main.ctx && (boot || main.ctx === ctx) && plugins.get(id)?.main === main
  const allowed = main.allowed
  const need = (cap) => {
    if (!apply(setHas, allowed, [cap])) throw new Error(`[slick] ${id} used "${cap}" without declaring it`)
  }
  const disposers = (set, item, after) => {
    if (!active()) return () => {}
    set.add(item)
    after?.()
    return () => {
      set.delete(item)
      after?.()
    }
  }
  const blob = blobStore(`plugin:${id}`)
  const secrets = blobStore(`plugin:${id}:secrets`)
  const ctx = {
    id,
    get settings() {
      return main.settings
    },
    onSettingsChange(cb) {
      if (!active()) return () => {}
      main.settingsListeners.add(cb)
      return () => void main.settingsListeners.delete(cb)
    },
    log: (...args) => console.log(`[slick] [${id}]`, ...args),
    emit: (event, payload) => { if (active()) emitToRenderer(id, event, payload) },
    emitTo: (_contents, event, payload) => { if (active()) emitToRenderer(id, event, payload) },
    storage: {
      list: () => blob.list(),
      read: (key) => blob.read(key),
      readAll: (prefix) => blob.readAll(prefix),
      write: (key, value) => blob.write(key, value),
      delete: (key) => blob.delete(key),
      clear: () => blob.clear(),
    },
    protocol: {
      register(scheme, _privileges, handler) {
        need('protocol')
        if (main.booted) throw new Error(`[slick] ${id}: protocols must be declared during boot`)
        const name = String(scheme).toLowerCase()
        if (!SCHEME.test(name) || apply(setHas, RESERVED_SCHEMES, [name])) throw new Error(`[slick] ${id}: can't register the ${String(scheme)}: scheme`)
        const owner = protocols.get(name)?.id ?? [...plugins].find(([other, p]) => other !== id && p.main?.protocols?.has(name))?.[0]
        if (owner && owner !== id) throw new Error(`[slick] ${id}: ${name}: is already ${owner}'s`)
        if (typeof handler !== 'function') throw new TypeError(`[slick] ${id}: protocol handler for ${name}: is not a function`)
        main.protocols.set(name, handler)
      },
    },
    net: {
      block(patterns) {
        need('requests')
        return disposers(netRules, { id, patterns: [...patterns], block: true }, syncFetchHook)
      },
      intercept(patterns, handler) {
        need('requests')
        return disposers(netRules, { id, patterns: [...patterns], handler }, syncFetchHook)
      },
      async fetch(url, init) {
        need('net')
        const res = await pageFetch(url, init)
        return { status: res.status, body: await res.text() }
      },
    },
    frames: {
      onFrame() {
        need('frames')
        return () => {}
      },
    },
    notifications: {
      filter(predicate) {
        need('notifications')
        return disposers(notificationFilters, { id, predicate }, syncNotificationPatch)
      },
    },
    media: {
      onDisplayMediaRequest() {
        need('media')
        return () => {}
      },
    },
    switches: {
      append(name, value) {
        need('switches')
        if (main.booted) throw new Error(`[slick] ${id}: switches can only be set during boot`)
        switches.add(value === undefined ? name : `${name}=${value}`)
      },
    },
    shell: {
      async openExternal(url) {
        need('shell')
        const parsed = new URL(url)
        if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:' && parsed.protocol !== 'mailto:') throw new Error(`[slick] ${id}: refusing to open ${parsed.protocol} externally`)
        go('openURL', parsed.href)
      },
    },
    dialog: {
      async openFile(options) {
        need('dialog')
        return (await go('openFile', options?.title ?? '', (options?.filters ?? []).flatMap((f) => f.extensions ?? []).join(','), id)) ?? ''
      },
    },
    sessions: {
      clients: () => [fakeSender],
      async navigate(_sender, url, _pending, mutate) {
        await mutate?.()
        await go('navigate', id, String(url))
      },
      onSignIn: () => () => {},
    },
    cookies: {
      get: async (details) => {
        need('cookies')
        return TA.cookies.get(details).then((c) => c ?? null)
      },
      set: async (details) => {
        need('cookies')
        await TA.cookies.set(details)
      },
      remove: async (url, name) => {
        need('cookies')
        await TA.cookies.remove({ url, name })
      },
      onChanged: () => {
        need('cookies')
        return () => {}
      },
    },
    secrets: {
      read: (key) => {
        need('secrets')
        return secrets.read(key)
      },
      write: (key, value) => {
        need('secrets')
        return secrets.write(key, value)
      },
      delete: (key) => {
        need('secrets')
        return secrets.delete(key)
      },
    },
  }
  return ctx
}

function mainPluginFrom(code) {
  const factory = factoryFrom(code, '__slickMainPlugins', 'main half')
  // the file runs before it says whose it is: what it requires asks once
  // it's running (its nativeImage's file reads)
  let owner = ''
  const plugin = factory((name) => requireMain(name, () => owner))
  if (!plugin || typeof plugin !== 'object' || typeof plugin.id !== 'string') throw new Error('the file has no default-exported SlickMainPlugin')
  owner = plugin.id
  for (const cap of plugin.capabilities ?? []) if (!CAPABILITIES.has(cap)) throw new Error(`unknown capability ${cap}`)
  return plugin
}
const mainMeta = (plugin) => ({ id: plugin.id, capabilities: [...(plugin.capabilities ?? [])], rpc: Object.keys(plugin.rpc ?? {}) })

/** Go → JS: a main-half file's declarations, without keeping it */
S.describeMain = (code) => mainMeta(mainPluginFrom(code))

/**
 * Go → JS: evaluates a main-half file and keeps it for startMain. caps are
 * the capabilities Preferences shows for it (its cached declaration): it
 * gets those it also declares now, and can't add any later.
 */
S.loadMain = (code, caps) => {
  const plugin = mainPluginFrom(code)
  const declared = [...(plugin.capabilities ?? [])].map(String)
  const approved = Array.isArray(caps) ? new Set(caps.map(String)) : null
  const allowed = new Set(declared.filter((c) => CAPABILITIES.has(c) && (!approved || approved.has(c))))
  let entry = plugins.get(plugin.id)
  if (!entry) plugins.set(plugin.id, (entry = { Class: null, instance: null, scope: null }))
  if (entry.main?.ctx) throw new Error(`${plugin.id}'s main half is running; stop it before loading new code`)
  entry.main = { plugin, allowed, ctx: null, settings: null, settingsListeners: new Set(), protocols: new Map(), running: false, booted: false, dispose: null }
  return mainMeta(plugin)
}

/** Go → JS: boot (once per runtime) and ready the main half */
S.startMain = async (id, settings) => {
  const main = plugins.get(id)?.main
  if (!main) return null
  main.settings = { ...settings }
  if (main.running) return null
  if (main.starting) return main.starting
  main.ctx = createMainCtx(id, main)
  if (!main.booted) {
    try {
      // A protocol registered at boot keeps its context across restarts.
      main.plugin.boot?.(createMainCtx(id, main, true))
    } catch (err) {
      console.error(`[slick] ${id} boot failed:`, err)
    }
    main.booted = true
  }
  const p = readyMain(id, main, main.ctx).finally(() => {
    if (main.starting === p) main.starting = null
  })
  main.starting = p
  return p
}

async function readyMain(id, main, ctx) {
  try {
    for (const [scheme, handler] of main.protocols) protocols.set(scheme, { id, handler })
    syncFetchHook()
    const pending = Promise.resolve().then(() => main.plugin.ready?.(ctx))
    let dispose
    try {
      dispose = await withTimeout(id, 'ready', pending)
    } catch (err) {
      // A timeout doesn't cancel ready. Release resources it returns later.
      pending.then(late => {
        if (typeof late === 'function') return withTimeout(id, 'dispose', Promise.resolve().then(late))
      }, () => {}).catch(e => console.error(`[slick] ${id} late dispose failed:`, e))
      throw err
    }
    if (main.ctx !== ctx) {
      if (typeof dispose === 'function') await withTimeout(id, 'dispose', Promise.resolve().then(dispose))
      return null
    }
    main.dispose = typeof dispose === 'function' ? dispose : null
    main.running = true
    try {
      main.plugin.window?.(main.ctx, { webContents: fakeSender, isDestroyed: () => false, on() {}, once() {} })
    } catch (err) {
      console.error(`[slick] ${id} window hook failed:`, err)
    }
    return null
  } catch (err) {
    if (main.ctx === ctx) detachMain(id, main)
    console.error(`[slick] ${id} ready failed:`, err)
    return errorText(err)
  }
}

/** drops what main half id put on the shared hooks: its net rules and notification filters */
function dropMainHooks(id) {
  let rules = false
  let filters = false
  for (const r of [...netRules]) {
    if (r.id === id) {
      netRules.delete(r)
      rules = true
    }
  }
  for (const f of [...notificationFilters]) {
    if (f.id === id) {
      notificationFilters.delete(f)
      filters = true
    }
  }
  if (rules) syncFetchHook()
  if (filters) syncNotificationPatch()
}

function detachMain(id, main) {
  main.running = false
  main.starting = null
  main.ctx = null
  main.dispose = null
  main.settingsListeners.clear()
  for (const [scheme] of main.protocols) if (protocols.get(scheme)?.id === id) protocols.delete(scheme)
  dropMainHooks(id) // a disposer that forgot one leaves nothing behind
  syncFetchHook()
}

S.stopMain = async (id) => {
  const main = plugins.get(id)?.main
  if (!main?.ctx) return null
  const dispose = main.dispose
  detachMain(id, main)
  if (!dispose) return null
  try {
    await withTimeout(id, 'dispose', Promise.resolve().then(dispose))
    return null
  } catch (err) {
    console.error(`[slick] ${id} dispose failed:`, err)
    return errorText(err)
  }
}

function mainSettingsChanged(id, settings) {
  const main = plugins.get(id)?.main
  if (!main?.running) return
  const before = JSON.stringify(main.settings)
  main.settings = { ...settings }
  if (JSON.stringify(main.settings) === before) return
  for (const l of [...main.settingsListeners]) {
    try {
      l(main.settings)
    } catch (err) {
      console.error(`[slick] ${id} settings listener threw:`, err)
    }
  }
}
S.mainSettings = (id, settings) => mainSettingsChanged(id, settings)

/**
 * Go → JS: the switches a main half's boot appends with these settings
 * (switches.go: Slick appends them at process start, Clack applies them at
 * the next start). boot runs again against a context where only settings,
 * log and switches do anything; the half's own state isn't touched.
 */
S.previewSwitches = (id, settings) => {
  const main = plugins.get(id)?.main
  if (!main || !main.allowed.has('switches') || typeof main.plugin.boot !== 'function') return []
  const out = []
  const inert = new Proxy(function () {}, { get: (_t, k) => (k === 'then' || typeof k === 'symbol' ? undefined : inert), apply: () => inert })
  const ctx = new Proxy(
    {
      settings: { ...settings },
      log: () => {},
      switches: { append: (name, value) => void out.push(value === undefined ? String(name) : `${name}=${value}`) },
    },
    { get: (t, k) => (k in t ? t[k] : inert) }
  )
  try {
    main.plugin.boot(ctx)
  } catch (err) {
    console.warn(`[slick] ${id}: boot (for its switches) threw:`, err)
  }
  return out
}
/** Go → JS: the app's events for main halves: 'theme' (Clack's mode changed), 'focus' (Clack's window took the focus) */
S.mainEvent = (what) => {
  try {
    if (what === 'theme') nativeTheme.emit('updated')
    else if (what === 'focus') appEvents.emit('browser-window-focus', { preventDefault() {} }, clackWindow())
  } catch (err) {
    console.error('[slick] a main half\'s', what, 'listener threw:', err)
  }
}
S.hasMain = (id) => !!plugins.get(id)?.main
S.callMain = callMain
S.onMain = onMainEvent

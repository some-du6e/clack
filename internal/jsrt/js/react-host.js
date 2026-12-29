// react-host.js: real React 19 + a react-reconciler host config that renders
// into dom.js's elements, the __clack root API, native Slack components and
// a ReactDOM shim. Evaluated last.
(() => {
  'use strict';
  const G = globalThis, jr = __jr, def = jr.def;
  const React = jr.require('react');
  const jsx = jr.require('react/jsx-runtime');
  const createReconciler = jr.require('react-reconciler');
  const K = jr.require('react-reconciler/constants');
  def(G, 'React', React);
  def(G, '__clack_jsx', jsx);
  // every context, so recovery can put back a value an interrupted render
  // left pushed (_currentValue; _currentValue2 keeps the default, as only a
  // secondary renderer pushes there)
  const contexts = new Set(); // WeakRefs
  const reactCreateContext = React.createContext;
  React.createContext = function createContext(value) {
    const c = reactCreateContext(value);
    contexts.add(new WeakRef(c));
    return c;
  };

  const SVG = 1, HTML = 0;
  const textTypes = new Set(['textarea', 'noscript']);
  const hasOwn = Object.prototype.hasOwnProperty;
  const isEl = React.isValidElement;

  // ---- props → DOM ----
  const eventKey = (name) => name.slice(2).toLowerCase(); // onClickCapture → clickcapture
  const reserved = new Set(['children', 'key', 'ref', 'suppressContentEditableWarning', 'suppressHydrationWarning', 'defaultValue', 'defaultChecked', 'innerHTML', 'autoFocus', '__np']);
  const setProp = (el, name, v, svg, isCreate) => {
    if (name.length > 2 && name[0] === 'o' && name[1] === 'n' && name[2] >= 'A' && name[2] <= 'Z') {
      const h = el._h || (el._h = Object.create(null));
      const k = eventKey(name);
      const had = typeof h[k] === 'function';
      if (typeof v === 'function') h[k] = v; else delete h[k];
      // a new closure for the same handler (most renders make one) is no
      // change: the tree lists handled types, and events call h[k] as it is
      if (had !== (typeof v === 'function')) jr.markDirty(el);
      return;
    }
    switch (name) {
      case 'style': return;
      case 'dangerouslySetInnerHTML': if (v && v.__html != null) el.innerHTML = v.__html; else el.innerHTML = ''; return;
      case 'value':
        if (el.localName === 'option' || el.localName === 'button' || el.localName === 'li' || el.localName === 'progress' || el.localName === 'meter' || el.localName === 'param' || el.localName === 'data') { if (v == null) el.removeAttribute('value'); else el._setAttr('value', v); return; }
        if (v == null) { if (!isCreate) { delete el._val; jr.markDirty(el); } return; }
        if (el._val !== String(v)) { el._val = String(v); jr.markDirty(el); }
        return;
      case 'checked': if (v == null) { delete el._chk; jr.markDirty(el); } else { el._chk = !!v; jr.markDirty(el); } return;
      case 'selected': el._sel = !!v; jr.markDirty(el); return;
      case 'className': if (v == null || v === false) el.removeAttribute('class'); else el._setAttr('class', svg ? v : String(v)); return;
    }
    if (reserved.has(name)) return;
    const attr = jr.reactToAttr(name, svg);
    if (v == null || typeof v === 'function' || typeof v === 'symbol' || (v === false && !(name.startsWith('aria-') || name.startsWith('data-')))) { el.removeAttribute(attr); return; }
    if (typeof v === 'boolean' && (name.startsWith('aria-') || name.startsWith('data-'))) v = String(v);
    el._setAttr(attr, v);
  };
  const setStyle = (el, prev, next) => {
    if (prev) for (const k in prev) if (!next || !hasOwn.call(next, k) || next[k] == null || next[k] === '' || typeof next[k] === 'boolean') el._styleDel(k);
    if (next) for (const k in next) {
      const v = next[k];
      if (v == null || v === '' || typeof v === 'boolean') continue;
      if (!prev || prev[k] !== v) el._styleSet(k, v);
    }
  };
  const applyProps = (el, prev, next, svg, isCreate) => {
    if (prev) for (const k in prev) if (!hasOwn.call(next, k) && k !== 'children') { if (k === 'style') setStyle(el, prev.style, null); else setProp(el, k, null, svg, false); }
    for (const k in next) {
      const v = next[k];
      if (k === 'children') {
        if (typeof v === 'string' || typeof v === 'number' || typeof v === 'bigint') { if (!prev || prev.children !== v) el.textContent = String(v); }
        else if (prev && (typeof prev.children === 'string' || typeof prev.children === 'number') && el.localName !== 'textarea') el.textContent = '';
        continue;
      }
      if (prev && prev[k] === v) continue;
      if (k === 'style') setStyle(el, prev && prev.style, v);
      else setProp(el, k, v, svg, isCreate);
    }
    if (isCreate) {
      if (next.defaultValue != null && el._val === undefined && el.localName !== 'select') { if (el.localName === 'textarea' || el.localName === 'input') el._val = String(next.defaultValue); else el._setAttr('value', next.defaultValue); }
      if (next.defaultChecked != null && el._chk === undefined) el._chk = !!next.defaultChecked;
      if (el.localName === 'textarea' && el._val === undefined && next.children != null && typeof next.children !== 'object') el._val = String(next.children);
    }
  };
  const rootHost = { svg: HTML };
  // same keys, same values (Object.is): a native's props that serialize
  // the same, as long as nothing in them was mutated in place (a plugin
  // passes new props to change them, as React wants; a mutated object
  // under the same reference shows on the next real change). A new object
  // equal to the old one is a change here: it serializes again, and its
  // root sends a tree that is the same (Go drops it)
  const sameProps = (a, b) => {
    if (a === b) return true;
    if (!a || !b) return false;
    let n = 0;
    for (const k in a) { if (!hasOwn.call(b, k) || !Object.is(a[k], b[k])) return false; n++; }
    for (const k in b) n--;
    return n === 0;
  };

  // ---- update priority from the event being dispatched ----
  let curEvent = null;
  const discrete = new Set(['click', 'dblclick', 'auxclick', 'contextmenu', 'keydown', 'keyup', 'keypress', 'input', 'beforeinput', 'change', 'focus', 'blur', 'focusin', 'focusout', 'mousedown', 'mouseup', 'pointerdown', 'pointerup', 'pointercancel', 'submit', 'reset', 'copy', 'cut', 'paste', 'compositionstart', 'compositionend', 'compositionupdate', 'dragstart', 'dragend', 'drop', 'touchstart', 'touchend', 'touchcancel', 'select', 'selectionchange', 'toggle', 'close', 'cancel', 'fullscreenchange', 'invalid']);
  const continuous = new Set(['mousemove', 'mouseover', 'mouseout', 'mouseenter', 'mouseleave', 'pointermove', 'pointerover', 'pointerout', 'pointerenter', 'pointerleave', 'wheel', 'scroll', 'touchmove', 'drag', 'dragenter', 'dragleave', 'dragover']);
  const eventPriority = (t) => discrete.has(t) ? K.DiscreteEventPriority : continuous.has(t) ? K.ContinuousEventPriority : K.DefaultEventPriority;
  let updatePriority = K.NoEventPriority;

  const hostTransition = React.createContext(null);
  const cfg = {
    rendererPackageName: 'clack',
    rendererVersion: React.version,
    extraDevToolsConfig: null,
    isPrimaryRenderer: true,
    supportsMutation: true,
    supportsPersistence: false,
    supportsHydration: false,
    supportsMicrotasks: true,
    supportsResources: false,
    supportsSingletons: false,
    supportsTestSelectors: false,
    noTimeout: -1,
    NotPendingTransition: null,
    HostTransitionContext: hostTransition,
    // scheduleTimeout, scheduleMicrotask, requestPostPaintCallback: configFor
    cancelTimeout: (id) => clearTimeout(id),
    getRootHostContext: () => rootHost,
    getChildHostContext: (parent, type) => {
      if (type === 'svg') return parent.svg === SVG ? parent : { svg: SVG };
      if (type === 'foreignObject') return rootHost;
      return parent;
    },
    getPublicInstance: (i) => i,
    shouldSetTextContent: (type, props) => {
      if (type[0] === '@' || type === '#slot') return false;
      const c = props.children;
      return textTypes.has(type) || typeof c === 'string' || typeof c === 'number' || typeof c === 'bigint' || (props.dangerouslySetInnerHTML != null && props.dangerouslySetInnerHTML.__html != null);
    },
    createInstance(type, props, root, host, fiber) {
      let el;
      if (type[0] === '@') {
        el = new jr.NativeElement(type.slice(1));
        el._np = props.__np || null;
      } else if (type === '#slot') {
        el = jr.newElement('div', false);
        el._slot = String(props.name);
        return el;
      } else {
        const svg = host.svg === SVG || type === 'svg';
        el = jr.newElement(type, svg);
        applyProps(el, null, props, svg, true);
      }
      el.__reactFiber$clack = fiber;
      el.__reactProps$clack = props;
      return el;
    },
    createTextInstance: (text) => document.createTextNode(text),
    appendInitialChild: (p, c) => p.appendChild(c),
    finalizeInitialChildren: (el, type, props) => !!props.autoFocus && /^(button|input|select|textarea)$/.test(type),
    commitMount: (el, type, props) => { if (props.autoFocus) el.focus(); },
    commitUpdate(el, type, prev, next, fiber) {
      el.__reactProps$clack = next;
      el.__reactFiber$clack = fiber;
      // a native or a slot rendered again with the very values it had is
      // no change: its root delivers nothing (a parent that rendered again
      // for nothing, a portal mounted under it)
      if (type[0] === '@') { const np = next.__np || null; if (!sameProps(el._np, np)) jr.markDirty(el); el._np = np; return; }
      if (type === '#slot') { const name = String(next.name); if (el._slot !== name) { el._slot = name; jr.markDirty(el); } return; }
      applyProps(el, prev, next, el._svg, false);
    },
    commitTextUpdate: (t, old, next) => { t.data = next; },
    resetTextContent: (el) => { el.textContent = ''; },
    appendChild: (p, c) => p.appendChild(c),
    appendChildToContainer: (c, child) => c.appendChild(child),
    insertBefore: (p, c, before) => p.insertBefore(c, before),
    insertInContainerBefore: (p, c, before) => p.insertBefore(c, before),
    removeChild: (p, c) => p.removeChild(c),
    removeChildFromContainer: (p, c) => p.removeChild(c),
    clearContainer: (c) => c._removeAll(),
    detachDeletedInstance(node) {
      jr.releaseFns(node);
      node._h = null;
      node.__reactFiber$clack = null;
      node.__reactProps$clack = null;
      if (jr.activeElement() === node) jr.focusElement(null);
    },
    prepareForCommit: () => null,
    // A commit of JS's own updates sends the root's tree only if a host
    // node changed: every mutation marks its node dirty. React commits a
    // root whenever any update ran in it (a plugin's usePatchVersion after
    // api.redux.refresh, which Message Logger calls on every edit and
    // delete it logs; a store subscription whose output didn't change),
    // and marking every commit's container sent the same tree again, 650
    // to 4,000 times in a perf pass. What Go renders always answers
    // (__clack.render, __clack.portalInto).
    resetAfterCommit: () => {},
    preparePortalMount: () => {},
    hideInstance: (el) => { el._hidden = true; el._styleSet('display', 'none'); },
    unhideInstance: (el, props) => { el._hidden = false; const d = props.style && props.style.display; if (d != null && d !== '') el._styleSet('display', d); else el._styleDel('display'); },
    hideTextInstance: (t) => { t._hiddenText = t.data; t.data = ''; },
    unhideTextInstance: (t, text) => { t.data = text; },
    getInstanceFromNode: (node) => node && node.__reactFiber$clack || null,
    beforeActiveInstanceBlur: () => {},
    afterActiveInstanceBlur: () => {},
    prepareScopeUpdate: () => {},
    getInstanceFromScope: () => null,
    setCurrentUpdatePriority: (p) => { updatePriority = p; },
    getCurrentUpdatePriority: () => updatePriority,
    resolveUpdatePriority: () => updatePriority !== K.NoEventPriority ? updatePriority : curEvent ? eventPriority(curEvent.type) : K.DefaultEventPriority,
    getCurrentEventPriority: () => curEvent ? eventPriority(curEvent.type) : K.DefaultEventPriority,
    resolveEventType: () => curEvent ? curEvent.type : null,
    resolveEventTimeStamp: () => curEvent ? curEvent.timeStamp : -1.1,
    trackSchedulerEvent: () => {},
    shouldAttemptEagerTransition: () => false,
    maySuspendCommit: () => false,
    maySuspendCommitOnUpdate: () => false,
    maySuspendCommitInSyncRender: () => false,
    mayResourceSuspendCommit: () => false,
    preloadInstance: () => true,
    preloadResource: () => true,
    startSuspendingCommit: () => {},
    suspendInstance: () => {},
    suspendResource: () => {},
    waitForCommitToBeReady: () => null,
    getSuspendedCommitReason: () => null,
    resetFormInstance: (form) => form.reset && form.reset(),
    bindToConsole: (method, args) => Function.prototype.bind.call(console[method] || console.log, console, ...args),
    setFocusIfFocusable: (node) => { if (node && node.focus) { node.focus(); return jr.activeElement() === node; } return false; },
    getBoundingRect: (node) => node.getBoundingClientRect(),
    getTextContent: (node) => node.textContent,
    isHiddenSubtree: () => false,
    matchAccessibilityRole: (node, role) => node.getAttribute && node.getAttribute('role') === role,
    setupIntersectionObserver: (targets, cb) => { const o = new IntersectionObserver(cb); for (const t of targets) o.observe(t); return { disconnect: () => o.disconnect(), observe: (t) => o.observe(t), unobserve: (t) => o.unobserve(t) }; },
    findFiberRoot: () => null,
    isSingletonScope: () => false,
    isHostHoistableType: () => false,
    isHostSingletonType: () => false,
    getHoistableRoot: () => document,
    hasInstanceChanged: () => false,
    hasInstanceAffectedParent: () => false,
    wasInstanceInViewport: () => true,
    measureInstance: (node) => node.getBoundingClientRect(),
    measureClonedInstance: (node) => node.getBoundingClientRect(),
    getCurrentGestureOffset: () => 0,
  };
  // everything else the reconciler reads (hydration, resources, view
  // transitions, fragment refs …) is disabled above; default to no-ops.
  const noop = () => {};
  const realImmediate = G.setImmediate, realTimeout = G.setTimeout, realMicrotask = G.queueMicrotask, realFrame = G.requestAnimationFrame;

  // inReconciler is above 0 while React or its scheduler runs. A timeout
  // interrupt unwinds past the finally, so a count left over once the task
  // is done says React was cut off mid-work (__clack.recoverReconciler).
  let inReconciler = 0;
  const withR = (fn) => {
    inReconciler++;
    try { return fn(); } finally { inReconciler--; }
  };
  // R and Scheduler are generation gen's; recovery replaces both. What React
  // runs later (microtasks, immediates, timers) goes through later(g), which
  // counts as React's work and, once g is over, schedules and runs nothing:
  // components of a discarded tree still hold its setState, and rendering
  // them again would run every plugin's component twice.
  let gen = 0, R, Scheduler;
  const later = (g, schedule) => (fn, ms) => (g === gen ? withR(() => schedule((a) => (g === gen ? withR(() => fn(a)) : undefined), ms)) : 0);
  const configFor = (g) => new Proxy(Object.assign(Object.create(cfg), {
    scheduleTimeout: later(g, realTimeout),
    scheduleMicrotask: later(g, realMicrotask),
    requestPostPaintCallback: later(g, realFrame),
  }), { get: (t, k) => (k in t ? t[k] : typeof k === 'string' && /^(supports|is[A-Z])/.test(k) ? false : noop) });
  const loadReact = () => {
    const g = ++gen;
    // the scheduler keeps the setImmediate and setTimeout it finds as it loads
    const { setImmediate, setTimeout } = G;
    G.setImmediate = later(g, realImmediate);
    G.setTimeout = later(g, realTimeout);
    try { Scheduler = jr.reload('scheduler'); } finally { G.setImmediate = setImmediate; G.setTimeout = setTimeout; }
    R = createReconciler(configFor(g)); // it requires the scheduler just loaded
    jr.reconciler = R;
  };
  loadReact();
  // What plugins import as "scheduler": the same functions for the runtime's
  // life, calling the scheduler of now (an import copies them once).
  const schedulerApi = {};
  for (const k of Object.keys(Scheduler)) schedulerApi[k] = typeof Scheduler[k] === 'function' ? (...a) => withR(() => Scheduler[k](...a)) : Scheduler[k];
  schedulerApi.unstable_wrapCallback = (fn) => {
    const p = Scheduler.unstable_getCurrentPriorityLevel();
    return function (...a) { return schedulerApi.unstable_runWithPriority(p, () => fn.apply(this, a)); };
  };
  def(G, '__clack_scheduler', schedulerApi);

  const onUncaught = (error, info) => jr.reportError(error);
  const onCaught = (error, info) => { console.error('React caught an error:', error); };
  const onRecoverable = (error) => console.warn('React recoverable error:', error);

  // Wrap Go-dispatched events so React sees their priority and type.
  const dispatch = __clack.dispatch;
  __clack.dispatch = (k, e) => {
    const prev = curEvent;
    curEvent = { type: e.type, timeStamp: performance.now() };
    try { return dispatch(k, e); } finally { curEvent = prev; withR(() => R.flushSyncWork()); }
  };
  // also when plugins or the DOM dispatch events themselves
  const jrDispatch = jr.dispatch;
  jr.dispatch = (target, ev) => {
    const prev = curEvent;
    curEvent = ev;
    try { return jrDispatch(target, ev); } finally { curEvent = prev; }
  };

  // ---- roots ----
  // id → { container, fiberRoot, element, busy }: fiberRoot is null from a
  // recovery to the next render; busy stays set when an interrupt cut its
  // render off
  const rootsById = new Map();
  // Containers a recovery replaced, by root id. Go draws their trees until it
  // unmounts or renders the root again, so their $fn ids work until then.
  const staleBoxes = new Map();
  const dropStale = (id) => { const c = staleBoxes.get(id); if (c) { staleBoxes.delete(id); jr.releaseTree(c); c._removeAll(); } };
  let jsRootN = 0;
  const JS_ROOT = 2 ** 52;
  const ensureRoot = (id) => {
    let r = rootsById.get(id);
    if (!r) {
      const container = jr.newContainer(id);
      const fiberRoot = R.createContainer(container, K.ConcurrentRoot, null, false, null, 'c' + id + '-', onUncaught, onCaught, onRecoverable, null);
      r = { container, fiberRoot, element: null, busy: false };
      rootsById.set(id, r);
    } else if (!r.fiberRoot) {
      r.fiberRoot = R.createContainer(r.container, K.ConcurrentRoot, null, false, null, 'c' + id + '-', onUncaught, onCaught, onRecoverable, null);
    }
    return r;
  };
  __clack.createRoot = () => { jsRootN++; return JS_ROOT + jsRootN; };
  __clack.render = (id, element) => {
    const r = ensureRoot(id);
    if (id > JS_ROOT) r.element = element; // only JS's own roots are rendered again by recovery
    r.busy = true;
    try {
      withR(() => {
        R.updateContainerSync(element === undefined ? null : element, r.fiberRoot, null, null);
        R.flushSyncWork();
      });
    } finally { r.busy = false; }
    dropStale(id);
    jr.markDirty(r.container); // it answers with the root's tree, an empty one too (Go drops one it has)
  };
  __clack.unmount = (id) => {
    dropStale(id);
    if (portalRootK.has(id)) { removePortal(id); return; }
    const r = rootsById.get(id);
    if (!r) return;
    if (r.fiberRoot) {
      withR(() => {
        R.updateContainerSync(null, r.fiberRoot, null, null);
        R.flushSyncWork();
      });
    }
    rootsById.delete(id);
    jr.dropContainer(id);
  };
  __clack.rootContainer = (id) => { const r = rootsById.get(id); return r ? r.container : null; };

  // ---- nested roots as portals ----
  // A patched Slack component that a native draws under another root's
  // native host node k (a message row's <Original> drawing MessageText) is
  // mounted as a portal inside that root's tree, at that native, so the
  // contexts and providers around it (plugin patches, Redux views) reach
  // it exactly as in Slack's single tree. Its own container delivers its
  // commits to its own root id.
  const portalsByK = new Map(); // host k → Map(root id → element)
  const portalRootK = new Map(); // root id → host k
  const portalSubs = new Map(); // host k → Set(rerender)
  const portalBoxes = new Map(); // root id → container
  const notifyPortal = (k) => {
    const subs = portalSubs.get(k);
    if (subs && subs.size) flushSync(() => { for (const f of subs) f(); });
  };
  const removePortal = (id) => {
    const k = portalRootK.get(id);
    portalRootK.delete(id);
    const m = portalsByK.get(k);
    if (m) { m.delete(id); if (!m.size) portalsByK.delete(k); }
    notifyPortal(k);
    portalBoxes.delete(id);
    jr.dropContainer(id);
  };
  const placePortal = (k, id, element) => {
    const was = portalRootK.get(id);
    if (was !== undefined && was !== k) removePortal(id);
    if (!portalBoxes.has(id)) portalBoxes.set(id, jr.newContainer(id));
    let m = portalsByK.get(k);
    if (!m) portalsByK.set(k, (m = new Map()));
    m.set(id, element === undefined ? null : element);
    portalRootK.set(id, k);
  };
  __clack.portalInto = (k, id, element) => {
    k = Number(k);
    placePortal(k, id, element);
    notifyPortal(k);
    withR(() => R.flushSyncWork());
    dropStale(id);
    // it answers with the portal's tree, an empty one too: now if the
    // native it goes into is mounted, else once it mounts (its layout effect)
    if (portalSubs.has(k)) jr.markDirty(portalBoxes.get(id));
  };
  __clack.portalCount = () => portalRootK.size;
  // Several roots at once, [[id, k, element], …]: k > 0 is portalInto's, else
  // it is render's. One React pass renders them all. Go draws a message row
  // from up to nine patched components, each a root of its own, and each used
  // to pay for a pass that also rendered its parent's native again. Go's
  // roots only: a JS root's element is kept for a recovery (render).
  __clack.renderMany = (list) => {
    const ks = new Set();
    withR(() => {
      for (const [id, k, element] of list) {
        if (k > 0) { placePortal(k, id, element); ks.add(k); } else R.updateContainerSync(element === undefined ? null : element, ensureRoot(id).fiberRoot, null, null);
      }
      // the natives the portals go into; one this very pass mounts finds
      // its portals itself (its layout effect)
      flushSync(() => { for (const k of ks) { const subs = portalSubs.get(k); if (subs) for (const f of subs) f(); } });
    });
    for (const [id, k] of list) {
      dropStale(id);
      if (!(k > 0)) jr.markDirty(rootsById.get(id).container);
      else if (portalSubs.has(k)) jr.markDirty(portalBoxes.get(id));
    }
  };

  // ---- native Slack components ----
  const natives = new Map();
  __clack.native = (name) => {
    name = String(name);
    let C = natives.get(name);
    if (C) return C;
    const type = '@' + name;
    C = function (props) {
      const np = {};
      let slots = null;
      for (const k in props) {
        if (k === 'children' || k === 'ref') continue;
        const v = props[k];
        if (isEl(v) || (Array.isArray(v) && v.length && v.some(isEl))) (slots || (slots = [])).push(React.createElement('#slot', { key: '$' + k, name: k }, v));
        else np[k] = v;
      }
      // nested patched roots Go mounted under this native (portalInto)
      const ref = React.useRef(null);
      const [, rerender] = React.useReducer((x) => x + 1, 0);
      React.useLayoutEffect(() => {
        const hk = ref.current && ref.current._k;
        if (!hk) return undefined;
        let subs = portalSubs.get(hk);
        if (!subs) portalSubs.set(hk, (subs = new Set()));
        subs.add(rerender);
        const pm = portalsByK.get(hk);
        if (pm) {
          // portals Go rendered before this native drew (or while it was
          // hidden) answer now, an empty one too (__clack.portalInto)
          rerender();
          for (const id of pm.keys()) { const box = portalBoxes.get(id); if (box) jr.markDirty(box); }
        }
        return () => { subs.delete(rerender); if (!subs.size) portalSubs.delete(hk); };
      }, []);
      const hk = ref.current && ref.current._k;
      const pm = hk ? portalsByK.get(hk) : null;
      const host = slots ? React.createElement(type, { __np: np, ref }, props.children, slots) : React.createElement(type, { __np: np, ref }, props.children);
      if (!pm) return host;
      const portals = [];
      for (const [id, el] of pm) portals.push(R.createPortal(el, portalBoxes.get(id), null, 'p' + id));
      return React.createElement(React.Fragment, null, host, portals);
    };
    def(C, 'name', name);
    C.displayName = name;
    natives.set(name, C);
    return C;
  };

  // ---- ReactDOM ----
  const domRoots = new WeakMap(); // container → root
  const domLive = new Set(); // WeakRefs of the roots mounted, for recovery
  const domRoot = (container, opts = {}) => {
    let r = domRoots.get(container);
    if (r) return r;
    let fiberRoot = null;
    r = {
      children: null,
      busy: false, // as rootsById's
      get _root() {
        if (!fiberRoot) fiberRoot = R.createContainer(container, K.ConcurrentRoot, null, !!opts.unstable_strictMode, null, opts.identifierPrefix || '', opts.onUncaughtError || onUncaught, opts.onCaughtError || onCaught, opts.onRecoverableError || onRecoverable, null);
        return fiberRoot;
      },
      render(children) { r.children = children; r.busy = false; withR(() => R.updateContainer(children, r._root, null, null)); },
      renderSync(children, cb) {
        r.children = children;
        r.busy = true;
        try { withR(() => { R.updateContainerSync(children, r._root, null, cb || null); R.flushSyncWork(); }); } finally { r.busy = false; }
      },
      unmount() {
        if (fiberRoot) withR(() => { R.updateContainerSync(null, fiberRoot, null, null); R.flushSyncWork(); });
        domRoots.delete(container);
        domLive.delete(ref);
      },
      // recovery: hands over the discarded fiber root, and has mount show
      // again what it showed
      reset(mount) {
        const old = fiberRoot;
        fiberRoot = null;
        if (container._c) for (const c of container._c) jr.releaseTree(c);
        container._removeAll();
        if (!r.busy) mount(() => { if (!fiberRoot && domRoots.get(container) === r) r.renderSync(r.children); });
        return old;
      },
    };
    const ref = new WeakRef(r);
    domLive.add(ref);
    domRoots.set(container, r);
    return r;
  };
  const flushSync = (fn) => {
    const prev = updatePriority;
    try {
      updatePriority = K.DiscreteEventPriority;
      return fn ? fn() : undefined;
    } finally {
      updatePriority = prev;
      withR(() => R.flushSyncWork());
    }
  };
  const ReactDOM = {
    version: React.version,
    createPortal: (children, container, key) => R.createPortal(children, container, null, key == null ? null : '' + key),
    createRoot: (container, opts) => domRoot(container, opts),
    hydrateRoot: (container, children, opts) => { const r = domRoot(container, opts); r.render(children); return r; },
    flushSync,
    unstable_batchedUpdates: (fn, a) => withR(() => R.batchedUpdates(fn, a)),
    render(element, container, cb) {
      const r = domRoot(container);
      r.renderSync(element, cb);
      return R.getPublicRootInstance(r._root);
    },
    unmountComponentAtNode(container) { const r = domRoots.get(container); if (!r) return false; r.unmount(); return true; },
    findDOMNode: (inst) => inst == null ? null : inst.nodeType ? inst : R.findHostInstance(inst),
    preconnect() {}, prefetchDNS() {}, preinit() {}, preinitModule() {}, preload() {}, preloadModule() {},
    requestFormReset() {},
    useFormStatus: () => ({ pending: false, data: null, method: null, action: null }),
    useFormState: (action, init) => React.useActionState(action, init),
  };
  // ---- recovery from a timeout interrupt ----
  // Runs the effect cleanups of a discarded tree, as unmounting it would:
  // its store subscriptions, listeners and timers would otherwise pile up
  // beside those of the tree mounted in its place.
  const disposeTree = (fiberRoot) => {
    const run = (f) => { try { f(); } catch (e) { jr.reportError(e); } };
    const todo = [fiberRoot.current];
    while (todo.length) {
      const f = todo.pop();
      if (f.sibling) todo.push(f.sibling);
      if (f.child) todo.push(f.child);
      const inst = f.stateNode;
      if (typeof f.refCleanup === 'function') run(f.refCleanup);
      else if ((f.tag === 1 || f.tag === 5) && typeof f.ref === 'function') run(() => f.ref(null));
      if (f.tag === 1 && inst && typeof inst.componentWillUnmount === 'function') run(() => inst.componentWillUnmount());
      const last = (f.tag === 0 || f.tag === 11 || f.tag === 15) && f.updateQueue && f.updateQueue.lastEffect;
      if (!last) continue;
      let e = last;
      do {
        const destroy = e.inst && e.inst.destroy;
        if (typeof destroy === 'function') { e.inst.destroy = undefined; run(destroy); }
        e = e.next;
      } while (e !== last);
    }
  };
  // QuickJS's timeout interrupt is uncatchable and unwinds past finally
  // blocks, so whatever they restore stays as it was: react-reconciler's
  // executionContext and isFlushingWork, the scheduler's isPerformingWork
  // and isMessageLoopRunning. Every render after that did nothing and every
  // root answered []. Go calls this after each interrupted task, with no JS
  // on the stack. If React was cut off it gets a fresh reconciler and
  // scheduler: the roots Go rendered are gone, and Go mounts them again after
  // the ms returned (untilMount; false if React was not cut off). Roots JS
  // made are rendered again here, after as long.
  // How long until what a recovery took away is mounted again (ms): at once
  // the first time, then 10 s, 20 s, ... up to 5 minutes while mounting it
  // is interrupted again within a minute. A component that hangs every time
  // would otherwise keep the JS thread busy for good.
  let mountAt = -Infinity, mountWait = 0;
  const untilMount = () => {
    const now = performance.now();
    if (now >= mountAt) {
      mountWait = now - mountAt > 60000 ? 0 : Math.min(Math.max(2 * mountWait, 10000), 300000);
      mountAt = now + mountWait;
    }
    return mountAt - now;
  };
  const afterInterrupt = [];
  __clack.onInterrupt = (fn) => { afterInterrupt.push(fn); }; // the TautAPI's own flags (00_core.js); fn must not run plugin code
  __clack.recoverReconciler = () => {
    updatePriority = K.NoEventPriority;
    curEvent = null;
    jr.resumeTasks();
    jr.resumeFlush();
    for (const fn of afterInterrupt) { try { fn(); } catch (e) { jr.reportError(e); } }
    const internals = React.__CLIENT_INTERNALS_DO_NOT_USE_OR_WARN_USERS_THEY_CANNOT_UPGRADE;
    internals.T = null; // startTransition's, cut off in a plugin's scope function
    // (internals.H says nothing: between renders it is ContextOnlyDispatcher)
    if (inReconciler <= 0 && !R.isAlreadyRendering()) return false;
    inReconciler = 0;
    // S chains to the discarded reconciler's; the new one sets its own
    internals.H = internals.A = internals.S = null;
    for (const w of contexts) { const c = w.deref(); if (c) c._currentValue = c._currentValue2; else contexts.delete(w); }
    loadReact();
    const wait = untilMount();
    const mount = (f) => { if (wait > 0) realTimeout(f, wait); else jr.immediate(f); };
    const old = [];
    portalsByK.clear();
    portalRootK.clear();
    portalSubs.clear();
    for (const [id, box] of portalBoxes) { jr.dropContainer(id); staleBoxes.set(id, box); }
    portalBoxes.clear();
    const again = [];
    for (const [id, r] of rootsById) {
      if (r.fiberRoot) {
        old.push(r.fiberRoot);
        dropStale(id);
        staleBoxes.set(id, r.container);
      }
      jr.dropContainer(id); // not dirty anymore: Go isn't sent the empty tree
      r.container = jr.newContainer(id);
      r.fiberRoot = null;
      if (id <= JS_ROOT) continue;
      if (r.busy) jr.markDirty(r.container); // its own render hangs: an empty tree, and not again until JS renders it
      else again.push(() => { if (rootsById.get(id) === r && !r.fiberRoot) __clack.render(id, r.element); });
    }
    for (const f of old) jr.immediate(() => disposeTree(f));
    for (const f of again) mount(f);
    for (const w of domLive) {
      const r = w.deref();
      if (!r) { domLive.delete(w); continue; }
      const f = r.reset(mount);
      if (f) jr.immediate(() => disposeTree(f));
    }
    console.warn('react-host: recovered reconciler after JS interrupt');
    return wait;
  };

  ReactDOM.default = ReactDOM;
  def(G, 'ReactDOM', ReactDOM);
  jr.define('react-dom', (m) => { m.exports = ReactDOM; });
  jr.define('react-dom/client', (m) => { m.exports = ReactDOM; });
})();

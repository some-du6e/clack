# internal/slick: Slick plugins, natively

Requirement (Karim, 2026-11-07): Taut and Slick plugin support "with no mistakes as if it was native slack", importing plugins unmodified, natively, "with no ifs".

Slick (https://github.com/3kh0/slick, GPLv3) plugins are TypeScript classes extending `SlickPlugin` from `$slick`. They patch Slack's React components by name, read and patch Redux, listen to RTM, transform outgoing messages, store data, and may have a privileged `main.ts` half that Slick runs in Electron's main process. Clack runs the files Slick builds, unmodified. No Slick code is in this repo: the contract (src/shared/Plugin.ts, src/shared/settings.ts, src/shared/main.ts, src/plugins/README.md, src/app/pluginManager.ts) is implemented independently.

## Design: Slick runs on Taut's runtime

Slick's API grew out of Taut's (its messages.ts says "Ported from Taut"), so both map onto the same machinery. Slick plugins run **inside Taut's jsrt runtime**: one JS engine, one Redux mirror, one patchComponent registry, one thunk table, one set of composer/message hooks. Everything the UI owners wired for Taut (slackc patch points, `taut.Dispatch`, `TransformSendBlocks`, `SendCheck`, `MessageView`, `MemberView`, overlays, Preferences tabs) works for Slick plugins with no extra call sites.

```
 Slick plugin .js (Slick's build:plugin) [+ <id>.main.js, its main.ts]
        │ require('$slick'), React global, this.api.*
 ┌──────▼──────────────────────────────────────────────────────────┐
 │ internal/slick  js/10_plugin.js  $slick (SlickPlugin, PLUGIN_APIS),
 │                                  loader, lifecycle, SlickBridge
 │                 js/20_api.js     SlickAPI per plugin (scoped, requiredAPIs-gated)
 │                 js/30_main.js    main halves: MainCtx, Node/Electron shims
 │                 Go: manager, settings.json, schema coercion, themes,
 │                     Preferences > Slick model, host functions
 ├─────────────────────────────────────────────────────────────────┤
 │ internal/taut   TautAPI internals (__taut), Redux mirror, thunks,
 │                 composer/message hooks; taut.Extension shares the runtime
 ├─────────────────────────────────────────────────────────────────┤
 │ internal/jsrt   QuickJS on wazero, web APIs, React + host renderer
 │ internal/ui/slackc  patch points, layout, CSS
 └─────────────────────────────────────────────────────────────────┘
```

**Zero cost.** `slick.New` reads `plugins.json`, `settings.json`, `user.css`, `themes/*.json` and each plugin's cached `.meta.json`. With no plugin enabled, no JS engine starts (`TestZeroCostWithoutEnabledPlugins`). Themes and custom CSS are converted in Go and handed to the UI as stylesheets, so they never start JS either.

## Wiring (ui-shell)

```go
t, _ := taut.New(taut.Options{…})      // as today
s, _ := slick.New(slick.Options{
	Taut:     t,
	OpenURL:  openURL,                  // MainCtx.shell.openExternal
	OpenFile: nativeFilePicker,          // `file` settings, MainCtx.dialog.openFile ("" = cancelled)
	SlackCSS: slackc.NativeTransitionsCSS, SlackCSSHref: slackc.SlackCSSHref, // Slack's stylesheet in the page
	SpellChecker: setSessionSpellChecker, // Electron's session.setSpellCheckerEnabled → composer spellcheck
})
defer t.Close()
defer s.Close()                         // close Slick first

s.SetRoute(teamID, channelID)           // on every navigation: location.pathname, getCurrentChannelId, workspace restrictions
s.SetDark(dark)                         // themes with a "mode" apply only in that mode
s.ReloadThemes()                        // after new files land in <Dir>/themes (Download Slick's themes)
ch, stop := s.Subscribe()               // repaint Preferences > Slick on change
```

The color scheme also reaches JS through slackc's `SetViewport`: `document.body` carries Slack's `sk-client-theme--dark` or `sk-client-theme--light`, so theme and plugin rules keyed on `.sk-client-theme--dark` match (on native widgets too, through the document at the bottom of slackc's element stack) and plugins' `body.classList.contains('sk-client-theme--dark')` checks see dark mode.

**Slack's page.** Each runtime gets Slack's linked stylesheet (`<link rel=stylesheet>` with `Options.SlackCSS`: the transitions Slack's CSS declares for the parts Clack's natives animate, `slackc.NativeTransitionsCSS`) and mirrors of the client's shell elements (`.p-client_container > .p-ia4_client… > .p-client_workspace_wrapper > .p-client_workspace`, `__clack.markNative`: in the document for queries, drawing nothing themselves). jsrt's CSSOM is real enough for plugins that read it: stable `CSSStyleRule`/`CSSMediaRule`/… objects, `style.getPropertyValue` with the `transition` longhands, CSSOM edits written back to the sheet. Snappy finds Slack's transitions there, and its override (`transition-duration: .01ms`) reaches the natives through the cascade (`slackc.Styled.Transition`).

Styles arrive through the same `UIHooks.SetStyle` Taut uses: `plugin:<id>:<key>` from plugins, `slick:theme` and `slick:user` from Slick. That is the only new wiring. Slick's notification filters (ShutUpSlackbot, StreamerMode, SelfCare) sit where Slick's own do: on the toast about to go to the system (Slick patches Electron's `Notification.prototype.show`; Clack's `slick.AllowNotification`, from `ui/notify.go`), so they see its title, subtitle and body whatever `showNotification` was handed.

**Native surfaces follow the tokens.** In Slack every surface is painted from `--dt_color-*`, `--sk_*` and the plt ramps, so a theme's `:root,…{--x:… !important}` rule recolours the whole client. Clack's native palettes (`theme.Palette`, the views `pal`, richview's message palette) do the same. When `slackc.Styles` changes, `css.Engine.RootTokens` cascades `html > body.sk-client-theme--dark|light > .p-client_container` over Slack's captured raw tokens. Each field Slack paints from a token takes the override (`theme.ApplyTokens`; the field-to-token table lives in `internal/ui/theme/tokens.go`). Fields whose tokens no sheet touches keep their measured values, so with no theme nothing changes. Three surfaces the bundled themes repaint with raw CSS are read from their Slack classes: `.p-theme_background` (window gradient), `.p-view_contents--sidebar` and the primary view (`.p-view_contents--primary` with `.p-message_pane` inside, Material's `--slick-material-background`). The native sidebar is an element of that class, so token overrides scoped to it reach its rows. A solid primary-view background answers for the pane token (`rgb(var(--sk_primary_background))`), so the theme, message list, richview and views palettes all take it. The cost is one atomic load per frame; the palette is recomputed only when a sheet changes, and on a light/dark switch.

What ui-shell has to draw: **Preferences > Slick** from `s.Settings()` (below), and the new component boundaries in [PLUGINS-components.md](PLUGINS-components.md) §9, owned by the UI packages listed there.

## Preferences > Slick: `s.Settings()`

Shaped like Slick's settings UI (src/app/settings.tsx), four tabs:

- **Slick** (overview): not in Clack. There is no global switch: each plugin has its own. `ConfigError` is set when settings.json is invalid (no theme or workspace choice is saved until it's fixed, like Slick).
- **Plugins**: `Filters` (All, On, Off, User plugins, Problems; the last two only when non-empty), a search box over id, name, description, authors and category, and `Sections`, the plugins grouped by category in Slick's order (`Categories`, then "User plugins", then "Other"), each with an icon name and an "N on" count. A row is a `PluginInfo`: name, mrkdwn description, `Authors` (Slack mentions), switch (`SetEnabled`), running/error state, and a detail view with:
  - **Settings**: `Options` in schema order. Controls by `Type`: `boolean` toggle, `number` field (`Min`/`Max`), `text` field (`MaxLength`), `color` picker (hex), `select` dropdown (`Options`), `file` picker (`Accept`, value is the path; `OpenFile`), `names` (Slack user id → name rows, see Nicknames), `schedule` (rules of `days`, `start`, `end`, `status` from `Statuses`, see OfficeHours). `SetOption` coerces like Slick, `ResetOption` removes a stored value (`Stored`). `Live` settings apply without a restart, `Relaunch` ones say "restart Clack".
  - **Workspaces**: `SetWorkspaces(id, nil | ids)`, hidden when `AppWideReason` is set.
  - **Source**: "Installed from a URL" (`Source`) or "from a file"; `HasMain` and `Capabilities` for a privileged half; **Remove plugin** (`Remove`, deletes its data) and `ClearData`.
- **Themes**: a theme with a `mode` applies only in that mode, as in Slick (8 of the 10 bundled themes are dark-only). Picking one in the other mode switches Clack to it (`slickPage.pickTheme`, Appearance's Light/Dark choice, which ends Sync with OS); switching back turns it off. `Themes` cards (Slack, each bundled theme, imported ones, "Custom CSS only"), each with a `Preview` swatch and "Only in dark/light mode". `SetTheme`, `ImportTheme(json, filename)` (256 KiB max), `RemoveTheme`. **Custom CSS**: `UserCSS` / `SetUserCSS`. Slick edits it in Monaco; Clack's is a native code box (`css_editor.go`), the one place custom CSS is edited.
- **Install plugins**: install a file (`Import`, renderer or `.main.js`), **Install from URL** (`InstallURL`; https or localhost, GitHub file pages become raw URLs; re-downloaded 15 s after start and every 3 hours), **Check for updates** (`UpdateUserPlugins`), `AutoUpdates` / `SetAutoUpdates`.

Plugins' own `settings.addTab` tabs come through Taut's `UIHooks.PreferencesTabs` and render with `Bridge.RenderPreferencesTab`, like Taut plugins' tabs. A plugin's `settings.panel(render)` (Slick #473) is its own React on its detail page: a **Customize** card after Settings, as Slick's settings.tsx draws it. `PluginInfo.Panel` is true while the plugin runs with one; `Slick.RenderPanel(root, id)` mounts the plugin's one root into a slackc Sub (`__taut.slickPanelElement`, through `taut.Bridge.Mount`), drawn with the slackc tree path the other plugin UI takes. As on Slick's page, that root calls the plugin's current `render` again when the page re-renders (the plugin started, stopped or had a live setting changed), so the panel keeps its React state across a setting change and a restart, and only a new plugin runtime mounts it afresh. Better Message Menu's editor is one.

## Files

`~/.config/clack/slick/` (or `$CLACK_HOME/slick`):

| file | what |
|---|---|
| `../plugins.json` | the plugins' switches and settings, shared with Taut ([PLUGINS.md](PLUGINS.md)) |
| `settings.json` | what else is in Slick's own file: `{theme?, importedThemes?, pluginWorkspaces?}`. A Slick desktop settings.json can be dropped in: its plugins move to `plugins.json` at the next start. Unknown keys are kept. |
| `user.css` | custom CSS |
| `themes/*.json` | bundled themes (copy Slick's `themes/`; Clack doesn't ship them) |
| `plugins/<id>.js` | a renderer as `build:plugin` wrote it |
| `plugins/<id>.main.js` | its privileged half, from `internal/slick/build/build.mjs` |
| `plugins/<id>.meta.json` | cached declarations (id, name, category, schema, liveSettings, requiredAPIs, main capabilities), keyed by a hash of both files |
| `plugins/sources.json`, `plugins/prefs.json` | install URLs, Slick's user-plugin-prefs (`autoUpdate`) |

Plugin data (Slick's `blobStore('plugin:<id>')`: `api.storage`, `api.Cache`, stored files, `MainCtx.storage`) lives in Taut's data store under `slick:plugin:<id>` (`taut/storage/slick~plugin~<id>.json`), and `MainCtx.secrets` under `slick:plugin:<id>:secrets` in Taut's 0600 secret store. One write-back and one flush cover both systems. Clack itself stores no message contents; what a plugin keeps (MessageLogger) is its own data, as in Slick.

`localStorage['localConfig_v2']` is served from Go (Slack's per-team `{id, name, domain, user_id, token, url}`, `lastActiveTeamId`), never written to disk and read-only. It includes the session token, as Slack's page does for Slick plugins.

## Building plugins: `internal/slick/build/build.mjs`

```
node internal/slick/build/build.mjs <slick checkout> <out dir> [plugin dirs…]
```

Runs Slick's own build from a Slick checkout (`bun install --ignore-scripts` first):

- Renderer: Slick's `buildUserPlugin` (scripts/build/plugin.ts, what `bun run build:plugin` runs). It refuses Slick's 18 first-party plugins that have a `main.ts` ("privileged halves only ship bundled into Slick"); those are built with Slick's page build options (`pageBuildOptions` + `pagePlugins` from scripts/build/app.ts) into the same file format, with `$slick` left to the host and Slick's shared code bundled in, as Slick itself bundles them.
- Main half: `main.ts` bundled for node (electron external), queued on `globalThis.__slickMainPlugins`, with Node's `process`/`Buffer` from the host.
- `manifest.json` records how each file was built.

Import order: the renderer first, then its `.main.js`.

## API coverage

Everything in `SlickAPI` (src/app/pluginManager.ts) and `$slick`:

| API | Clack |
|---|---|
| `$slick`: `SlickPlugin` (statics, `log`, `stop`, `onSettingsChange`), `PLUGIN_APIS`, default export | js/10_plugin.js |
| lifecycle: start/stop/onSettingsChange with 5 s timeouts, scope disposed before `stop()`, live settings (all changed keys in `liveSettings`) vs restart, failed start stays failed until its config changes, `isActive()`, `signal` | manager.go + js |
| `patchExport(name, wrap)` (Slick's `hookExport`, tracked) | js/20_api.js: wraps `canEditMessage` and `canDeleteMessageHelper`, the ones Clack has, for JS callers (Clack's own menus use its native rules). `canPlaySound`, `isBackDisabledForMainWindow` and `isForwardDisabledForMainWindow` are kept and never called; any other name logs a warning, where Slick throws |
| `requiredAPIs` gating (`Plugin must declare requiredAPIs: x`; omitted = all) | js/20_api.js |
| `patchComponent` (string or `{displayName, filter, component}`), `getComponent`, `waitForComponent`, `getRenderedComponent`, `waitForRenderedComponent`, `getComponentSource`, `getExport`, `getByProps`, `waitForExport`, `getValueSource`, `findModuleId`, `moduleSources`, `getFiberFromNode` (null: no fibers) | Taut's registry and modules |
| `setStyle(css, key)` (namespaced `plugin:<id>:<key>`, null removes), `onDocument` (Clack has no pop-out documents: kept, never called), `deferResizeWork` (Taut's gate holds the window's `resize` events; Slick's also holds ResizeObserver callbacks over the hold and delivers the latest entry per target when it ends, as src/app/api/resize.ts does) | Taut, js/20_api.js |
| `redux`: getStore, getRawState, useReduxState, usePatchVersion, patchState, patchSlice, mapEntries, patchThunk, getThunkCreator, waitForThunkCreator, dispatchThunk, refresh | Taut's mirror |
| `rtm.on(type)` by type, subtype or `*` | Taut's RTM + subtype routing |
| `messages`: getRawMessage, asRawMessage, getMessageBotId (`slick_bot_id`), injectMessages, diagnostics, modifyMessageObject (`sentBy`), useActivityMessage, useMessageBot | js + Taut |
| `members`, `channels` (getCurrentChannelId from the route), `blocks` (makeDelta, fromDelta, toPlainText, toMarkdown), `files.upload`, `elements` (25 incl. MemberLink, Emoji, Popover, Menu, MenuItem, MenuItemHeader, MenuSeparator), `menu.Menu`, `modal` (openModal, confirm, alert), `react` | Taut |
| `menu.addMessageActions(provider)` (tracked), `menu.getMessageActions(context)` (Slick #473, src/app/api/menu.tsx) | js/20_api.js: Slick's own `MAMenu` patch (Slick's `menuReady`, which Slick loads with the menu API and keeps). Clack installs it with the first provider and removes it with the last: with no provider it changes nothing but drop `slickMessageActionsHandled`, which Clack's MAMenu ignores, so without one every message menu stays Clack's own (drawn in its first frame, no JS round trip), even with plugins running that declare every API (IgnoreTime, CallTimer). It goes in innermost (`__taut.patchComponentInner`), where Slick's load order puts it: every plugin's MAMenu patch wraps it. Each render asks every provider with MAMenu's props (`channelId`, `ts`, `threadTs`, `messageContainerType`, …); a provider that throws or returns nothing is logged and skipped; a later provider's id replaces an earlier one's; `data-qa` defaults to the id. On the root menu (`autoClogProps.uiComponentName` `message_actions_menu`) the actions whose ids the menu doesn't have go in one group of their own after its groups, unless an outer patch placed them and passes `slickMessageActionsHandled` (Better Message Menu); `onSelectAction` runs a provider action's `onSelect` and `onTriggerClose`, and passes the rest on. Clack's native side: `popups/actions_mamenu.go` (below) |
| `settings.panel(render)` (tracked) | js/20_api.js, Preferences > Slick's Customize card (above) |
| `onMessageSendDelta` | transforms run over the Delta of the outgoing blocks; in-place edits count; only a changed Delta is turned back into blocks |
| `onMessageSendBlocks` | Taut's send transforms (sends, edits, schedules) |
| `addSendCheck(blocks, {channelId, threadTs})` | Taut's send checks; `ComposerContext.Blocks` carries the message |
| `storage` (get/set/delete/clear/keys/entries), `Cache(name, ttl, max)`, `storedFileUrl` (stored blobs, or the `file` setting's path) | js over Taut's data store |
| `settings.set` (saved now, applied after), `settings.addTab` | manager.go, Taut's Preferences tabs |
| `userAPI` (Slick's own: `[slick]` messages, the answer's JSON whole in `failed:`, its 429 and rate-limit retries, `res.json()`'s SyntaxError, fetch's `Failed to fetch`; 05_slack.js `makeUserAPI`), `fetch` (`{status, body}`, no CORS), `loader` (`'electron'`), `Store`, `id` | Taut / jsrt |
| `main.call` / `main.on` | the main half in the same runtime, args and results cloned like IPC, Slick's error strings |
| Slick's `SlickBridge` (`getBridge()`) for plugins bundling Slick's shared code | js/10_plugin.js |

**The message actions menu (`MAMenu`).** Slack's MessageActionsMenu (boot-shared 2rcC) renders `MAMenu` with the menu's action descriptors in groups (`actions`), `renderMenuItem`, `onSelectAction`, `autoClogProps` and the message (`ts`, `channelId`, …); MAMenu draws each group (the button classed `p-message_actions_menu__<id>` plus the descriptor's `className`, a separator between groups) and sends a pick to `onSelectAction(event, {id, uiElement}, context)`, then to Slack's own handler when that answers falsy. Every Clack message menu draws it as a boundary inside MessageActionsMenu, with Slack's `Menu` inside it (no MenuFromTemplate: as in Slack, MenuFromTemplate patches don't reach message menus): the More actions menu, the message context menu (in the channel, the thread pane, the Threads and Unreads views and pins) and a search result's More actions (`newSearchResultMenu`). Its `actions` are the native rows as Slack's descriptors (`MenuItem.Action` is the row's Slack id: `edit_message`, `mark_unread`, `later`, `remind`, `subscribe`, `copy_link`, `copy_text`, `organize_actions_menu` with `pin` in `submenuActions`, `connect_to_apps_actions_menu`, `add_reaction`, `comment`, `share_message`, …), and what a patch hands its Original is what the menu draws: rows reordered, renamed, hidden, moved into Organize (its submenu is the `submenuActions` its descriptor comes back with), rows Clack doesn't have, classes plugin CSS lays out (`popups/menu_tiles.go`: a row whose `li` CSS makes an inline box with a width sits beside its neighbours, and a column-flex button stacks its icon over its label: Better Message Menu's big buttons). Rows are known by their Slack ids (an app shortcut's by its action id, `data-qa` `app_action_<id>`); a row without one is known only under its own parent, so a shortcut can't take another row's place. Picking goes the way Slack's `dispatchMessageAction` goes, `onSelectAction(event, {id, uiElement}, context) || native(…)`: a row with an id Clack doesn't have goes to the patched `onSelectAction` alone; once a patch replaced `onSelectAction`, a native row asks it first (`slackc.JSFunc.CallTruthy`: JS answers at once, a returned Promise counting as truthy and a throw stopping the pick) and runs only on a falsy answer, once, from a pick overlay shown at the click (`maPick`), so it runs in the menu's view container (a split view's Reply in thread opens there), with that frame's clipboard and the click's modifiers; with no runtime to answer, it runs. A pick the plugin answers more than a second late (behind a busy JS thread) doesn't run its row: Slack's runs in the click's handler while the page waits, and Copy link or a dialog seconds later would land over whatever the user did since. Organize and Connect to apps open as Slack's do: through their submenu components (`OrganizeMessageActionsSubmenu`, `ConnectToAppsMessageActionsSubmenu`) and a MAMenu of their own, nested in the root MAMenu's tree, with their own actions (Organize's own rows, not the root descriptor's `submenuActions`; Better Message Menu hands Organize its section through a context) and MessageActionsMenu's own `onSelectAction`: a patch on the root MAMenu isn't asked about their rows, one on theirs (no `autoClogProps`, `isSubmenu`) is. A reminder preset picks through the root's `dispatchMessageAction` as `{id: "remind"}` (Slack's RemindSubmenu). A submenu action's key (Organize's Pin, P) works from the root menu, as Slack's MessageActionsMenu `onMenuKeyDown` runs it, without asking the plugin. While a patch can change it, a message menu waits up to 150 ms (`maHold`) for the plugin's layout before it draws its own rows, so it shows once, as the plugin laid it out; keys pressed meanwhile wait too, then go to the rows the plugin laid out (Escape closes at once). Plugin builds from before #473 still work: ChatTabs' patch with a filter on the menu's render source (`renderActionGroup`, `dispatchMessageAction`) finds MAMenu (`REAL_SOURCES` in taut's 04_react.js), and MessageLogger's `MessageActionsMenu` and `Menu` patches still add their rows. Tests: `TestMessageActions*`, `TestOldMessageMenuPatch`, `TestSettingsPanel` (internal/slick), `TestMessageMenu*` (popups, plugins written in the tests, picked through Gio's router: `TestMessageMenuSelectActionDecides` for the answers, `TestMessageMenuSubmenuSelectAction` for a submenu's own MAMenu, `TestMessageMenuNativeRowsThroughPlugin` for Clack's rows on that path, `TestMessageMenuNativeWithoutProviders` for menus with no provider, `TestMessageMenuKeysWaitForPluginLayout`, `TestMessageMenuStalePickDoesNotRun`, `TestMessageMenuOldMenuRows` for a pre-#473 MessageLogger's rows), `TestMessageMenuPickInSplitView` and `TestMessageMenuPickSplitClick` (internal/ui), and with the built plugins `TestSlickViewChatTabs`, `TestSlickViewMessageLogger`, `TestSlickViewBetterMessageMenu`, `TestSlickViewBetterMessageMenuOrganizesLoggerRows` (popups) and `TestSlickViewChatTabs`, `TestSlickViewBetterMessageMenuPanel` (internal/ui).

**Main halves' modules.** `electron` also has `powerMonitor` (listeners are kept, never called), `globalShortcut` (`register` answers false: Clack has no system-wide shortcuts), `screen` (synthetic primary display), `desktopCapturer` (`getSources` resolves `[]`), `app.getAppMetrics` (`[]`), `app.commandLine` (empty switches), and `shell.showItemInFolder` (no-op). `node:module`'s `createRequire` reaches the same modules and refuses native addons (`.node`). The `popup(ctx, details)` hook of Slick #575 is accepted and never asked: Clack opens no plugin pop-outs.

**MainCtx** (src/shared/main.ts), capabilities enforced (`used "x" without declaring it`): `settings`, `onSettingsChange`, `log`, `emit`/`emitTo`, `storage`, `secrets` (0600 store), `net.fetch` (Go HTTP, no CORS), `net.block`/`net.intercept` (applied to every fetch in the runtime; Clack loads no Slack web assets, so these see plugin traffic), `protocol.register` (boot only; `fetch('<scheme>://…')` reaches the handler), `notifications.filter` (one chain over every toast just before it goes to the system, Electron-shaped options: title, subtitle, body, silent; a toast asks no JS while no filter is registered), `shell.openExternal`, `dialog.openFile`, `cookies` (Taut's cookie host), `sessions` (one session in Clack), `switches` (Clack has no Chromium: what each enabled main half's `boot` appends with the current settings is kept in `switches.json` for the next start, where `ignore-gpu-blocklist` lets an X11 window use Vulkan and `disable-crashpad`/`disable-crash-reporter` do nothing, since Clack uploads no crash reports and crash.log stays on; `switches.go`), `frames.onFrame` and `media` (no frames or screen capture in Clack: accepted, never called). rpc handlers' `sender` is the window's WebContents: `id`, `getURL()` (the client URL of the current route), `session.fetch` (a `Response`, through the same path as `net.fetch`, no Slack cookie added), and `on`/`once`/`removeListener`, where `before-input-event` gets the window's keydown/keyup (`preventDefault` keeps the key from the page) and `destroyed`/`did-start-navigation` never fire (Clack's one window isn't destroyed or navigated while main halves run). Lifecycle: `boot` once per runtime, `ready` when enabled (its disposer runs on disable), `window` once, settings listeners on change; a renderer restart doesn't restart the main half. Node for main halves: `fs` (read-only, and only files the user picked for that plugin's `file` setting, never its schema default or a path the plugin set itself, outside Clack's config, Slick and Taut dirs, 16 MiB cap), `path`, `os`, `stream.Readable.toWeb`, `crypto.createHash`, `util.promisify`, `events`, `url`, `process`, `Buffer`; other builtins load and throw `ENOSYS` when used. `electron` is mostly a stub. The parts that are real: `session.defaultSession.setSpellCheckerEnabled` / `isSpellCheckerEnabled`, which are Clack's composer spellcheck (`Options.SpellChecker`: off overrides the `webapp_spellcheck` pref, on leaves it to the pref); `app` (`isPackaged` true, the badge count kept but never drawn, the app's events: `browser-window-focus` when Clack's window takes the focus) and, on macOS, `app.dock`, whose `setIcon` is Clack's Dock icon (`Options.SetAppIcon`; null puts Clack's own back) while its badge is kept and its bounce does nothing; `BrowserWindow.getAllWindows()` is Clack's window, whose `setIcon` is Clack's window and taskbar icon on Windows and X11 (`WM_SETICON`, `_NET_WM_ICON`; Wayland takes the icon from the .desktop file, as Electron's does); `nativeImage`, done in Go (nativeimage.go): PNG and JPEG data URLs, files and buffers, `resize` (a side left out keeps the aspect), `toBitmap`/`createFromBitmap` (BGRA, premultiplied, as Skia's), `toDataURL`, and `createThumbnailFromPath` for icon files (an .icns's largest PNG, an .exe's first icon group; a folder such as an .app has none). Its file reads decode only images, and only files the user picked through that plugin's `dialog.openFile`, its `file` settings, or Slack's own icons (the installed Slack's resources, `/usr/share/pixmaps`, `/usr/share/icons`). `nativeTheme.shouldUseDarkColors` is Clack's mode, with `updated` when it changes; `systemPreferences.getUserDefault` reads macOS's user defaults; `process.resourcesPath` is the installed Slack's resources folder ("" without one). Clack's build of a main half makes Slick's own desktop icon (`assets/desktop-dev.png`, `assets/desktop-linux/512.png`) Clack's, so the app icon a main half puts back is Clack's.

## Acceptance (`.github/workflows/slick.yml`)

Clones Slick, builds every plugin with build.mjs (artifact `slick-plugins`, never committed), then `go test ./internal/slick/...` with `SLICK_PLUGINS_DIR`. For each plugin: import the built file(s) as a user does, enable it (with the settings it needs to act), assert it starts with no error, list what it registered (components, thunks, slices, styles, RTM types, send hooks, net rules, protocols, notification filters, tabs), run its behaviour check, disable it and assert everything it registered is gone and stop() ran, then enable it again. Taut's workflow runs Taut's 40-plugin acceptance on every taut change.

Behaviour checks (synthetic workspace, fake Slack API, no network): HumanCount (header count), Censorship (message view masked), Nicknames (member view renamed), SilentTyping (typing thunk swallowed), NotShitMarkdown (`**x**` sent bold), ClearURLs (main half fetches rules, links cleaned on send, and on paste through the composer's stand-in Quill clipboard once it patched it on the composer's focusin), UserPronouns (pronouns rendered), IgnoreTime (stylesheet), OfficeHours (`users.setPresence` away inside a window), oneko (cat in the document, mousemove forwarded; in the whole client, `TestPluginGapOneko`: the cat runs to the pointer and its sprite frame is drawn), NoTrack (telemetry fetch blocked), ShutUpSlackbot (slash-command notices dropped, others shown), Experiments (forced group in state, Preferences tab), HaikuWarning (a 5-7-5 message waits for the dialog), HcaStatus (main-half lookup marks the sender), CustomFonts (font stylesheet), StreamerMode (notifications silenced, main half's `setActive`), ChatTabs (Ctrl+W through the main half's `before-input-event`), InstalledApps (marketplace page through `sender.session.fetch`, no cookie), RestrictedChannelWarning ("Post anyway" in the roadblock), Snappy (its transition overrides for Slack's stylesheet). The others are checked for start, registration and clean teardown. `TestSnappyInClack` follows Snappy further: its override makes a native's transition instant in slackc's cascade, its spellcheck setting toggles the composer spellcheck live, its switches follow its settings and go when it's off, and every setting's Preferences description says what it does in Clack.

The `ui-slick` workflow's `TestSlickView*` tests (one per plugin surface, listed in [PLUGINS-live-slick.md](PLUGINS-live-slick.md)) draw the real native views with the plugins installed.

Results are in the latest `slick` run's "acceptance summary" step (`ACCEPT n/53 pass: …`).

## Security

See [SECURITY.md](SECURITY.md) §3. In short:
- `shell.openExternal` allows only http, https and mailto, at most 3 opens per 10 s. It's checked in Go, and the electron shim gets the same check.
- `protocol.register` refuses reserved schemes (http, https, file, slack, data, blob…), and each scheme has one owner.
- The allowed capability set is fixed at load and shown in Preferences.
- An auto-update never adds a main half.
- Installs from a file or URL show Slick's warning and the plugin's capabilities before any code runs (`Peek`).
- Message-keeping plugins (MessageLogger) keep their storage in memory unless the user turns on **Keep on disk**.
- All plugins share one JS realm, so the boundary between plugins is install-time consent, not a sandbox.

Plugins that work alone can break each other, and the acceptance suite loads one at a time, so combinations found live get their own tests: `TestHaikuWarningWithChatTabs` (internal/slick: the send check with ChatTabs' renderer, main half, tab bar and Ctrl+W wired) and `TestSlickViewHaikuWarningWithChatTabs` (internal/ui: the real composer and key routing). With ChatTabs on, its window `keydown` listener made the shell forward keys to JS from a catch-all key filter that ran first in the frame, so it took the composer's Enter: nothing was sent and no send check ran. Window/document key listeners now get only the keys no widget took.

Send checks may wait for the user as long as they like. But a task the jsrt watchdog interrupts leaves the promises it would have settled pending forever (QuickJS), so once that has happened a send check still pending with nothing open for the user (no plugin modal, no open dialog) for 10 s is ignored like a check that threw, and logged.

## Known gaps

- Component boundaries: every name the Slick plugins patch has a `slackc` boundary (PLUGINS-components.md §9.1). The Threads, Unreads and Activity views draw Slack's ReactionBar with its add-reaction button (CopyReacted).
- CSS on natives: `:has()` sees the parts a native declares (`ClassDef.Kids`: the thread header's channel entity, the composer's pending files and broadcast row), not the rest of what it draws. `@container` queries always apply, so SlimMessageBox's one-line composer doesn't stack again below its container width as in Slack.
- Huddle plugins: Clack's huddles are native, with audio, video and screen share. CallTimer's timer and LetMeSee's points draw in them; BetterHuddles replaces Slack's call with its own Chime client over browser WebRTC, which jsrt can't run; HuddleMuteDetector waits for a mute alert Clack's huddle doesn't dispatch to plugins.
- Pop-out windows (`onDocument`) and frames (QuietSpotify's Spotify embeds) have no Clack equivalent: accepted, inert. Chromium switches other than the three above are kept and change nothing.
- AccountSwitcher's main half moves Slack session cookies between accounts; in Clack that maps to Taut's cookie host and one session, so switching accounts goes through Clack's own sign-in.

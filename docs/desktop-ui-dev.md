# Desktop UI Development Guide

This guide is for contributors who want to develop the desktop wallet UI.

## Architecture at a glance

The wallet binary (`caribou`) interacts with the browser via an HTTP server (`wallet/appserver`)
that serves a single-page React app. The web assets are built using a node script
that runs Webpack and TypeScript, compiling the .tsx and .scss files into the `desktop/dist/` folder.
The build output in `desktop/dist/` is embedded (`go:embed`) into the `caribou` binary by
`wallet/appserver/embed_desktop.go`, and the fonts and images in `shared/` by
`wallet/appserver/embed.go`.

The React app communicates with the wallet core through the HTTP server via two mechanisms:

- **REST**: `POST /api/...` for commands (JSON in, JSON out).
- **WebSocket**: `/ws` for `CoreNote` push notifications (balance, sync, tx,
  rate, tip-change, etc.).

## Repository layout

```text
wallet/appserver/
├── appserver.go        # chi router, TLS, CSRF, cookies, session keys
├── api.go              # REST handlers — /api/* surface
├── embed.go            # //go:embed shared/img shared/font
├── embed_desktop.go    # //go:embed desktop/dist (the mobile tag uses embed_mobile.go)
├── jsintl.go           # registers the UI locale strings with the intl package
├── package.json        # npm workspace root: shared, desktop, mobile
├── locales/            # UI dictionaries, one embedded JSON file per language, served via POST /api/locale
├── shared/             # code and assets common to the desktop and mobile UIs
│   ├── src/            # application.ts, registry.ts, http.ts, ws.ts, intl.ts, …
│   ├── img/            # images served at /img/ (embedded)
│   └── font/           # web fonts served at /font/ (embedded)
├── mobile/             # the mobile React app
└── desktop/            # the desktop React app
    ├── package.json
    ├── webpack.config.js
    ├── tsconfig.json
    ├── eslint.config.js
    └── src/
        ├── index.tsx           # ReactDOM root, mounts <App/>
        ├── App.tsx             # top-level state machine
        ├── components/         # one .tsx per screen / widget
        └── scss/               # Sass entry: application.scss + partials
```

## Build pipeline

The SPA is built with webpack and TypeScript (`ts-loader`). Sass is compiled
via `sass-loader` using the modern API. Lint runs via `eslint-webpack-plugin`
during the build, so a lint error fails the build.

```bash
cd wallet/appserver
npm ci                           # one-time / after lockfile changes
npm run build --workspace=desktop  # writes desktop/dist/bundle.js + dist/index.html
```

You need Go 1.26 or later and Node.js 20.19+ or 22.13+ (the versions CI tests).

The UI is an npm workspace with a single lockfile at `wallet/appserver`, so
install from there; `npm ci` run inside `desktop/` alone skips the shared
toolchain and the build fails with `webpack: command not found`.

A fresh checkout holds only a placeholder in `desktop/dist`, so Go builds and
tests of `wallet/appserver/...` compile without the bundle, but the resulting
binary serves no UI until you run `npm run build`. CI builds the bundle before
tests run; do the same locally to see the UI.

**If you are doing significant work on the UI**, you will want to run
`npm run watch` instead of `npm run build`, and pass the `--no-embed-site` flag to `caribou`.
The `watch` script will monitor the `src` directory and rebuild the web assets when changes are made.

## Getting Started

For significant UI work, it is highly recommended to run on **simnet**.
See the [simnet development guide](simnet-dev.md) for more information on how to test on simnet.
Run at least one or two simnet harnesses before starting your UI dev work.

You'll run two separate terminals (in addition to any simnet harnesses).

### Terminal 1 - Web Assets

```bash
cd wallet/appserver/desktop
npm run watch
```

### Terminal 2 - Caribou

```bash
cd wallet/cmd/caribou
go build && ./caribou --simnet --no-embed-site
```

To start with a fresh wallet, shut down `caribou`, delete the files in `~/.caribou/simnet`, and restart.

## App lifecycle

`src/index.tsx` mounts `<App/>` into `#root`. `App.tsx` is a small state
machine on `AppState`:

```text
app.boot() ──► AppState, with the language's dictionary installed
                ├── failed or timed out          → <BootFailure/>
                ├── user && !termsAccepted       → <TermsScreen/>
                ├── user                         → <MainFrame/>
                ├── inited && !user              → <UnlockForm/>
                ├── !inited && !termsAccepted    → <TermsScreen/>
                └── !inited                      → <InitWizard/>
```

`Loading` renders while `app.boot()` is in flight. `BootFailure` is shown in
fixed English, since a dictionary may be unavailable, and its Retry reloads
the page. After the terms are accepted, the wallet is unlocked or set up, `App`
refetches the state; if that request fails, `BootFailure` shows too.

`MainFrame` owns the persistent shell (sidebar + top bar + active page) and
delegates to one of the page components (`Portfolio`, `Trade`, `Settings`,
`Activity`). `Send`, `Receive`, and `Swap` are modals, rendered through
`Modals.tsx` and triggered with `app.setForm(...)`.

## The `app` singleton (`shared/src/application.ts`)

There is exactly one `Application` instance, imported as `app` everywhere. It
owns:

- **User & app state** — `app.user`, `app.inited`, `app.authed`,
  `app.commitHash`, `app.langs`, `app.lang`.
- **WebSocket** — set up in `start()`; routes `CoreNote`s into per-route
  receivers stored on `app.noteReceivers`.
- **Balance / fiat updaters** — components register themselves with
  `app.balanceUpdaters[assetID] = fn` and get re-rendered on `balance` /
  `fiatrateupdate` notes.
- **Loggers** — runtime-toggleable, surface on `window`:

  ```js
  window.enableLogger('mylogger', true)
  window.recordLogger('mylogger', true)   // start buffering
  window.dumpLogger('mylogger')           // returns the buffer
  ```

  Settings persist via `State.storeLocal`. Use `app.log('mylogger', ...)` from
  TypeScript.

- **Setform** — `app.setForm({...})` opens the global modal. Components
  register a receiver via `app.setForm = ...` (see `MainFrame.tsx`).

Components that need to react to lifecycle events do so via `useEffect`,
subscribing/unsubscribing on the `app.*Updaters` and `app.noteReceivers` maps.

## Talking to the backend

Use `postJSON` / `getJSON` from `shared/src/http.ts`. They always resolve — never
throw — and return an `Envelope`:

```ts
type Envelope = { ok: boolean; errMsg?: string; ...payload }

const res = await postJSON('/api/txfee', { addr, value, assetID, subtract })
if (!res.ok) {
  // res.errMsg is always a string here
  return showError(res.errMsg)
}
// res has the payload fields documented by the handler
```

## Internationalization

Strings live in **two** places:

1. **JSON dictionaries** under `wallet/appserver/locales/<lang>.json`, one flat
   object from key to text per language, embedded in the binary by
   `wallet/appserver/locales/locales.go` and served via `POST /api/locale`.
   English defines the keys; another language holds only the entries it
   translates. The SPA fetches its language at startup (`intl.loadLocale`)
   and keeps it in memory only.
2. **Inline `t(slug)` calls** in components and `shared/src/*.ts`. The slug
   is the key. Its value in `en-US.json` is the English text, or `""` when
   the text is the key itself, as for a key written as the English sentence;
   `t()` returns the key for an empty value.

### Adding a string

Every key either UI asks for has an entry in `en-US.json`, and every entry is
asked for by at least one UI. `shared/src/intlCoverage.test.ts` checks both,
so a new `t()` call fails the test suite until its entry exists, and an entry
left behind by a removed call fails it too.

1. **Choose the key.**
   - A **sentence key** is the English text itself, at most 40 Unicode code
     points (characters, not bytes). Its value in `en-US.json` is `""`.
   - A **short key** is lowercase ASCII words joined by underscores, matching
     `^[a-z][a-z0-9]*(_[a-z0-9]+)+$`. Its value is the English text and is
     never empty. Text over 40 code points needs one; shorter text may use
     one. English text that itself matches the pattern (a snake_case term)
     also needs a separate short key, because as a key it would read as a
     short key.
   - Short keys are named `<area>_<subject>[_<role>]`. The area is the screen
     or module (`swap`, `trade` for the gold buy and sell flows, `recover`,
     `receive`, `receiver`, `send`, `seed`, `trustline`, `balance_warning`,
     `bridge_custody`, `about_gold`, `activate`, `lock`, `restore_wallet`,
     `tx` for the transaction row and detail, `welcome` for the first step of
     mobile's setup), or `fee` for text shared by the send, swap and gold
     trade forms. The role, when there is one, follows the existing keys:
     `_desc` for text under a control, `_warning`, `_tip`, `_note`, `_hint`,
     `_intro`, `_disclosure`, `_label`, `_status`, `_confirm` for the text
     of a confirmation, a question or a checkbox. `gold_` is reserved for the
     gold strings `emittableSlugs` in `shared/src/goldTestUtils.ts` lists,
     which `shared/src/gold.test.ts` compares with the English `gold_`
     entries; a new `gold_` key goes on that list. Other gold flow strings use
     `trade_` and `about_gold_`.
   - When a short key's English text changes, the key keeps its name if the
     meaning is the same and takes a new name if the meaning changes, so a
     stale translation falls back to English instead of showing the old
     meaning. For each short key a language translates,
     `wallet/appserver/locales/<lang>.source.json` records the English text
     that language's translation was made from, and the tests fail for that
     language until a changed text is given a new key name, recorded there
     once its translation has been checked against it, or removed with its
     translation from both of that language's files, so the string shows
     English until it is translated again.
2. **Call the helper with a literal key.** Import `t`, `tvar` or `tplural`
   from `@caribou/shared/intl` in desktop and mobile, and from `./intl` inside
   `shared/src`, where the alias does not resolve. The key is a string
   literal, or a conditional whose arms are literals; the coverage test finds
   keys this way and fails on any other first argument, and on a helper
   assigned or passed as a value. Apart from the helpers' own forwarding
   calls inside `intl.ts`, the one exception is the gold template families in
   `shared/src/gold.ts` that `goldFamilies` in `shared/src/goldTestUtils.ts`
   registers, matched by their exact template.
   - `tvar('Activate {{ name }}', { name: 'Bitcoin' })` shows
     `Activate Bitcoin`. The key is a sentence key, so its entry is
     `"Activate {{ name }}": ""`. Placeholders are written `{{ name }}`, one
     space on each side, and the names passed must be exactly the text's
     placeholders.
   - `tplural('slug', n, args, fractionDigits)` shows `slug_one` for a count
     of exactly 1 shown without decimals and `slug_other` for any other
     count, in every language, falling back to `slug_other` for a slug with
     no `_one` form. The choice follows `n` rounded to `fractionDigits`
     decimals (default 0), not the text passed in `args`:
     `tplural('x', 1, { n: '1.0' })` picks `x_one`, and 1.2 at the default
     precision picks as 1. Pass the number rounded as it is shown and the
     number of decimals actually shown, as `formatArea` in
     `shared/src/gold.ts` does with its rounded figure:
     `tplural('gold_area_acre', n.value, { n: n.text }, n.decimals)`.
     English rules apply in every language because the server sends a
     language only the keys English has, and English has only `_one` and
     `_other` forms. The translation worksheet lists each English key on its
     own, so a language translates exactly those two forms, chosen by English
     rules. Where a language cannot be right with them (Polish uses one form
     for 2 to 4 and another for 5 to 21; Arabic has its own forms for 0, 2, 3
     to 10 and 11 to 99), its plural rows are deferred: they stay
     untranslated and those strings show English until per-language plural
     forms are supported (see below for the worksheet). Portuguese is not
     deferred: it takes the singular at 0 and for fractions below 2, where
     English rules give the plural. The plural at 0 is common Brazilian
     usage, and the plural for fractions below 2 ("1.5 onças-troy" where
     careful writing has "1.5 onça-troy") is accepted. Texts shown only for
     counts above one, such as `activate_available_networks` and `{{ n }}
     networks`, are right in English but need wording that suits every
     count above one in a language with several forms there (Arabic at 2, 3
     to 10, 11 to 99 and 100), or the same deferral. The coverage test
     counts a call as asking for `slug_one` and `slug_other`, each a short key
     with text. The names passed must equal the union of the placeholders
     across the forms, and a form may use fewer:
     `gold_trade_minutes_one` is `about a minute` and
     `gold_trade_minutes_other` is `about {{ n }} minutes`.
3. **Add the entry** to `wallet/appserver/locales/en-US.json`. The file is
   kept in canonical form (keys sorted, two-space indent);
   `go test ./wallet/appserver/locales -update` rewrites it in that form.
   Another language's file holds only the keys it translates, each with a
   non-empty value using the same placeholder names as the English text.
   A language may lack a key: the string then shows English, and the
   translations report lists the key until it is translated, which
   `docs/release-checklist.md` requires before a release. The languages that
   still hold only the entries converted from the old Go maps are listed in
   `baselinePairs` in `wallet/appserver/locales/locales_test.go`, and a new
   or changed translation in one of them fails `TestOtherLanguages` until
   that literal and the pair count are updated with it.
4. **Run the tests.** `npx vitest run shared/src/intlCoverage.test.ts` (from
   `wallet/appserver`) checks the keys against the calls and the
   placeholders against the arguments.
   `go test ./wallet/appserver/locales` checks the entries:
   - each key is a sentence key with `""` or a short key with text, and a
     sentence key is at most 40 code points;
   - every placeholder is written `{{ name }}`;
   - English text is not written in capitals: a text with no lowercase letter
     and two or more capitals fails unless `allCaps` in `locales_test.go`
     lists it. Capitals for emphasis come from CSS
     (`text-transform: uppercase`), which translations then follow;
   - two entries outside `gold_` whose texts differ only by case, by the
     separators `—`, `:`, `·`, `(` and `)`, by the marks `.`, `!`, `?`, `,`
     and `…`, or by spacing (inside placeholders too) are one message and fail
     as twins, unless `distinctTwins` in `locales_test.go` lists exactly that
     group of texts with the reason they differ. Other punctuation, such as an
     ASCII hyphen, keeps texts apart.

The server answers `/api/locale` with every English key, overlaid with the
language's own entries, so a key a language has not translated shows English.
With `window.recordMissingTranslations(true)` set in the browser console, each
key absent even from that merged dictionary, which means a key with no English
entry, is logged once, and `window.dumpMissingTranslations()` downloads those
keys as a JSON array. The keys each language has yet to translate come from
`go run ./wallet/cmd/translationsreport`, run from the repository root: it
writes one worksheet per language into `worksheets/`, and `-format` checks a
filled worksheet and prints its entries. `-format` rejects a row with an
empty translation and then prints nothing, so a language's deferred plural
rows (the rows whose `id` ends in `_one` or `_other`) are removed from the
copy of the worksheet passed to it, together with
`activate_available_networks` and `{{ n }} networks` when those are deferred
too; those entries stay absent from the language's file, and the next
worksheet lists them again. A rerun overwrites
the worksheets of the same names, so filled worksheets belong elsewhere
first.

The dictionaries are embedded, so `caribou` must be rebuilt and restarted after
an entry under `wallet/appserver/locales` changes before the entry is returned
via `/api/locale`.

## Styling

Sass with custom partials. The entry point is `scss/application.scss`, which
imports the rest:

- `vars.scss` — colors, spacing, breakpoints. **Add new design tokens here**
  rather than hard-coding in components.
- `mixins.scss` — reusable Sass mixins (pulled in via `base.scss`, not
  `application.scss` directly).
- `base.scss` — element-level resets and defaults.
- `typography.scss` — font stacks, sizes, headings.
- `components.scss` — component classes (the bulk of styles).
- `utilities.scss` — atomic helpers (`d-flex`, `mt-2`, etc., bootstrap-like).
- `icons.scss`, `animations.scss` — what they say.

There is no CSS-in-JS. Style components by giving them semantic class names
and adding rules in `components.scss`. The convention is BEM-lite: a
component owns a block class (e.g. `.portfolio`) and nests its element/state
classes under it.

## Adding a new screen or component

1. Create `src/components/Foo.tsx`. Default-export a function component.
2. If it's a page, register a route in `MainFrame.tsx` (or wherever the active
   page is resolved from `app.pageData.pageRoot`).
3. If it needs new types, add them to `shared/src/registry.ts` — keep types in one
   place so the rest of the codebase can import without circulars.
4. If it needs a new API endpoint, add the handler in `wallet/appserver/api.go`
   and register the route in the `mux.Route("/api", ...)` block in
   `appserver.go`.
5. Add CSS in `scss/components.scss`.
6. Add user-facing strings to `wallet/appserver/locales/en-US.json` and call
   them via `t(...)` or `tvar(...)`.
7. Remember to rebuild web assets (`npm run watch` or `npm run build`).

## Lint and pre-push hygiene

```bash
cd wallet/appserver/desktop
npm run lint    # tsc + eslint
```

The lint config extends `standard`, `@typescript-eslint/recommended`, and
`plugin:react/recommended`, with a small set of overrides in `eslint.config.js`.
`no-explicit-any` is off (intentionally — there's a lot of `any` in the core
note plumbing), but write narrow types where you reasonably can.

Webpack's `ESLintPlugin` runs lint at build time and emits errors as build
errors, so `npm run build` is the strict gate.

On the Go side, follow the repo-wide rule: `gofmt` and `golangci-lint -c
./.golangci.yml run` must pass before pushing anything that touches `.go`
files, including the appserver and locale files.

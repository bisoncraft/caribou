// Test support for intlCoverage.test.ts: a scanner that finds every call to
// the translation helpers the desktop and mobile UIs can reach. No app module
// imports this file, so it is not part of either bundle.
//
// The scanner builds one TypeScript program from the UIs' entry points and
// resolves each callee with the type checker, so a call counts when its callee
// is t, tvar or tplural declared in intl.ts, whatever name or namespace it is
// reached through, and a local function that happens to be named t does not.
// Only modules inside the UI packages are resolved: the helpers are declared
// there, and leaving out react and the other dependencies keeps the program
// small.
//
// What the scanner cannot follow, it rejects, naming the site: a namespace of
// a module that exports a helper used other than before a dot, a runtime
// import of a local JavaScript module or of a local declaration file,
// require() of a local path, and a dynamic import of a module that exports a
// helper.
//
// Known limits: a require() with a computed path is not seen (eslint rejects
// it); an ordinary import used only as a type is followed, though the
// compiled code drops it; and a gold family matches the template's source
// text, so it cannot prove that an interpolated variable of the same name
// has the same values.
//
// Paths are compared and reported with forward slashes, as TypeScript gives
// them on every platform; sites and reachable files are relative to the root.
import fs from 'fs'
import path from 'path'
import ts from 'typescript'
import { GoldFamily } from './goldTestUtils'

export type Helper = 't' | 'tvar' | 'tplural'

// HelperCall is one call to a translation helper outside intl.ts.
export interface HelperCall {
  fn: Helper
  // site is the call's file, relative to the scan root, and line.
  site: string
  file: string
  // func is the name of the function the call is directly in: a function or
  // method, or a function assigned to a variable. It is '' at module level and
  // inside an anonymous function.
  func: string
  // keys are the dictionary keys the call can request: each arm of a
  // conditional, a tplural key's _one and _other forms, or a gold family's
  // keys.
  keys: string[]
  // groups are the keys whose placeholders must agree with the arguments,
  // one group per key the call passes: a tplural key's forms are completed
  // from the dictionary by checkPlaceholders.
  groups: Array<{ key: string, forms: string[] }>
  // family is set when the key is a gold family's template.
  family?: GoldFamily
  // supplied are the placeholder names the arguments object provides, or
  // null when the call passes none.
  supplied: string[] | null
}

export interface ScanResult {
  calls: HelperCall[]
  // reachable maps each UI to the files its entry point reaches, relative to
  // the root.
  reachable: Record<string, Set<string>>
  // errors are calls and uses the rules reject, each naming its site.
  errors: string[]
}

export interface ScanOptions {
  // root is the directory sites are reported relative to.
  root: string
  // entries maps a UI's name to its entry point.
  entries: Record<string, string>
  // intl is the file that declares t, tvar and tplural.
  intl: string
  // families are the gold template keys, allowed only in familyFile.
  families: GoldFamily[]
  familyFile: string
  compilerOptions: ts.CompilerOptions
  // files, when set, replaces the file system for paths under root, for the
  // scanner's own fixtures.
  files?: Record<string, string>
}

// uiCompilerOptions are the desktop and mobile tsconfig options that affect
// parsing and module resolution. Both map @caribou/shared to shared/src.
export function uiCompilerOptions (root: string): ts.CompilerOptions {
  return {
    noEmit: true,
    noLib: true,
    types: [],
    jsx: ts.JsxEmit.ReactJSX,
    target: ts.ScriptTarget.ES2020,
    module: ts.ModuleKind.ES2015,
    moduleResolution: ts.ModuleResolutionKind.Node10,
    allowSyntheticDefaultImports: true,
    esModuleInterop: true,
    baseUrl: path.join(root, 'desktop'),
    paths: {
      '@caribou/shared': ['../shared/src/index.ts'],
      '@caribou/shared/*': ['../shared/src/*']
    }
  }
}

const pluralForms = ['zero', 'one', 'two', 'few', 'many', 'other']

// slash returns a path with forward slashes.
const slash = (p: string) => p.replace(/\\/g, '/')

const jsExtensions = ['.js', '.jsx', '.mjs', '.cjs']

export function scan (opts: ScanOptions): ScanResult {
  const root = slash(opts.root)
  const intlPath = slash(opts.intl)
  const familyFile = slash(opts.familyFile)
  const rel = (f: string) => path.posix.relative(root, slash(f))
  const options = { ...opts.compilerOptions }
  if (options.baseUrl) options.baseUrl = slash(options.baseUrl)
  const host = ts.createCompilerHost(options, true)
  const virtual = opts.files
  if (virtual) {
    const read = (f: string) => virtual[rel(f)]
    host.fileExists = f => read(f) !== undefined
    host.readFile = f => read(f)
    host.getSourceFile = (f, lang) => {
      const text = read(f)
      return text === undefined ? undefined : ts.createSourceFile(f, text, lang, true)
    }
    host.directoryExists = () => true
    host.realpath = f => f
  }
  const local = (f: string) => {
    f = slash(f)
    return !f.includes('/node_modules/') && f.startsWith(root + '/')
  }
  const declaration = (f: string) => /\.d\.[mc]?ts$/.test(f)
  const inside = (f: string) => local(f) && !declaration(f)
  // unmodeled records the imports that resolve to a local JavaScript module
  // or to a local declaration file, which the program leaves out, by
  // importing file and specifier. Webpack loads the JavaScript module a
  // declaration file describes.
  const unmodeled = new Map<string, string>()
  const edge = (file: string, spec: string) => `${slash(file)}\0${spec}`
  host.resolveModuleNameLiterals = (literals, containingFile, _redirect, options) => literals.map(lit => {
    const r = ts.resolveModuleName(lit.text, containingFile, { ...options, allowJs: true }, host).resolvedModule
    if (!r || !local(r.resolvedFileName)) return { resolvedModule: undefined }
    const file = rel(r.resolvedFileName)
    if (declaration(r.resolvedFileName)) {
      unmodeled.set(edge(containingFile, lit.text), `${file}, a declaration file; the scan cannot read the module it declares`)
      return { resolvedModule: undefined }
    }
    if (jsExtensions.includes(r.extension)) {
      unmodeled.set(edge(containingFile, lit.text), `${file}, a JavaScript module the scan does not read`)
      return { resolvedModule: undefined }
    }
    return { resolvedModule: r }
  })

  const entries = Object.values(opts.entries).map(slash)
  const program = ts.createProgram(entries, options, host)
  const checker = program.getTypeChecker()
  const errors: string[] = []
  const siteOf = (sf: ts.SourceFile, n: ts.Node) => `${rel(sf.fileName)}:${sf.getLineAndCharacterOfPosition(n.getStart(sf)).line + 1}`

  // The helpers' declarations, by name.
  const intlFile = program.getSourceFile(intlPath)
  if (!intlFile) throw new Error(`${opts.intl} is not reachable from the entry points`)
  const helpers = new Map<ts.Node, Helper>()
  const helperDecls = new Map<Helper, ts.FunctionDeclaration>()
  for (const st of intlFile.statements) {
    if (!ts.isFunctionDeclaration(st) || !st.name) continue
    const name = st.name.text
    if (name === 't' || name === 'tvar' || name === 'tplural') {
      helpers.set(st, name)
      helperDecls.set(name, st)
    }
  }
  if (helpers.size !== 3) throw new Error(`found ${helpers.size} of t, tvar and tplural in ${opts.intl}`)

  const helperOf = (sym: ts.Symbol | undefined): Helper | null => {
    if (!sym) return null
    if (sym.flags & ts.SymbolFlags.Alias) sym = checker.getAliasedSymbol(sym)
    for (const d of sym.declarations ?? []) {
      const h = helpers.get(d)
      if (h) return h
    }
    return null
  }

  // helperModule reports whether a symbol names a module, directly or through
  // a namespace import, whose exports include a helper.
  const helperModules = new Map<ts.Symbol, boolean>()
  const helperModule = (sym: ts.Symbol | undefined): boolean => {
    if (sym && sym.flags & ts.SymbolFlags.Alias) sym = checker.getAliasedSymbol(sym)
    if (!sym || !(sym.flags & ts.SymbolFlags.ValueModule)) return false
    let exports = helperModules.get(sym)
    if (exports === undefined) {
      exports = checker.getExportsOfModule(sym).some(x => helperOf(x) !== null)
      helperModules.set(sym, exports)
    }
    return exports
  }
  const exportsHelper = (e: ts.Expression) => helperModule(checker.getSymbolAtLocation(e))

  // typeOnly reports whether every binding an import or export names is
  // type-only, so the compiled code keeps no runtime edge.
  const typeOnly = (b: ts.NamedImportBindings | ts.NamedExportBindings | undefined) =>
    !!b && (ts.isNamedImports(b) || ts.isNamedExports(b)) && b.elements.length > 0 && b.elements.every(x => x.isTypeOnly)

  // Files each entry point reaches through value imports and re-exports.
  const reachable: Record<string, Set<string>> = {}
  const edgeErrors = new Set<string>()
  for (const [ui, entry] of Object.entries(opts.entries)) {
    const seen = new Set<string>()
    const walk = (sf: ts.SourceFile) => {
      if (seen.has(sf.fileName)) return
      seen.add(sf.fileName)
      const follow = (spec: ts.Expression) => {
        if (ts.isStringLiteralLike(spec)) {
          const target = unmodeled.get(edge(sf.fileName, spec.text))
          if (target) edgeErrors.add(`${siteOf(sf, spec)}: imports ${target}`)
        }
        const target = checker.getSymbolAtLocation(spec)?.valueDeclaration
        if (target && ts.isSourceFile(target) && inside(target.fileName)) walk(target)
      }
      const visit = (n: ts.Node) => {
        if (ts.isImportDeclaration(n)) {
          const c = n.importClause
          if (!c?.isTypeOnly && !(c && !c.name && typeOnly(c.namedBindings))) follow(n.moduleSpecifier)
        } else if (ts.isExportDeclaration(n) && n.moduleSpecifier) {
          if (!n.isTypeOnly && !typeOnly(n.exportClause)) follow(n.moduleSpecifier)
        } else if (ts.isCallExpression(n) && n.expression.kind === ts.SyntaxKind.ImportKeyword && n.arguments[0]) {
          if (exportsHelper(n.arguments[0])) {
            edgeErrors.add(`${siteOf(sf, n)}: import() of a module that exports a translation helper; the scan cannot follow calls through it`)
          }
          follow(n.arguments[0])
        } else if (ts.isCallExpression(n) && ts.isIdentifier(n.expression) && n.expression.text === 'require') {
          const arg = n.arguments[0]
          if (arg && ts.isStringLiteralLike(arg) && (arg.text.startsWith('.') || arg.text.startsWith('@caribou/'))) {
            edgeErrors.add(`${siteOf(sf, n)}: require('${arg.text}') of a local module; the scan follows only imports`)
          }
        }
        ts.forEachChild(n, visit)
      }
      visit(sf)
    }
    const sf = program.getSourceFile(slash(entry))
    if (!sf) throw new Error(`entry point ${entry} not found`)
    walk(sf)
    reachable[ui] = new Set(Array.from(seen).map(rel))
  }
  errors.push(...Array.from(edgeErrors))

  const files = new Set<string>()
  for (const set of Object.values(reachable)) set.forEach(f => files.add(f))

  // forwards counts the one t() call inside each of tvar and tplural that
  // forwards the caller's key, which is not a call of its own.
  const forwards: Record<string, number> = { tvar: 0, tplural: 0 }
  const forwarding = (n: ts.Node): string | null => {
    for (let p = n.parent; p; p = p.parent) {
      if (p === helperDecls.get('tvar')) return 'tvar'
      if (p === helperDecls.get('tplural')) return 'tplural'
    }
    return null
  }

  const calls: HelperCall[] = []
  for (const file of Array.from(files).sort()) {
    const sf = program.getSourceFile(path.posix.join(root, file))!
    const inIntl = sf === intlFile

    const visit = (n: ts.Node) => {
      if (ts.isIdentifier(n)) checkUse(n)
      if (ts.isCallExpression(n)) {
        const callee = ts.isPropertyAccessExpression(n.expression) ? n.expression.name : n.expression
        const fn = helperOf(checker.getSymbolAtLocation(callee))
        const fwd = inIntl && fn === 't' ? forwarding(n) : null
        if (fwd) forwards[fwd]++
        else if (fn) addCall(fn, n)
      }
      ts.forEachChild(n, visit)
    }

    // checkUse fails any reference to a helper other than a call, an import
    // or an export: a helper stored, passed or assigned would translate keys
    // the scanner cannot see. A namespace of a module that exports a helper
    // may appear only before a dot, where the member is resolved as a helper
    // or not; stored, passed, destructured or indexed, its helpers escape.
    const checkUse = (id: ts.Identifier) => {
      const p = id.parent
      let sym = checker.getSymbolAtLocation(id)
      if (ts.isShorthandPropertyAssignment(p)) sym = checker.getShorthandAssignmentValueSymbol(p)
      if (helperModule(sym)) {
        if (ts.isNamespaceImport(p) || ts.isNamespaceExport(p) || ts.isImportSpecifier(p) || ts.isExportSpecifier(p)) return
        if (ts.isPropertyAccessExpression(p) && p.expression === id) return
        if ((ts.isQualifiedName(p) && p.left === id) || ts.isTypeQueryNode(p)) return
        errors.push(`${siteOf(sf, id)}: ${id.text} is a namespace of a module that exports a translation helper; use it only as ${id.text}.helper(...)`)
        return
      }
      if (!helperOf(sym)) return
      if (ts.isImportSpecifier(p) || ts.isImportClause(p) || ts.isNamespaceImport(p) || ts.isExportSpecifier(p)) return
      if (ts.isFunctionDeclaration(p) && p.name === id) return
      // A type query (typeof t, typeof ns.tvar) is not a runtime use.
      let q: ts.Node = p
      while (ts.isQualifiedName(q)) q = q.parent
      if (ts.isTypeQueryNode(q)) return
      if (ts.isCallExpression(p) && p.expression === id) return
      if (ts.isPropertyAccessExpression(p) && p.name === id && ts.isCallExpression(p.parent) && p.parent.expression === p) return
      errors.push(`${siteOf(sf, id)}: ${id.text} is used as a value; call it with a literal key instead`)
    }

    const addCall = (fn: Helper, call: ts.CallExpression) => {
      const site = siteOf(sf, call)
      const arg = call.arguments[0]
      if (!arg) {
        errors.push(`${site}: ${fn} called without a key`)
        return
      }
      const c: HelperCall = { fn, site, file, func: enclosingName(call), keys: [], groups: [], supplied: null }
      const literals = literalKeys(arg)
      if (literals) {
        for (const key of literals) {
          const forms = fn === 'tplural' ? [`${key}_one`, `${key}_other`] : [key]
          c.keys.push(...forms)
          c.groups.push({ key, forms: fn === 'tplural' ? [] : [key] })
        }
      } else if (ts.isTemplateExpression(arg) && sf.fileName === familyFile) {
        const pattern = arg.getText(sf)
        const family = opts.families.find(f => f.fn === fn && f.pattern === pattern)
        if (!family) {
          errors.push(`${site}: ${fn}(${pattern}) matches no gold family`)
          return
        }
        c.family = family
        c.keys.push(...family.keys)
        const byBase = new Map<string, string[]>()
        for (const k of family.keys) {
          const base = fn === 'tplural' ? k.replace(new RegExp(`_(${pluralForms.join('|')})$`), '') : k
          byBase.set(base, [...(byBase.get(base) ?? []), k])
        }
        byBase.forEach((forms, key) => c.groups.push({ key, forms }))
      } else {
        errors.push(`${site}: ${fn} key ${arg.getText(sf)} is not a literal`)
        return
      }
      if (fn !== 't') {
        const argsExpr = call.arguments[fn === 'tvar' ? 1 : 2]
        if (argsExpr) {
          const names = argumentNames(argsExpr)
          if (!names) {
            errors.push(`${site}: ${fn} arguments ${argsExpr.getText(sf)} are not an object literal or a module-level const naming one`)
            return
          }
          c.supplied = names
        }
      }
      calls.push(c)
    }

    visit(sf)
  }
  for (const [fn, n] of Object.entries(forwards)) {
    if (n !== 1) errors.push(`${rel(intlFile.fileName)}: ${fn} forwards to t ${n} times; the scan expects exactly one`)
  }

  // enclosingName names the function a node is directly in, stopping at the
  // first function boundary: '' for an anonymous function or module level.
  function enclosingName (n: ts.Node): string {
    for (let p = n.parent; p; p = p.parent) {
      if (!ts.isFunctionLike(p)) continue
      if ((ts.isFunctionDeclaration(p) || ts.isMethodDeclaration(p)) && p.name && ts.isIdentifier(p.name)) return p.name.text
      if ((ts.isArrowFunction(p) || ts.isFunctionExpression(p)) && ts.isVariableDeclaration(p.parent) && ts.isIdentifier(p.parent.name)) return p.parent.name.text
      return ''
    }
    return ''
  }

  // literalKeys returns the keys a key expression can be: a string literal,
  // or a conditional whose arms are literals.
  function literalKeys (e: ts.Expression): string[] | null {
    if (ts.isStringLiteral(e) || ts.isNoSubstitutionTemplateLiteral(e)) return [e.text]
    if (ts.isParenthesizedExpression(e)) return literalKeys(e.expression)
    if (ts.isConditionalExpression(e)) {
      const a = literalKeys(e.whenTrue)
      const b = literalKeys(e.whenFalse)
      return a && b ? [...a, ...b] : null
    }
    return null
  }

  // argumentNames returns the property names of an arguments object: an
  // object literal, or a module-level const initialized with one.
  function argumentNames (e: ts.Expression): string[] | null {
    while (ts.isParenthesizedExpression(e) || ts.isAsExpression(e) || ts.isSatisfiesExpression(e)) e = e.expression
    if (ts.isObjectLiteralExpression(e)) {
      const names: string[] = []
      for (const p of e.properties) {
        if (ts.isShorthandPropertyAssignment(p)) names.push(p.name.text)
        else if (ts.isPropertyAssignment(p) && (ts.isIdentifier(p.name) || ts.isStringLiteral(p.name))) names.push(p.name.text)
        else return null
      }
      return names
    }
    if (ts.isIdentifier(e)) {
      let sym = checker.getSymbolAtLocation(e)
      if (sym && sym.flags & ts.SymbolFlags.Alias) sym = checker.getAliasedSymbol(sym)
      const decl = sym?.valueDeclaration
      if (!decl || !ts.isVariableDeclaration(decl) || !decl.initializer) return null
      const list = decl.parent
      if (!ts.isVariableDeclarationList(list) || !(list.flags & ts.NodeFlags.Const)) return null
      if (!ts.isVariableStatement(list.parent) || !ts.isSourceFile(list.parent.parent)) return null
      return argumentNames(decl.initializer)
    }
    return null
  }

  return { calls, reachable, errors }
}

// placeholderNames returns the distinct placeholder names in a text, as the
// client's template parser reads them.
export function placeholderNames (text: string): string[] {
  const names = new Set<string>()
  const re = /\{\{\s?([^{}\s]*)\s?\}\}/g
  let m: RegExpExecArray | null
  while ((m = re.exec(text)) !== null) names.add(m[1])
  return Array.from(names).sort()
}

// PlaceholderExemption is the one t() call that splits a template on
// purpose, named by file, enclosing function and key.
export interface PlaceholderExemption { file: string, func: string, key: string }

// shortKey matches a short key: its text is in the dictionary, never the key
// itself. A missing sentence key renders as its own text.
const shortKey = /^[a-z][a-z0-9]*(_[a-z0-9]+)+$/

const own = (o: Record<string, string>, k: string) => Object.prototype.hasOwnProperty.call(o, k)

// checkPlaceholders compares each call's arguments with the placeholders of
// the English text it can show: the key's text for t and tvar, every English
// form for tplural. A sentence key without an English entry shows as itself,
// so it is its own template; a short key without one is checked once it has
// one. The names a tvar or tplural call supplies must equal the union across
// the forms; a call may omit the arguments only when there are none. A t()
// call on a text with placeholders fails unless it is an exemption, and each
// exemption must match exactly one call.
export function checkPlaceholders (calls: HelperCall[], english: Record<string, string>, exempt: PlaceholderExemption[]): string[] {
  const text = (k: string) => (own(english, k) && english[k]) || k
  const errors: string[] = []
  const exemptOf = (c: HelperCall, key: string) => exempt.find(e => e.file === c.file && e.func === c.func && e.key === key)
  for (const e of exempt) {
    const n = calls.filter(c => c.fn === 't' && c.file === e.file && c.func === e.func && c.keys.includes(e.key)).length
    if (n !== 1) errors.push(`exemption ${e.file} ${e.func} '${e.key}' matches ${n} calls, not one`)
  }
  for (const c of calls) {
    for (const g of c.groups) {
      let forms: string[]
      if (c.fn === 'tplural' && !c.family) {
        forms = pluralForms.map(f => `${g.key}_${f}`).filter(k => own(english, k))
        if (forms.length === 0 && !shortKey.test(g.key)) forms = [g.key]
      } else {
        forms = g.forms.filter(k => own(english, k) || !shortKey.test(k))
      }
      if (forms.length === 0) continue
      const want = Array.from(new Set(forms.flatMap(k => placeholderNames(text(k))))).sort()
      if (c.fn === 't') {
        if (want.length > 0 && !exemptOf(c, g.key)) {
          errors.push(`${c.site}: t('${g.key}') has placeholders ${want.join(', ')}; use tvar`)
        }
        continue
      }
      const got = Array.from(new Set(c.supplied ?? [])).sort()
      if (c.supplied === null && want.length === 0) continue
      if (got.length !== want.length || got.some((x, i) => x !== want[i])) {
        errors.push(`${c.site}: ${c.fn}('${g.key}') supplies {${got.join(', ')}}, its English text uses {${want.join(', ')}}`)
      }
    }
  }
  return errors
}

// readEnglish reads the English dictionary the server embeds, into an object
// without a prototype, so that only its own keys are present.
export function readEnglish (root: string): Record<string, string> {
  return Object.assign(Object.create(null), JSON.parse(fs.readFileSync(path.join(root, 'locales', 'en-US.json'), 'utf8')))
}

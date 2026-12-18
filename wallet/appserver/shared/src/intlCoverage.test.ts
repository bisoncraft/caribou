import { beforeAll, describe, expect, it } from 'vitest'
import path from 'path'
import { goldFamilies } from './goldTestUtils'
import { PlaceholderExemption, ScanResult, checkPlaceholders, readEnglish, scan, uiCompilerOptions } from './intlScanTestUtils'

// The coverage test checks that every key either UI can ask for has an English
// entry, that every English entry is asked for, and that each call's
// arguments fill exactly the placeholders of the text it shows. See
// intlScanTestUtils.ts for how calls are found.

const root = path.resolve(__dirname, '../..')

// KNOWN_MISSING are the keys the UIs ask for that have no English entry yet.
// The missing set must equal this list exactly, so an entry added to the
// dictionary must be removed from it, and a new key without an entry fails.
const KNOWN_MISSING = [
  '1 asset',
  '1 hour',
  'A fee estimate is required.',
  'ASSETS',
  'About',
  'Acceleration',
  'Actions',
  'Activate',
  'Activate Network',
  'Activate Now',
  'Activate an asset first to receive funds.',
  'Activate an asset to get started.',
  'Activate on {{ n }} networks',
  'Activate the {{ name }} network to create its wallet?',
  'Activate {{ name }}',
  'Activating',
  'Activating...',
  'Activation for this asset is not yet supported.',
  'Activation for this network is not yet supported.',
  'Active',
  'Activity',
  'Add assets',
  'Address copied',
  'Amount',
  'Amount exceeds available balance.',
  'Amount in {{ ticker }}',
  'Amount to buy',
  'Amount to sell',
  'Anyone with these words controls this wallet\'s funds, on any device. Never photograph them or type them into another app.',
  'Applies across the app, including the unlock screen.',
  'Approve Token',
  'Ask for biometrics or the device passcode on return.',
  'Assets',
  'Available',
  'Available to activate',
  'Available:',
  'Awaiting deposit',
  'BALANCE',
  'Balance',
  'Balance after',
  'Balance on {{ network }}',
  'Balance: {{ amt }}',
  'Block height',
  'Bridge Completion',
  'Bridge Initiation',
  'Buy',
  'Buy (estimated)',
  'Buy which asset?',
  'Caribou is self-custodial. Only you hold the keys.',
  'Change asset',
  'Change asset to buy',
  'Change asset to sell',
  'Choose asset',
  'Choose network',
  'Choose the network to receive on.',
  'Choose the network to send from.',
  'Clears keys from memory. Unlocking then needs biometrics or your password.',
  'Click to edit',
  'Click to view the transaction.',
  'Completed',
  'Confirm new password',
  'Confirm password',
  'Confirm your seed',
  'Confirmed',
  'Copied',
  'Copy',
  'Copy Address',
  'Copy deposit address',
  'Copy receiving address',
  'Copy transaction ID',
  'Cost of a standard send',
  'Could not estimate the network fee.',
  'Could not estimate the network fee. You may need {{ ticker }} for gas.',
  'Create a new wallet',
  'Creating wallet...',
  'Cross-chain swap',
  'Cross-chain swaps are unavailable.',
  'Cross-chain swaps by NEAR Intents',
  'Current password',
  'Custody',
  'Custody and trust details',
  'Date',
  'Delivered',
  'Deploy Contract',
  'Deposit',
  'Deposit address',
  'Deposit detected',
  'Deposit failed',
  'Deposit refunded: {{ reason }}',
  'Deposit sent',
  'Deposit tx',
  'Deposits are screened for sanctions compliance and may rarely be delayed or refused. If a swap cannot complete, funds are returned automatically. All refund and destination addresses are derived from the wallet seed, so funds at rest are never in third-party custody.',
  'Destination tag',
  'Destination tag is too large.',
  'Download',
  'Edit',
  'Enter a valid address.',
  'Enter an amount greater than zero.',
  'Enter your recovery seed words in order, separated by spaces.',
  'Estimated time from deposit to delivery.',
  'Estimating network fee...',
  'Every send and swap will require your password.',
  'Every supported asset is active.',
  'Evict keys after',
  'Expired',
  'FEES',
  'Failed',
  'Failed to activate',
  'Failed to activate asset',
  'Failed to activate network',
  'Failed to fetch address',
  'Failed to load.',
  'Failed to recover swaps.',
  'Failed — no funds moved, network fee spent',
  'Failed: no funds moved, network fee spent',
  'Fee paid to the swap service, included in the quoted output.',
  'Fees',
  'Fetching quote...',
  'Filter',
  'Finish setup',
  'From',
  'Hide',
  'Hide password',
  'Hide words',
  'I have written down all {{ n }} words in order.',
  'If funds left the origin wallet and no refund arrives, contact support with the deposit address below.',
  'If swap history was lost — for example after restoring the wallet from your seed — Caribou can attempt to rebuild it.',
  'If swap history was lost, for example after restoring the wallet from a seed, Caribou can try to rebuild it.',
  'If the swap has not completed by the deadline, the deposit is refunded automatically.',
  'Immediately',
  'In progress',
  'It unlocks Caribou on this device and approves sends. It cannot be recovered, but your seed can always restore the wallet.',
  'Last update',
  'Loading...',
  'Lock after',
  'Locked',
  'Max',
  'Max slippage',
  'Maximum sent',
  'Minimum received',
  'Mix',
  'Most of these addresses are ordinary payment recipients, not swap deposits, and the service can associate them with one another and with the request origin.',
  'NATIVE ASSET',
  'NETWORK BALANCES',
  'NETWORK STATUS',
  'Network',
  'Network balances',
  'Network fee rate',
  'Network status',
  'Network type',
  'Network:',
  'Networks are the blockchains that settle your assets. Activate a network to create its wallet.',
  'New password',
  'No active network for this asset. Activate one first.',
  'No additional swap records were found.',
  'No assets yet',
  'No funds available to send.',
  'No swap route is available for {{ ticker }}.',
  'No wallet definition available',
  'No {{ ticker }} balance on {{ network }}.',
  'Not enough {{ ticker }}',
  'Not enough {{ ticker }} to cover the network fee.',
  'Not enough {{ ticker }} to cover this swap and its network fee.',
  'One or more words do not match your seed. Check your backup.',
  'PORTFOLIO %',
  'PRICE',
  'Part of a cross-chain swap',
  'Part of a cross-chain swap — click for details',
  'Partial deposit',
  'Password required.',
  'Passwords do not match',
  'Passwords match',
  'Paste',
  'Payout',
  'Peers',
  'Pick the right word for each position to show the backup is complete.',
  'Primary',
  'Privacy Policy',
  'Progress',
  'Projected fee for the deposit transaction, paid from the wallet in addition to the amount sold.',
  'Quote refreshes automatically.',
  'Quote refreshes in {{ n }} s',
  'RECEIVE',
  'Rate',
  'Receive {{ ticker }}',
  'Received tx',
  'Receiving address',
  'Recent',
  'Recipient',
  'Recipient address',
  'Recipient gets',
  'Recover swaps',
  'Recovered {{ n }} swap record(s).',
  'Recovering...',
  'Recovery seed',
  'Recovery sends the recipient addresses of recent outgoing transactions (up to 25 per wallet, across all connected wallets) to the swap service, 1click.chaindefuser.com, asking whether each was a swap deposit address.',
  'Recovery sends the recipient addresses of recent outgoing transactions — up to 25 per wallet, across all connected wallets — to the swap service, 1click.chaindefuser.com, asking whether each was a swap deposit address.',
  'Redeem',
  'Refresh status',
  'Refreshing quote...',
  'Refund',
  'Refund deadline',
  'Refund tx',
  'Refunded',
  'Release keys with your fingerprint or face instead of typing your password.',
  'Requests honor the wallet\'s Tor proxy, if one is configured, which limits network-level association.',
  'Restore from seed',
  'Retry network fee',
  'Retry quote',
  'Review',
  'Review send',
  'Review swap',
  'Revoke Token Approval',
  'SEND',
  'SETTINGS',
  'SWAP',
  'Safe to close — the swap continues in the background and shows under Activity.',
  'Safe to close. The swap continues in the background and shows under Activity.',
  'Search assets',
  'See all',
  'Select asset',
  'Select assets',
  'Self Send',
  'Sell',
  'Sell (estimated)',
  'Sell which asset?',
  'Send failed.',
  'Send from',
  'Send only {{ name }} ({{ ticker }}) on the {{ network }} network to this address. Funds sent from another network may be lost.',
  'Send {{ name }}',
  'Send {{ ticker }}',
  'Sending...',
  'Sent {{ amount }} {{ ticker }}',
  'Service-held in transit',
  'Set a password',
  'Settings',
  'Settlement time',
  'Setup progress',
  'Share',
  'Show',
  'Show password',
  'Show words',
  'Slide to send {{ amount }}',
  'Slide to swap',
  'Slippage settings',
  'Some networks failed to activate. See above for details.',
  'Split',
  'Started',
  'Status',
  'Subtract fee from amount',
  'Supports {{ count }} {{ assetWord }}',
  'Swap direction',
  'Swap not found.',
  'Swap {{ from }} → {{ to }}',
  'Swapping',
  'Swapping...',
  'Swaps are executed by NEAR Intents, operated by Defuse Labs Ltd (Gibraltar). This is not an atomic swap: while it completes, typically within a few minutes, the service and its bridge operators hold the funds.',
  'Synced',
  'Syncing {{ pct }}%',
  'TOKENS',
  'TOTAL VALUE',
  'TRANSACTIONS',
  'Terms of Use',
  'The amount returned to the origin wallet, net of the service\'s refund fee.',
  'The deposit transaction was rejected on-chain. The deposited funds never left the wallet, though the network fee was spent.',
  'The deposit transaction\'s fee on the origin chain.',
  'The deposit was refunded to the origin wallet.',
  'The destination-wallet address receiving the funds.',
  'The service is rate-limited, so this can take a while.',
  'The swap did not complete.',
  'The swap did not complete: {{ reason }}.',
  'The swap is rejected before any funds move if it would cost more than this.',
  'The swap is rejected before any funds move if it would deliver less than this.',
  'These {{ n }} words restore your wallet if this device is lost. Write them on paper, in order.',
  'This can take a while — the service is rate-limited.',
  'This is not a valid address for this network.',
  'This network is not activated.',
  'Ticket Purchase',
  'Ticket Revocation',
  'Ticket Vote',
  'To',
  'Token',
  'Tokens',
  'Total value',
  'Transaction ID',
  'Transaction details',
  'Transactions',
  'Unavailable',
  'Unknown asset',
  'Unknown network',
  'Unlock with biometrics',
  'VALUE',
  'Valid address',
  'Version',
  'View in block explorer',
  'View swap details',
  'View your recovery seed.',
  'Waiting for the fee estimate.',
  'Waiting for the network fee estimate.',
  'Welcome back',
  'Which networks would you like to activate?',
  'Word',
  'Write down your seed',
  'Your personal treasury.',
  'Your {{ name }} address',
  'address',
  'asset',
  'assets',
  'bridge custody by a distributed MPC signing network (HOT)',
  'bridge custody by a distributed MPC signing network (Omni)',
  'bridge custody by a third-party bridge operator',
  'bridge custody by a validator federation operated for the service',
  'failed',
  'network',
  'networks',
  'of total',
  'on the {{ network }} network',
  'optional',
  'pending',
  'quote failed',
  'recovered',
  'settles natively on the NEAR network, with no bridge leg',
  'swap failed',
  'tag',
  'usually ~{{ eta }}',
  'wallet inactive',
  '{{ age }} ago',
  '{{ amt }} Available',
  '{{ amt }} available',
  '{{ amt }} {{ ticker }} returned',
  '{{ current }}/{{ target }} confs',
  '{{ n }} Assets',
  '{{ n }} assets',
  '{{ n }} hours',
  '{{ n }} min',
  '{{ n }} networks',
  '{{ name }} Network',
  '{{ name }} address',
  '{{ name }} is a token on the {{ network }} network.',
  '{{ name }} is available on multiple networks. Which networks would you like to activate?',
  '{{ name }} on {{ network }}',
  '{{ pct }}% Locked',
  '{{ pct }}% locked',
  '{{ pct }}% of total',
  '{{ role }} leg of {{ from }} → {{ to }}',
  '{{ ticker }} · available on {{ n }} networks',
  '{{ ticker }} · token on {{ network }}',
  '{{name}} Network'
]

// The one t() call that splits a template on purpose: the words of "less
// than 1%" are laid out apart from the number.
const exemptPlaceholders: PlaceholderExemption[] = [{ file: 'shared/src/gold.ts', func: 'lessThanParts', key: 'less than {{ pct }}' }]

// has reports whether a dictionary holds a key as its own property.
const has = (o: Record<string, string>, k: string) => Object.prototype.hasOwnProperty.call(o, k)

let result: ScanResult
let english: Record<string, string>
// requested maps each UI to the keys its reachable calls ask for, each with
// its call sites.
const requested: Record<string, Map<string, string[]>> = {}

beforeAll(() => {
  english = readEnglish(root)
  result = scan({
    root,
    entries: { desktop: path.join(root, 'desktop/src/index.tsx'), mobile: path.join(root, 'mobile/src/index.tsx') },
    intl: path.join(root, 'shared/src/intl.ts'),
    families: goldFamilies(),
    familyFile: path.join(root, 'shared/src/gold.ts'),
    compilerOptions: uiCompilerOptions(root)
  })
  for (const [ui, files] of Object.entries(result.reachable)) {
    const keys = new Map<string, string[]>()
    for (const c of result.calls) {
      if (!files.has(c.file)) continue
      for (const k of c.keys) keys.set(k, [...(keys.get(k) ?? []), c.site])
    }
    requested[ui] = keys
  }
})

const allRequested = () => new Set(Object.values(requested).flatMap(m => Array.from(m.keys())))

describe('translation coverage', () => {
  it('finds every helper call with a literal key or a gold family, and no other use of the helpers', () => {
    expect(result.errors).toEqual([])
    expect(Object.keys(result.reachable).sort()).toEqual(['desktop', 'mobile'])
    for (const [ui, files] of Object.entries(result.reachable)) {
      expect(files.has('shared/src/intl.ts'), `${ui} reaches intl.ts`).toBe(true)
      expect(requested[ui].size, `${ui} has calls`).toBeGreaterThan(0)
    }
  })

  it('reads the English dictionary by its own keys only', () => {
    expect(Object.getPrototypeOf(english)).toBeNull()
    expect('constructor' in english).toBe(false)
  })

  it('has an English entry for every key each UI asks for', () => {
    const known = new Set(KNOWN_MISSING)
    const failures: string[] = []
    for (const [ui, keys] of Object.entries(requested)) {
      keys.forEach((sites, k) => {
        if (!has(english, k) && !known.has(k)) failures.push(`${ui}: ${JSON.stringify(k)} at ${sites.join(', ')}`)
      })
    }
    expect(failures).toEqual([])
  })

  it('lists exactly the missing keys in KNOWN_MISSING', () => {
    expect(new Set(KNOWN_MISSING).size).toBe(KNOWN_MISSING.length)
    const missing = Array.from(allRequested()).filter(k => !has(english, k)).sort()
    expect(missing).toEqual([...KNOWN_MISSING].sort())
  })

  it('has no English entry that neither UI asks for', () => {
    const all = allRequested()
    expect(Object.keys(english).filter(k => !all.has(k)).sort()).toEqual([])
  })

  it('fills exactly the placeholders of each text', () => {
    expect(checkPlaceholders(result.calls, english, exemptPlaceholders)).toEqual([])
  })

  it('reports the counts', () => {
    const all = allRequested()
    const missing = Array.from(all).filter(k => !has(english, k)).length
    console.info(`translation coverage: ${all.size} keys requested, ${Object.keys(english).length} English entries, ${missing} missing`)
    for (const [ui, keys] of Object.entries(requested)) console.info(`  ${ui}: ${keys.size} keys from ${result.reachable[ui].size} files`)
  })
})

// The fixtures run the scanner on small sources held in memory. Their sources
// hold template literals as plain strings.
/* eslint-disable no-template-curly-in-string */
describe('scanner fixtures', () => {
  const fx = path.join(root, 'fixture')
  const intlSrc = `
export default function t (slug: string): string { return slug }
export function tvar (slug: string, args: Record<string, string>): string { return t(slug) }
export function tplural (slug: string, n: number, args: Record<string, string> = {}): string { return t(slug + '_other') }
`
  const run = (files: Record<string, string>, fixtureEnglish: Record<string, string> = {}, exempt: PlaceholderExemption[] = []) => {
    const r = scan({
      root: fx,
      entries: { ui: path.join(fx, 'app.ts') },
      intl: path.join(fx, 'intl.ts'),
      families: [{ fn: 't', pattern: '`gold_x_${id}`', keys: ['gold_x_a', 'gold_x_b'] }],
      familyFile: path.join(fx, 'gold.ts'),
      compilerOptions: { ...uiCompilerOptions(fx), baseUrl: fx, paths: {} },
      files: { 'intl.ts': intlSrc, 'index.ts': "export * from './intl'\nexport { default as t } from './intl'\n", ...files }
    })
    const keys = Array.from(new Set(r.calls.flatMap(c => c.keys))).sort()
    return { r, keys, placeholders: checkPlaceholders(r.calls, fixtureEnglish, exempt) }
  }

  it('resolves aliased, namespace and re-exported helpers, and ignores a shadowing local t', () => {
    const { r, keys } = run({
      'app.ts': `
import tr, { tvar as fill } from './intl'
import * as intl from './intl'
import { t as viaIndex } from './index'
import './other'
tr('aliased')
fill('fill', {})
intl.tplural('apple', 2)
viaIndex('via index')
export function local () {
  const t = (s: string) => s
  return t('shadowed')
}
`,
      'other.ts': "import t from './intl'\nexport const x = t('reached')\n",
      'unreached.ts': "import t from './intl'\nexport const y = t('unreached')\n"
    })
    expect(r.errors).toEqual([])
    expect(keys).toEqual(['aliased', 'apple_one', 'apple_other', 'fill', 'reached', 'via index'])
    expect(Array.from(r.reachable.ui).map(f => path.basename(f)).sort()).toEqual(['app.ts', 'index.ts', 'intl.ts', 'other.ts'])
  })

  it('counts each arm of a conditional key', () => {
    const { r, keys } = run({ 'app.ts': "import t from './intl'\nexport const f = (b: boolean) => t(b ? 'Yes' : (b ? 'Maybe' : 'No'))\n" })
    expect(r.errors).toEqual([])
    expect(keys).toEqual(['Maybe', 'No', 'Yes'])
  })

  it('rejects a helper stored, passed or given a non-literal key', () => {
    const { r } = run({
      'app.ts': `
import t from './intl'
import * as intl from './intl'
const tr = t
export const labels = ['a'].map(t)
export const o = { t }
export const p = intl.tvar
export function f (k: string) { return t(k) }
`
    })
    expect(r.errors.map(e => e.replace(/^.*app\.ts:(\d+): /, '$1: '))).toEqual([
      '4: t is used as a value; call it with a literal key instead',
      '5: t is used as a value; call it with a literal key instead',
      '6: t is used as a value; call it with a literal key instead',
      '7: tvar is used as a value; call it with a literal key instead',
      '8: t key k is not a literal'
    ])
    expect(r.calls).toEqual([])
  })

  it('accepts a gold family template only in the family file, and only when it matches', () => {
    const gold = "import t from './intl'\nexport const a = (id: string) => t(`gold_x_${id}`)\nexport const b = (id: string) => t(`gold_y_${id}`)\n"
    const { r, keys } = run({ 'app.ts': "import './gold'\nimport './elsewhere'\n", 'gold.ts': gold, 'elsewhere.ts': "import t from './intl'\nexport const c = (id: string) => t(`gold_x_${id}`)\n" })
    expect(keys).toEqual(['gold_x_a', 'gold_x_b'])
    expect(r.errors.map(e => e.replace(/^.*\//, ''))).toEqual([
      'elsewhere.ts:2: t key `gold_x_${id}` is not a literal',
      'gold.ts:3: t(`gold_y_${id}`) matches no gold family'
    ])
  })

  it('compares the arguments with the English placeholders', () => {
    const english = {
      'Hello {{ name }}': '',
      'Count {{ n }}': '',
      'apple_one': 'an apple',
      'apple_other': '{{ n }} apples',
      'pear_other': 'pears',
      'split {{ pct }}': '',
      'Plain': '',
      'Total {{ n }} of {{ total }}': ''
    }
    const { r, placeholders } = run({
      'app.ts': `
import t, { tvar, tplural } from './intl'
import { countArgs } from './args'
import './gold'
tvar('Hello {{ name }}', { name: 'x' })
tvar('Hello {{ name }}', { nam: 'x' })
tvar('Count {{ n }}', countArgs)
tplural('apple', 2, { n: '2' })
tplural('apple', 2)
tplural('pear', 2)
t('Count {{ n }}')
t('Plain')
tvar('Total {{ n }} of {{ total }}', { n: '1', ...{ total: '2' } })
export function f () {
  const local = { n: '1' }
  return tvar('Count {{ n }}', local)
}
`,
      'args.ts': "export const countArgs = { n: '1' }\n",
      'gold.ts': "import t from './intl'\nexport function split () { return t('split {{ pct }}') }\n"
    }, english, [{ file: 'gold.ts', func: 'split', key: 'split {{ pct }}' }])
    expect(r.errors.map(e => e.replace(/^.*app\.ts:(\d+): /, '$1: '))).toEqual([
      "13: tvar arguments { n: '1', ...{ total: '2' } } are not an object literal or a module-level const naming one",
      '16: tvar arguments local are not an object literal or a module-level const naming one'
    ])
    expect(placeholders.map(e => e.replace(/^.*app\.ts:(\d+): /, '$1: '))).toEqual([
      "6: tvar('Hello {{ name }}') supplies {nam}, its English text uses {name}",
      "9: tplural('apple') supplies {}, its English text uses {n}",
      "11: t('Count {{ n }}') has placeholders n; use tvar"
    ])
  })

  it('rejects bracket access to a namespace of a module that exports a helper', () => {
    const { r, keys } = run({
      'app.ts': `
import * as ns from './intl'
import * as shared from './index'
const key = 'default' as const
ns[key]('hidden direct')
const tr = ns['tvar']
tr('hidden indirect', {})
shared['t']('via index')
`
    })
    expect(r.errors.map(e => e.replace(/^.*app\.ts:(\d+): /, '$1: '))).toEqual([
      '5: ns is a namespace of a module that exports a translation helper; use it only as ns.helper(...)',
      '6: ns is a namespace of a module that exports a translation helper; use it only as ns.helper(...)',
      '8: shared is a namespace of a module that exports a translation helper; use it only as shared.helper(...)'
    ])
    expect(keys).toEqual([])
  })

  it('rejects local code the program does not read, and follows a lazy module', () => {
    const { r, keys } = run({
      'app.ts': `
import './extra.js'
import './styles.scss'
import React from 'react'
declare const require: (m: string) => unknown
require('./other')
require('fs')
import('./intl')
import('./lazy')
export const r = React
`,
      'extra.js': "import t from './intl'\nt('in js')\n",
      'styles.scss': '.a { color: red }\n',
      'other.ts': "import t from './intl'\nexport const x = t('required')\n",
      'lazy.ts': "import t from './intl'\nexport const x = t('lazy')\n"
    })
    expect(r.errors.map(e => e.replace(/^.*app\.ts:(\d+): /, '$1: '))).toEqual([
      '2: imports extra.js, a JavaScript module the scan does not read',
      "6: require('./other') of a local module; the scan follows only imports",
      '8: import() of a module that exports a translation helper; the scan cannot follow calls through it'
    ])
    expect(keys).toEqual(['lazy'])
  })

  it('exempts only the one forwarding call in each of tvar and tplural', () => {
    const extra = run({ 'app.ts': "import './intl'\n", 'intl.ts': intlSrc + "export const extra = () => t('in intl')\n" })
    expect(extra.r.errors).toEqual([])
    expect(extra.keys).toEqual(['in intl'])
    const twice = run({ 'app.ts': "import './intl'\n", 'intl.ts': intlSrc.replace('return t(slug) }', 'return t(slug) + t(slug) }') })
    expect(twice.r.errors).toEqual(['intl.ts: tvar forwards to t 2 times; the scan expects exactly one'])
  })

  it('exempts only the one split call, and fails when it is lost or repeated', () => {
    const english = { 'split {{ pct }}': '' }
    const exempt = [{ file: 'gold.ts', func: 'split', key: 'split {{ pct }}' }]
    const check = (gold: string) => run({ 'app.ts': "import './gold'\n", 'gold.ts': "import t from './intl'\n" + gold }, english, exempt).placeholders
    expect(check("export function split () { return t('split {{ pct }}') }\n")).toEqual([])
    expect(check("export function split () { return t('split {{ pct }}') }\nexport function whole () { return t('split {{ pct }}') }\n")).toEqual([
      "gold.ts:3: t('split {{ pct }}') has placeholders pct; use tvar"
    ])
    expect(check("export function split () { return t('split {{ pct }}') + t('split {{ pct }}') }\n")).toEqual([
      "exemption gold.ts split 'split {{ pct }}' matches 2 calls, not one"
    ])
    expect(check("export function split () { return 'split' }\n")).toEqual([
      "exemption gold.ts split 'split {{ pct }}' matches 0 calls, not one"
    ])
  })

  it('checks a missing sentence key against its own text, and compares names one by one', () => {
    const { placeholders } = run({
      'app.ts': `
import { tvar, tplural } from './intl'
tvar('Activate on {{ n }} networks', { nn: '3' })
tvar('Activate on {{ n }} networks', { n: '3' })
tplural('{{ n }} pears', 2)
tvar('missing_short_key', { n: '1' })
tvar('{{ a }} and {{ b }}', { 'a,b': '' })
`
    }, { '{{ a }} and {{ b }}': '' })
    expect(placeholders.map(e => e.replace(/^.*app\.ts:(\d+): /, '$1: '))).toEqual([
      "3: tvar('Activate on {{ n }} networks') supplies {nn}, its English text uses {n}",
      "5: tplural('{{ n }} pears') supplies {}, its English text uses {n}",
      "7: tvar('{{ a }} and {{ b }}') supplies {a,b}, its English text uses {a, b}"
    ])
  })

  it('does not follow an import or export whose bindings are all type-only', () => {
    const { r, keys } = run({
      'app.ts': `
import { type X } from './types'
export { type Y } from './more'
import { type Z, z } from './mixed'
export const v: X | Y | Z = z
`,
      'types.ts': "import t from './intl'\nexport type X = string\nt('erased import')\n",
      'more.ts': "import t from './intl'\nexport type Y = string\nt('erased export')\n",
      'mixed.ts': "import t from './intl'\nexport type Z = string\nexport const z = t('kept')\n"
    })
    expect(r.errors).toEqual([])
    expect(keys).toEqual(['kept'])
  })

  it('reports slash-relative sites for Windows paths', () => {
    const w = path.win32
    const winRoot = 'C:\\work\\appserver'
    const r = scan({
      root: winRoot,
      entries: { ui: w.join(winRoot, 'app.ts') },
      intl: w.join(winRoot, 'shared', 'intl.ts'),
      families: [],
      familyFile: w.join(winRoot, 'shared', 'gold.ts'),
      compilerOptions: { ...uiCompilerOptions(winRoot), baseUrl: winRoot, paths: {} },
      files: { 'shared/intl.ts': intlSrc, 'app.ts': "import t from './shared/intl'\nt('x')\n" }
    })
    expect(r.errors).toEqual([])
    expect(r.calls.map(c => c.site)).toEqual(['app.ts:2'])
    expect(Array.from(r.reachable.ui).sort()).toEqual(['app.ts', 'shared/intl.ts'])
  })

  it('allows a namespace of a helper module only before a dot', () => {
    const { r, keys } = run({
      'app.ts': `
import * as ns from './intl'
import * as shared from './index'
const key = 'default' as const
const bag = ns
bag[key]('via alias')
const { [key]: tr } = shared
export const f = (x: unknown) => x
f(ns)
;(ns)[key]('parenthesized')
ns.tvar('dotted', {})
export type T = typeof ns
`
    })
    expect(r.errors.map(e => e.replace(/^.*app\.ts:(\d+): /, '$1: '))).toEqual([
      '5: ns is a namespace of a module that exports a translation helper; use it only as ns.helper(...)',
      '7: shared is a namespace of a module that exports a translation helper; use it only as shared.helper(...)',
      '9: ns is a namespace of a module that exports a translation helper; use it only as ns.helper(...)',
      '10: ns is a namespace of a module that exports a translation helper; use it only as ns.helper(...)'
    ])
    expect(keys).toEqual(['dotted'])
  })

  it('rejects a runtime import that resolves to a local declaration file', () => {
    const { r, keys } = run({
      'app.ts': `
import { reviewLabel } from './review-extra.js'
import type { Shape } from './shape'
import './mod.mjs'
import './intl'
export const label: Shape = reviewLabel()
`,
      'review-extra.js': "import t from './intl'\nexport const reviewLabel = () => t('in js')\n",
      'review-extra.d.ts': 'export declare const reviewLabel: () => string\n',
      'shape.d.ts': 'export type Shape = string\n',
      'mod.mjs': "import t from './intl'\nt('in mjs')\n",
      'mod.d.mts': 'export {}\n'
    })
    expect(r.errors.map(e => e.replace(/^.*app\.ts:(\d+): /, '$1: '))).toEqual([
      '2: imports review-extra.d.ts, a declaration file; the scan cannot read the module it declares',
      '4: imports mod.d.mts, a declaration file; the scan cannot read the module it declares'
    ])
    expect(keys).toEqual([])
  })

  it('exempts the split by its own key, and only directly in its function', () => {
    const english = { 'split {{ pct }}': '' }
    const exempt = [{ file: 'gold.ts', func: 'split', key: 'split {{ pct }}' }]
    const check = (gold: string) => run({ 'app.ts': "import './gold'\n", 'gold.ts': "import t from './intl'\n" + gold }, english, exempt).placeholders
    expect(check("export function split () { return t('split {{ pct }}') + t('Today') }\n")).toEqual([])
    expect(check("export function split () { return t('Today') }\n")).toEqual([
      "exemption gold.ts split 'split {{ pct }}' matches 0 calls, not one"
    ])
    expect(check("export function split () { return ['x'].map(() => t('split {{ pct }}')) }\n")).toEqual([
      "exemption gold.ts split 'split {{ pct }}' matches 0 calls, not one",
      "gold.ts:2: t('split {{ pct }}') has placeholders pct; use tvar"
    ])
  })
})
/* eslint-enable no-template-curly-in-string */

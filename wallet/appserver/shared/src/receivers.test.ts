import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { postJSON } from './http'
import { AddressReceivers } from './registry'
import { addressExpired, fetchAddressReceivers, publicPaymentNote, receiveOptions, recipientLabel } from './receivers'
import { englishStrings, loadTestLocale } from './testUtils'

vi.mock('./http', () => ({ postJSON: vi.fn() }))

// The wording assertions read the shipped English dictionary.
beforeAll(async () => {
  await loadTestLocale(englishStrings())
})

afterEach(() => {
  vi.mocked(postJSON).mockReset()
})

const ua = 'u1unifiedaddress'
const orchardOnly = 'u1orchardonly'
const tAddr = 't1transparent'

function unified (): AddressReceivers {
  return {
    receivers: [
      { kind: 'shielded', pool: 'Ironwood', address: orchardOnly, preferred: true },
      { kind: 'transparent', pool: 'Transparent', address: tAddr, preferred: false }
    ]
  }
}

describe('receiveOptions', () => {
  it('offers the unified address, then its shielded and its transparent receiver each alone', () => {
    expect(receiveOptions(ua, unified())).toEqual([
      { kind: 'unified', address: ua },
      { kind: 'shielded', address: orchardOnly },
      { kind: 'transparent', address: tAddr }
    ])
  })

  it('offers no choice for an address with one receiver', () => {
    const transparentOnly: AddressReceivers = {
      receivers: [{ kind: 'transparent', pool: 'Transparent', address: tAddr, preferred: true }]
    }
    expect(receiveOptions(tAddr, transparentOnly)).toEqual([])
    const shieldedOnly: AddressReceivers = {
      receivers: [{ kind: 'shielded', pool: 'Ironwood', address: orchardOnly, preferred: true }]
    }
    expect(receiveOptions(orchardOnly, shieldedOnly)).toEqual([])
  })
})

describe('addressExpired', () => {
  it('compares the expiry height with the tip and the expiry time with the clock', () => {
    expect(addressExpired({ receivers: [] }, 100, 1000)).toBe(false)
    expect(addressExpired({ receivers: [], expiryHeight: 100 }, 100, 0)).toBe(false)
    expect(addressExpired({ receivers: [], expiryHeight: 100 }, 101, 0)).toBe(true)
    expect(addressExpired({ receivers: [], expiryTime: 1000 }, 0, 1000)).toBe(false)
    expect(addressExpired({ receivers: [], expiryTime: 1000 }, 0, 1001)).toBe(true)
  })
})

describe('publicPaymentNote and recipientLabel', () => {
  it('notes a payment that would be public and names a single receiver by pool', () => {
    expect(publicPaymentNote(unified())).toBe('')
    expect(publicPaymentNote({ receivers: [] })).toBe('')
    expect(publicPaymentNote({ receivers: [{ ...unified().receivers[1], preferred: true }] })).toMatch(/^This is a transparent address/)
    expect(publicPaymentNote({
      receivers: [
        { kind: 'shielded', pool: 'Sapling', address: 'zs1', preferred: true },
        { kind: 'transparent', pool: 'Transparent', address: tAddr, preferred: false }
      ]
    })).toMatch(/^This is an older shielded address/)
    expect(recipientLabel(unified())).toBeNull()
    expect(recipientLabel({ receivers: [unified().receivers[0]] })).toBe('Your shielded address')
    expect(recipientLabel({ receivers: [unified().receivers[1]] })).toBe('Your transparent address')
  })
})

describe('fetchAddressReceivers', () => {
  it('returns the receivers and expiry of an address', async () => {
    vi.mocked(postJSON).mockResolvedValue({ ok: true, ...unified(), expiryHeight: 5 })
    const r = await fetchAddressReceivers(133, ua)
    expect(postJSON).toHaveBeenCalledWith('/api/addressreceivers', { assetID: 133, addr: ua })
    expect(r.receivers?.receivers).toHaveLength(2)
    expect(r.receivers?.expiryHeight).toBe(5)
    expect(r.err).toBeUndefined()
  })

  it('returns the wallet message for a refused address as a sentence', async () => {
    vi.mocked(postJSON).mockResolvedValue({ ok: false, msg: 'not an address this wallet pays: a TEX address' })
    const r = await fetchAddressReceivers(133, 'tex1abc')
    expect(r.err).toBe('Not an address this wallet pays: a TEX address')
    expect(r.receivers).toBeUndefined()
  })
})

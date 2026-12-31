import { createContext, useContext } from 'react'

// Tab is one of the bottom tab bar's root screens.
export type Tab = 'portfolio' | 'activity' | 'networks' | 'settings'

// Layer is a screen opened over a tab. Pushed screens (asset, network, cash,
// earn, gold) keep the tab bar; flows (receive, send, swap, swapProgress, goldBuy,
// goldSell, the lending series addMoney, takeOut and unlent, and a lending
// operation's details, opDetail) take the whole frame.
export type Layer =
  | { kind: 'asset', ticker: string }
  | { kind: 'network', assetID: number }
  | { kind: 'cash' }
  | { kind: 'earn' }
  | { kind: 'gold' }
  | { kind: 'goldBuy' }
  | { kind: 'goldSell' }
  | { kind: 'receive', ticker?: string, assetID?: number }
  | { kind: 'send', ticker?: string, assetID?: number }
  // tickerSide 'buy' puts ticker on the receiving side, as a trade for
  // dollars does.
  | { kind: 'swap', ticker?: string, tickerSide?: 'buy' }
  | { kind: 'swapProgress', depositAddress: string }
  // The lending series. ticker is a market coin, as USDC; all asks for the
  // most the pool lets out; tokenID and mode name money that isn't earning
  // and whether to lend it or send it to the wallet.
  | { kind: 'addMoney', ticker?: string, sourceAssetID?: number }
  | { kind: 'takeOut', ticker?: string, all?: boolean }
  | { kind: 'unlent', tokenID: string, mode: 'lend' | 'send' }
  | { kind: 'opDetail', opID: string }

const flowKinds = new Set<Layer['kind']>(['receive', 'send', 'swap', 'swapProgress', 'goldBuy', 'goldSell', 'addMoney', 'takeOut', 'unlent', 'opDetail'])

// isFlow reports whether a layer takes the whole frame (no tab bar).
export function isFlow (l: Layer): boolean {
  return flowKinds.has(l.kind)
}

export interface Nav {
  tab: Tab
  // setTab switches tabs, closing any open layers.
  setTab: (tab: Tab) => void
  // push opens a layer over the current screen.
  push: (layer: Layer) => void
  // replace swaps the top layer for another (e.g. swap form -> progress).
  replace: (layer: Layer) => void
  // back closes the top layer.
  back: () => void
}

export const NavContext = createContext<Nav>({
  tab: 'portfolio',
  setTab: () => {},
  push: () => {},
  replace: () => {},
  back: () => {}
})

export function useNav (): Nav {
  return useContext(NavContext)
}

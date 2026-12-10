import { ReactNode } from 'react'
import { Nav, NavContext } from './nav'

// fakeNav is a Nav whose moves are made by fn's functions (a test's vi.fn),
// so tests can check which layers a screen pushes and closes.
export function fakeNav<F extends (...args: any[]) => any> (fn: () => F): Nav & { setTab: F, push: F, replace: F, back: F } {
  return { tab: 'portfolio', setTab: fn(), push: fn(), replace: fn(), back: fn() }
}

export function WithNav ({ nav, children }: { nav: Nav, children: ReactNode }) {
  return <NavContext.Provider value={nav}>{children}</NavContext.Provider>
}

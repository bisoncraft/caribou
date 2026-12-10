/*
 * goldArt.ts draws the gold view's pictures on a 2D canvas: the holding as
 * gold leaf laid over a reference object, the object partly gilded, and solid
 * gold objects on a jeweler's tray. It reads only the numbers in gold.ts's
 * views and draws no text but the stamps on the objects themselves.
 *
 * The layout is kept in pure functions (sheetLayout, sheetCorners,
 * impressionCells, bigSheet, gildTop, trayLayout, slotFill, wavyPoints) so it
 * can be tested without a canvas. GoldArtist holds the drawings that are
 * rendered once per size and reused: the leaf texture, each solid object and
 * the laid-out tray.
 *
 * Colors are literal. The drawing shows gold, felt and the objects in their
 * own colors, the same in every theme; only the drop shadows fall on the
 * theme's surface.
 *
 * Lengths are CSS pixels. q is the canvas's pixel ratio; the caller scales
 * the context by q, and the offscreen canvases are made at q as well. Shadow
 * blur and offset are not scaled by the context's transform, so they are
 * multiplied by q where they are set.
 */

import { RungID, rungs, SolidKindID, LeafView, SolidView } from './gold'

/*
 * Scenes
 */

// GoldScene is one drawing:
//   leaf   the holding's leaf as a sheet laid over the reference object, the
//          first cell holding the object in its own colors and each further
//          whole cell its gilded impression, or, below one, the object
//          gilded to that fraction of its height
//   gild   the object gilded to a fraction of its height, never a sheet (the
//          next goal)
//   solid  count solid objects on a tray of slots
export type GoldScene =
  | { mode: 'leaf', rung: number, ratio: number }
  | { mode: 'gild', rung: number, ratio: number }
  | { mode: 'solid', kind: SolidKindID, count: number, slots: number }

export function leafScene (lv: LeafView): GoldScene {
  return { mode: 'leaf', rung: lv.ref, ratio: lv.ratio }
}

// leafNextScene is the next goal's drawing: the rung above with the gilded
// fraction laid over it, or, just below the switch to solid gold, the ten
// rings. It is null past the top of the ladder.
export function leafNextScene (lv: LeafView): GoldScene | null {
  const n = lv.next
  if (!n) return null
  if (n.kind === 'rings') return { mode: 'solid', kind: 'ring', count: n.rings, slots: n.slots }
  return { mode: 'gild', rung: n.rung, ratio: n.ratio }
}

export function solidScene (sv: SolidView): GoldScene {
  return { mode: 'solid', kind: sv.kind.id, count: sv.count, slots: sv.slots }
}

export function solidNextScene (sv: SolidView): GoldScene {
  const a = sv.next.art
  return { mode: 'solid', kind: a.kind, count: a.count, slots: a.slots }
}

// sceneKey identifies a scene's drawing, so a repaint is skipped when nothing
// changed.
export function sceneKey (s: GoldScene): string {
  if (s.mode === 'solid') return `solid|${s.kind}|${s.count}|${s.slots}`
  if (s.mode === 'leaf') return `leaf|${s.rung}|${s.ratio}`
  return `gild|${s.rung}|${s.ratio}`
}

/*
 * Layout
 */

// PAD is the margin around a drawing, and BASE_LIFT the extra room under it
// for the drop shadow.
const PAD = 10
const BASE_LIFT = 4

// MAX_IMPRESSIONS is the most times over a sheet is drawn as object-sized
// cells. Beyond it the object sits small in the corner of one large sheet.
export const MAX_IMPRESSIONS = 12

export interface SheetLayout {
  // k is pixels per meter.
  k: number
  cols: number
  // full is the whole number of times the leaf covers the object, and frac
  // the leftover.
  full: number
  frac: number
  fullRows: number
  // rem is the count of whole cells in the short last row.
  rem: number
  // wc and hc are the sheet's width and height in cells.
  wc: number
  hc: number
}

// sheetLayout picks the column count that draws object-sized cells largest
// for a leaf covering ratio times an object of w by h meters, inside availW by
// availH pixels. Whole cells fill rows from the bottom left. The leftover
// either extends the short last row or, when the rows are complete, runs as a
// strip across the top, so the sheet never ends in a stray sliver.
export function sheetLayout (ratio: number, w: number, h: number, availW: number, availH: number): SheetLayout {
  const full = Math.max(1, Math.floor(ratio + 1e-9))
  const frac = Math.max(0, ratio - full)
  let best: SheetLayout | null = null
  for (let c = 1; c <= full + 1; c++) {
    const fullRows = Math.floor(full / c)
    const rem = full - fullRows * c
    const wc = rem === 0 || fullRows > 0 ? c : rem + frac
    const hc = rem === 0 ? fullRows + frac / c : fullRows + 1
    const k = Math.min(availW / (wc * w), availH / (hc * h))
    if (!best || k > best.k) best = { k, cols: c, full, frac, fullRows, rem, wc, hc }
  }
  return best as SheetLayout
}

// sheetCorners lists the corners of the sheet a layout describes as flat x, y
// pairs, clockwise from the top left: a rectangle, or an L where the last row
// is short. x0 is the left edge, base the bottom, and cw by ch the cell.
export function sheetCorners (x0: number, base: number, cw: number, ch: number, L: SheetLayout): number[] {
  const wide = L.cols * cw
  const tall = L.fullRows * ch
  if (L.rem === 0) {
    const strip = L.frac / L.cols * ch
    const top = base - tall - (strip > 0.75 ? strip : 0)
    return [x0, top, x0 + wide, top, x0 + wide, base, x0, base]
  }
  const part = (L.rem + L.frac) * cw
  const top = base - tall - ch
  if (L.fullRows === 0) return [x0, top, x0 + part, top, x0 + part, base, x0, base]
  return [x0, top, x0 + part, top, x0 + part, base - tall, x0 + wide, base - tall, x0 + wide, base, x0, base]
}

// impressionCells lists the cells, by column and row from the bottom left,
// that carry the object's impression: every whole cell but the first, where
// the object itself lies.
export function impressionCells (L: SheetLayout): Array<{ col: number, row: number }> {
  const cells: Array<{ col: number, row: number }> = []
  for (let i = 1; i < L.full; i++) cells.push({ col: i % L.cols, row: Math.floor(i / L.cols) })
  return cells
}

export interface BigSheet {
  // fw by fh is the sheet in pixels, and ow by oh the object.
  fw: number
  fh: number
  ow: number
  oh: number
}

// KEY_MIN is the smallest short side, in pixels, the object is drawn at on
// a sheet, so it stays recognizable. The caption carries the true ratio.
export const KEY_MIN = 12

// keySize scales an object of ow by oh pixels up, keeping its shape, until its
// short side is at least KEY_MIN.
export function keySize (ow: number, oh: number): { ow: number, oh: number } {
  const g = Math.max(1, KEY_MIN / Math.max(1e-9, Math.min(ow, oh)))
  return { ow: ow * g, oh: oh * g }
}

// bigSheet sizes the one large sheet drawn beyond MAX_IMPRESSIONS times over:
// shaped like the drawing where it can be, never narrower than the object
// nor shorter than it, with the object to scale in its corner, raised to
// KEY_MIN where it would be smaller.
export function bigSheet (ratio: number, w: number, h: number, availW: number, availH: number): BigSheet {
  const A = ratio * w * h
  const sw = Math.max(w, Math.min(A / h, Math.sqrt(A * availW / availH)))
  const sh = A / sw
  const k = Math.min(availW / sw, availH / sh)
  return { fw: sw * k, fh: sh * k, ...keySize(w * k, h * k) }
}

// GILD_MIN is the smallest fraction drawn as gilding; below it the object is
// shown bare. GILD_FULL is the fraction from which the working edge leaves the
// object altogether.
const GILD_MIN = 0.003
const GILD_FULL = 0.999

// gildTop is the height of the gilding's working edge on an object at oy of
// height oh, gilded from the bottom to the fraction f. reach is how far the
// edge's waves extend, so a fully gilded object shows no edge.
export function gildTop (f: number, oy: number, oh: number, reach: number): number {
  return f >= GILD_FULL ? oy - reach : oy + oh * (1 - f)
}

export interface TrayLayout {
  // slots is the number of places drawn. When many is set it is as many as
  // fit at TRAY_MIN_SLOT.
  slots: number
  // many is set when the slots would be drawn smaller than TRAY_MIN_SLOT, in
  // which case the tray is drawn full at that size, every slot whole: a
  // tray full to its edge reads as more than it holds, and the caption
  // carries the count.
  many: boolean
  cols: number
  rows: number
  // cw by ch is one slot, and gx, gy the grid's top left.
  cw: number
  ch: number
  gx: number
  gy: number
  // tx, ty, tw, th is the tray including its rim, which always fills the
  // drawing, so it keeps its place as the count changes.
  tx: number
  ty: number
  tw: number
  th: number
}

// TRAY_INNER is the felt margin inside the tray's rim.
const TRAY_INNER = 8

// trayAspect is a slot's width over its height: square for the round
// objects, wider for the bars.
function trayAspect (kind: SolidKindID): number {
  return kind === 'ring' || kind === 'coin' ? 1 : 1.7
}

// trayCap is the widest a slot is drawn, so a single object does not swell
// to fill the drawing.
function trayCap (kind: SolidKindID): number {
  if (kind === 'coin') return 112
  return trayAspect(kind) === 1 ? 100 : 190
}

// TRAY_MIN_SLOT is the smallest short side, in pixels, a slot is drawn at.
// Below it the objects no longer read as rings, coins or bars.
export const TRAY_MIN_SLOT = 16

// trayGrid is the grid that draws n slots largest inside aw by ah pixels.
function trayGrid (kind: SolidKindID, n: number, aw: number, ah: number): { cols: number, rows: number, cw: number } {
  const aspect = trayAspect(kind)
  const cap = trayCap(kind)
  let best = { cols: 1, rows: n, cw: 0 }
  for (let c = 1; c <= n; c++) {
    const rows = Math.ceil(n / c)
    const cw = Math.max(0, Math.min(cap, aw / c, ah / rows * aspect))
    if (c === 1 || cw > best.cw + 0.01) best = { cols: c, rows, cw }
  }
  return best
}

// trayLayout places slots objects of a kind on a tray that fills W by H
// pixels, in the grid that draws them largest, centered on the felt. When the
// slots would fall below TRAY_MIN_SLOT on their short side, it fills the felt
// with slots of that size instead and sets many.
export function trayLayout (kind: SolidKindID, slots: number, W: number, H: number): TrayLayout {
  const n = Math.max(1, Math.round(finite(slots)))
  const tw = Math.max(0, W - PAD * 2)
  const th = Math.max(0, H - PAD * 2 - BASE_LIFT)
  const aw = tw - TRAY_INNER * 2
  const ah = th - TRAY_INNER * 2
  const aspect = trayAspect(kind)
  let grid = trayGrid(kind, n, aw, ah)
  const many = n > 1 && Math.min(grid.cw, grid.cw / aspect) < TRAY_MIN_SLOT
  if (many) {
    const cw = TRAY_MIN_SLOT * Math.max(1, aspect)
    const cols = Math.max(1, Math.floor(aw / cw))
    const rows = Math.max(1, Math.floor(ah / (cw / aspect)))
    grid = { cols, rows, cw }
  }
  const cw = grid.cw
  const ch = cw / aspect
  return {
    slots: many ? grid.cols * grid.rows : n,
    many,
    cols: grid.cols,
    rows: grid.rows,
    cw,
    ch,
    gx: PAD + (tw - grid.cols * cw) / 2,
    gy: PAD + (th - grid.rows * ch) / 2,
    tx: PAD,
    ty: PAD,
    tw,
    th
  }
}

// slotFill is how full slot i is for a holding of count objects: 1 for a
// whole object, the leftover for the next, 0 beyond.
export function slotFill (count: number, i: number): number {
  return Math.max(0, Math.min(1, count - i))
}

// SLOT_FULL and SLOT_EMPTY bound the fill drawn as partial. A fill within
// them of whole or empty is drawn whole or empty.
const SLOT_FULL = 0.999
const SLOT_EMPTY = 0.005

/*
 * Waved edges
 */

// rnd is a small seeded generator, so the same inputs always draw the same
// picture.
export function rnd (seed: number): () => number {
  let s = (seed * 2654435761) >>> 0
  return () => {
    s = (Math.imul(s, 1664525) + 1013904223) >>> 0
    return s / 4294967296
  }
}

// WAVE_MIN is the shortest wavelength in a waved edge, in pixels. Nothing
// shorter is drawn, since a short ripple reads as a torn edge.
export const WAVE_MIN = 38

// wavyPoints follows a closed outline with its sides in long, slow waves, the
// way loose leaf lies when laid by hand. pts lists the corners clockwise as
// flat x, y pairs. amp is the depth of the waves, which lean outward and
// settle toward each corner. Each side is two sines, of 70 to 120 and of
// WAVE_MIN to 58 pixels, sampled every 6 pixels.
export function wavyPoints (pts: number[], seed: number, amp: number): number[] {
  const r = rnd(seed + 53)
  const n = pts.length / 2
  const out: number[] = []
  for (let i = 0; i < n; i++) {
    const x1 = pts[i * 2]
    const y1 = pts[i * 2 + 1]
    const x2 = pts[((i + 1) % n) * 2]
    const y2 = pts[((i + 1) % n) * 2 + 1]
    const len = Math.hypot(x2 - x1, y2 - y1)
    if (len < 0.5) continue
    const steps = Math.max(2, Math.round(len / 6))
    const nx = (y2 - y1) / len
    const ny = -(x2 - x1) / len
    const p1 = r() * Math.PI * 2
    const p2 = r() * Math.PI * 2
    const k1 = Math.PI * 2 / (70 + r() * 50)
    const k2 = Math.PI * 2 / (WAVE_MIN + r() * 20)
    for (let j = 0; j < steps; j++) {
      const t = j / steps
      const near = Math.min(1, Math.min(t, 1 - t) * len / 20)
      const settle = near * near * (3 - 2 * near)
      const off = amp * settle * (0.2 + 0.7 * Math.sin(t * len * k1 + p1) + 0.25 * Math.sin(t * len * k2 + p2))
      out.push(x1 + (x2 - x1) * t + nx * off, y1 + (y2 - y1) * t + ny * off)
    }
  }
  return out
}

/*
 * Rung artwork
 */

// Shape is one mark in a rung's artwork, in percent coordinates of the
// object's box:
//   ['r', x, y, w, h, fill, radius?]        filled rect, radius a fraction of its short side
//   ['s', x, y, w, h, stroke, lw, dash?]    stroked rect
//   ['c', cx, cy, r, fill]                  filled circle, r in percent of the box's short side
//   ['o', cx, cy, r, stroke, lw]            stroked circle
//   ['e', cx, cy, rx, ry, fill]             filled ellipse
//   ['l', x1, y1, x2, y2, stroke, lw, dash?]
//   ['p', [x, y, ...], fill]                filled polygon
//   ['t', cx, cy, r1, r2, n, stroke, lw]    n spokes from r1 to r2, in percent of the short side
// Line widths and dashes are pixels at a 100-pixel short side.
export type Shape =
  | ['r', number, number, number, number, string, number?]
  | ['s', number, number, number, number, string, number, number[]?]
  | ['c', number, number, number, string]
  | ['o', number, number, number, string, number]
  | ['e', number, number, number, number, string]
  | ['l', number, number, number, number, string, number, number[]?]
  | ['p', number[], string]
  | ['t', number, number, number, number, number, string, number]

// RungArt is a rung's look: a base color, a corner radius as a fraction of
// the short side, and the marks laid on it. A rung with a path has that
// silhouette, a smooth curve through the listed points, in place of the
// rounded rectangle.
export interface RungArt {
  base: string
  radius: number
  path?: number[]
  shapes: Shape[]
}

const PAPER_WHITE = '#f6f1e4'

export const rungArt: Record<RungID, RungArt> = {
  fingernail: {
    base: '#e9b9aa',
    radius: 0.42,
    path: [50, 0, 86, 2, 100, 26, 100, 62, 94, 92, 70, 100, 30, 100, 6, 92, 0, 62, 0, 26, 14, 2],
    shapes: [['e', 50, -2, 60, 17, '#fbf3ea'], ['e', 50, 104, 34, 21, '#f6ddd2'], ['r', 19, 22, 9, 50, 'rgba(255,255,255,0.5)', 0.5], ['r', 32, 26, 3.5, 30, 'rgba(255,255,255,0.3)', 0.5]]
  },
  stamp: {
    base: '#f1e7d0',
    radius: 0,
    shapes: [['r', 11, 11, 78, 78, '#e9b872'], ['c', 60, 42, 15, '#f8e7b4'], ['r', 11, 64, 78, 25, '#2c7d5c'], ['e', 34, 66, 26, 12, '#2c7d5c'], ['e', 74, 68, 22, 9, '#1f5a44'], ['s', 4, 4, 92, 92, '#b9ac90', 3, [2, 3]]]
  },
  chocolate_coin: {
    base: '#d4ad52',
    radius: 0.5,
    shapes: [['c', 50, 50, 50, '#c99b3c'], ['t', 50, 50, 41, 50, 56, '#9c7424', 2.2], ['c', 50, 50, 40, '#dcb85e'], ['o', 50, 50, 33, '#b38a34', 2], ['c', 50, 50, 24, '#e6c675'], ['o', 50, 50, 24, '#b38a34', 1.4], ['p', [0, 0, 62, 0, 58, 10, 50, 16, 46, 26, 36, 32, 30, 42, 20, 46, 10, 58, 0, 62], '#5a3520'], ['p', [6, 30, 30, 8, 34, 14, 14, 34], '#6e4428'], ['l', 62, 0, 58, 10, '#fff1c4', 2], ['l', 58, 10, 50, 16, '#fff1c4', 2], ['l', 50, 16, 46, 26, '#fff1c4', 2], ['l', 46, 26, 36, 32, '#fff1c4', 2], ['l', 36, 32, 30, 42, '#fff1c4', 2], ['l', 30, 42, 20, 46, '#fff1c4', 2], ['l', 20, 46, 10, 58, '#fff1c4', 2], ['l', 10, 58, 0, 62, '#fff1c4', 2], ['e', 66, 34, 14, 7, 'rgba(255,255,255,0.22)']]
  },
  bank_card: {
    base: '#1f5a44',
    radius: 0.07,
    shapes: [['e', 96, 4, 44, 60, '#2c7d5c'], ['r', 10, 34, 16, 26, '#d2d5d8', 0.22], ['l', 10, 78, 58, 78, 'rgba(255,255,255,0.6)', 5], ['c', 82, 76, 9, 'rgba(255,255,255,0.3)'], ['c', 90, 76, 9, 'rgba(255,255,255,0.3)']]
  },
  postcard: {
    base: '#f4ecd8',
    radius: 0,
    shapes: [['r', 5, 8, 42, 84, '#e9b872'], ['c', 27, 44, 13, '#f8e7b4'], ['r', 5, 66, 42, 26, '#2c7d5c'], ['e', 18, 68, 13, 12, '#2c7d5c'], ['e', 38, 70, 9, 9, '#1f5a44'], ['l', 53, 12, 53, 88, '#b3a890', 1.5], ['r', 81, 10, 13, 22, '#c96a52'], ['l', 59, 56, 93, 56, '#8a8170', 2], ['l', 59, 68, 93, 68, '#8a8170', 2], ['l', 59, 80, 82, 80, '#8a8170', 2]]
  },
  paper: {
    base: '#f7f4ec',
    radius: 0,
    shapes: [['l', 14, 13, 58, 13, '#4c453a', 4], ['l', 14, 25, 86, 25, '#a79f8f', 2], ['l', 14, 32, 86, 32, '#a79f8f', 2], ['l', 14, 39, 86, 39, '#a79f8f', 2], ['l', 14, 46, 70, 46, '#a79f8f', 2], ['l', 14, 58, 86, 58, '#a79f8f', 2], ['l', 14, 65, 86, 65, '#a79f8f', 2], ['l', 14, 72, 50, 72, '#a79f8f', 2]]
  },
  album: {
    base: '#7b2d26',
    radius: 0,
    shapes: [['r', 0, 0, 100, 100, '#8f3a30'], ['c', 50, 50, 38, '#17130d'], ['o', 50, 50, 31, 'rgba(255,255,255,0.14)', 1.5], ['o', 50, 50, 24, 'rgba(255,255,255,0.14)', 1.5], ['o', 50, 50, 18, 'rgba(255,255,255,0.14)', 1.5], ['c', 50, 50, 12, '#d9b25e'], ['c', 50, 50, 2, '#17130d']]
  },
  pillowcase: {
    base: '#ebe4d4',
    radius: 0,
    path: [0, 0, 0, 0, 50, 8, 100, 0, 100, 0, 93, 50, 100, 100, 100, 100, 50, 92, 0, 100, 0, 100, 7, 50],
    shapes: [['e', 48, 50, 36, 30, '#f7f2e6'], ['e', 40, 42, 16, 10, 'rgba(255,255,255,0.6)'], ['l', 8, 10, 50, 15, '#b9ad94', 1.6, [3, 2.5]], ['l', 50, 15, 90, 10, '#b9ad94', 1.6, [3, 2.5]], ['l', 8, 90, 50, 85, '#b9ad94', 1.6, [3, 2.5]], ['l', 50, 85, 90, 90, '#b9ad94', 1.6, [3, 2.5]], ['l', 10, 12, 14, 50, '#b9ad94', 1.6, [3, 2.5]], ['l', 14, 50, 10, 88, '#b9ad94', 1.6, [3, 2.5]], ['l', 82, 9, 82, 91, '#cfc4ad', 3], ['l', 84.5, 9, 84.5, 91, 'rgba(255,255,255,0.7)', 1.2], ['l', 20, 30, 44, 36, 'rgba(120,100,70,0.14)', 2], ['l', 26, 68, 58, 62, 'rgba(120,100,70,0.14)', 2]]
  },
  surfboard: {
    base: '#f6efdc',
    radius: 0.5,
    path: [50, 0, 50, 0, 70, 6, 90, 20, 100, 40, 98, 60, 90, 78, 78, 92, 68, 100, 32, 100, 22, 92, 10, 78, 2, 60, 0, 40, 10, 20, 30, 6],
    shapes: [['r', 0, 24, 100, 10, '#e2574c'], ['r', 0, 36, 100, 3, '#f0b23e'], ['r', 0, 41, 100, 3, '#2f6fa3'], ['l', 50, 0, 50, 100, '#b08a4f', 3.2], ['c', 50, 14, 9, '#2f6fa3'], ['c', 50, 14, 5, '#f6efdc'], ['e', 26, 86, 5.5, 3.6, '#1f5a44'], ['e', 74, 86, 5.5, 3.6, '#1f5a44'], ['e', 50, 92, 5.5, 3.6, '#1f5a44'], ['c', 50, 97, 2.6, '#4c453a']]
  },
  door: {
    base: '#2c7d5c',
    radius: 0,
    shapes: [['r', 12, 6, 64, 38, '#256b4f'], ['s', 12, 6, 64, 38, '#1c4f3b', 3], ['r', 12, 52, 64, 42, '#256b4f'], ['s', 12, 52, 64, 42, '#1c4f3b', 3], ['c', 87, 49, 6, '#f0d48a'], ['c', 87, 49, 2.6, '#a9822f']]
  },
  king_bed: {
    base: '#8cc0ab',
    radius: 0.03,
    shapes: [['r', 0, 0, 100, 5, '#6b4a2b'], ['r', 0, 5, 100, 22, '#ece4d2'], ['r', 7, 8, 39, 15, '#ffffff', 0.28], ['r', 54, 8, 39, 15, '#ffffff', 0.28], ['l', 26, 9, 26, 22, 'rgba(90,70,40,0.12)', 1.5], ['l', 74, 9, 74, 22, 'rgba(90,70,40,0.12)', 1.5], ['r', 0, 27, 100, 6, '#fbf8f0'], ['l', 0, 33, 100, 33, 'rgba(90,70,40,0.25)', 1.5], ['r', 0, 33, 100, 9, '#6fae96'], ['l', 0, 42, 100, 42, '#3f7a64', 2.5], ['l', 0, 43.5, 100, 43.5, 'rgba(255,255,255,0.35)', 1.5], ['l', 4, 42, 4, 100, 'rgba(40,80,64,0.35)', 2.5], ['l', 96, 42, 96, 100, 'rgba(40,80,64,0.35)', 2.5], ['l', 18, 56, 46, 64, 'rgba(40,80,64,0.25)', 2], ['l', 58, 72, 84, 64, 'rgba(40,80,64,0.25)', 2], ['l', 22, 84, 52, 88, 'rgba(255,255,255,0.25)', 2]]
  },
  parking: {
    base: '#4b4a47',
    radius: 0,
    shapes: [['r', 0, 0, 3.5, 100, PAPER_WHITE], ['r', 96.5, 0, 3.5, 100, PAPER_WHITE], ['r', 17, 11, 66, 78, '#b5382c', 0.3], ['r', 25, 27, 50, 15, '#263038', 0.25], ['r', 27, 44, 46, 20, '#c8493c', 0.12], ['r', 27, 66, 46, 10, '#263038', 0.25], ['r', 20, 13, 14, 4, '#f6e7a8', 0.5], ['r', 66, 13, 14, 4, '#f6e7a8', 0.5]]
  },
  studio: {
    base: '#d9c3a0',
    radius: 0,
    shapes: [['r', 6, 6, 34, 40, '#ece4d2', 0.06], ['r', 9, 8, 28, 9, '#ffffff', 0.3], ['r', 6, 30, 34, 16, '#6fae96', 0.05], ['r', 56, 7, 38, 15, '#8fa9b5', 0.2], ['r', 52, 30, 42, 26, '#c96a52', 0.06], ['c', 73, 43, 7, '#8d6f5a'], ['r', 6, 78, 52, 16, '#b9ac98'], ['r', 12, 82, 12, 8, '#dfe6ea', 0.25], ['c', 44, 86, 3, '#4c453a'], ['r', 66, 66, 28, 28, '#cfd9de'], ['s', 66, 66, 28, 28, '#8a8170', 2], ['s', 1, 1, 98, 98, '#4c453a', 4]]
  },
  billboard: {
    base: PAPER_WHITE,
    radius: 0,
    shapes: [['r', 2, 6, 30, 88, '#2c7d5c'], ['c', 17, 50, 26, '#e9b872'], ['l', 38, 32, 92, 32, '#2c2721', 12], ['l', 38, 58, 80, 58, '#8a8170', 7], ['l', 38, 76, 66, 76, '#8a8170', 7], ['s', 0.6, 2, 98.8, 96, '#3a3a38', 6]]
  },
  cinema: {
    base: '#1c1719',
    radius: 0,
    shapes: [['r', 13, 9, 74, 52, '#eef1f4'], ['r', 13, 9, 74, 52, 'rgba(160,190,220,0.18)'], ['l', 13, 61, 87, 61, 'rgba(0,0,0,0.25)', 2], ['r', 0, 0, 15, 74, '#8f2a25'], ['r', 85, 0, 15, 74, '#8f2a25'], ['l', 3.5, 0, 4.5, 74, 'rgba(0,0,0,0.22)', 3], ['l', 8, 0, 9.5, 74, 'rgba(0,0,0,0.22)', 3], ['l', 12, 0, 13.5, 74, 'rgba(255,255,255,0.12)', 2], ['l', 96.5, 0, 95.5, 74, 'rgba(0,0,0,0.22)', 3], ['l', 92, 0, 90.5, 74, 'rgba(0,0,0,0.22)', 3], ['l', 88, 0, 86.5, 74, 'rgba(255,255,255,0.12)', 2], ['r', 0, 0, 100, 7, '#7a221e'], ['r', 3, 78, 8.5, 9, '#5e1d1a', 0.4], ['r', 13, 78, 8.5, 9, '#5e1d1a', 0.4], ['r', 23, 78, 8.5, 9, '#5e1d1a', 0.4], ['r', 33, 78, 8.5, 9, '#5e1d1a', 0.4], ['r', 43, 78, 8.5, 9, '#5e1d1a', 0.4], ['r', 53, 78, 8.5, 9, '#5e1d1a', 0.4], ['r', 63, 78, 8.5, 9, '#5e1d1a', 0.4], ['r', 73, 78, 8.5, 9, '#5e1d1a', 0.4], ['r', 83, 78, 8.5, 9, '#5e1d1a', 0.4], ['r', 8, 89, 8.5, 9, '#4d1715', 0.4], ['r', 18, 89, 8.5, 9, '#4d1715', 0.4], ['r', 28, 89, 8.5, 9, '#4d1715', 0.4], ['r', 38, 89, 8.5, 9, '#4d1715', 0.4], ['r', 48, 89, 8.5, 9, '#4d1715', 0.4], ['r', 58, 89, 8.5, 9, '#4d1715', 0.4], ['r', 68, 89, 8.5, 9, '#4d1715', 0.4], ['r', 78, 89, 8.5, 9, '#4d1715', 0.4], ['r', 88, 89, 8.5, 9, '#4d1715', 0.4]]
  },
  tennis: {
    base: '#2f6fa3',
    radius: 0,
    shapes: [['s', 0.8, 1.6, 98.4, 96.8, '#ffffff', 3], ['l', 0, 12.5, 100, 12.5, '#ffffff', 2], ['l', 0, 87.5, 100, 87.5, '#ffffff', 2], ['l', 23, 12.5, 23, 87.5, '#ffffff', 2], ['l', 77, 12.5, 77, 87.5, '#ffffff', 2], ['l', 23, 50, 77, 50, '#ffffff', 2], ['l', 50, 0, 50, 100, '#ffffff', 4]]
  },
  basketball: {
    base: '#dba968',
    radius: 0,
    shapes: [['r', 0, 34, 19, 32, '#2c7d5c'], ['r', 81, 34, 19, 32, '#2c7d5c'], ['c', 50, 50, 12, '#2c7d5c'], ['c', 50, 50, 10.5, '#dba968'], ['s', 0.8, 1.4, 98.4, 97.2, '#ffffff', 3], ['l', 50, 0, 50, 100, '#ffffff', 2.5], ['o', 19, 50, 11, '#ffffff', 2.5], ['o', 81, 50, 11, '#ffffff', 2.5]]
  },
  pool: {
    base: '#39a7cb',
    radius: 0,
    shapes: [['l', 0, 12.5, 100, 12.5, '#f4f4f4', 3, [5, 4]], ['l', 0, 25, 100, 25, '#e2574c', 3, [5, 4]], ['l', 0, 37.5, 100, 37.5, '#f4f4f4', 3, [5, 4]], ['l', 0, 50, 100, 50, '#e2574c', 3, [5, 4]], ['l', 0, 62.5, 100, 62.5, '#f4f4f4', 3, [5, 4]], ['l', 0, 75, 100, 75, '#e2574c', 3, [5, 4]], ['l', 0, 87.5, 100, 87.5, '#f4f4f4', 3, [5, 4]], ['s', 0.6, 1.2, 98.8, 97.6, '#e9e2d0', 5]]
  },
  football: {
    base: '#3f8f4f',
    radius: 0,
    shapes: [['r', 10, 0, 10, 100, '#49994f'], ['r', 30, 0, 10, 100, '#49994f'], ['r', 50, 0, 10, 100, '#49994f'], ['r', 70, 0, 10, 100, '#49994f'], ['r', 90, 0, 10, 100, '#49994f'], ['s', 1, 1.5, 98, 97, '#ffffff', 2.5], ['l', 50, 1.5, 50, 98.5, '#ffffff', 2.5], ['o', 50, 50, 13.5, '#ffffff', 2.5], ['s', 1, 20.4, 15.7, 59.2, '#ffffff', 2.5], ['s', 83.3, 20.4, 15.7, 59.2, '#ffffff', 2.5], ['s', 1, 36.5, 5.2, 27, '#ffffff', 2.5], ['s', 93.8, 36.5, 5.2, 27, '#ffffff', 2.5]]
  },
  city_block: {
    base: '#6f6a60',
    radius: 0,
    shapes: [['r', 1, 4, 8, 42, '#c9bda8'], ['r', 10, 4, 6, 42, '#a15e49'], ['r', 17, 4, 10, 42, '#d5cab6'], ['r', 28, 4, 7, 42, '#8d6f5a'], ['r', 36, 4, 9, 42, '#b9ac98'], ['r', 46, 4, 6, 42, '#7d8b8f'], ['r', 53, 4, 11, 42, '#c9bda8'], ['r', 65, 4, 7, 42, '#a15e49'], ['r', 73, 4, 9, 42, '#d5cab6'], ['r', 83, 4, 6, 42, '#8d6f5a'], ['r', 90, 4, 9, 42, '#b9ac98'], ['r', 1, 54, 10, 42, '#8d6f5a'], ['r', 12, 54, 7, 42, '#d5cab6'], ['r', 20, 54, 9, 42, '#7d8b8f'], ['r', 30, 54, 6, 42, '#c9bda8'], ['r', 37, 54, 11, 42, '#a15e49'], ['r', 49, 54, 8, 42, '#b9ac98'], ['r', 58, 54, 6, 42, '#d5cab6'], ['r', 65, 54, 10, 42, '#8d6f5a'], ['r', 76, 54, 8, 42, '#c9bda8'], ['r', 85, 54, 14, 42, '#7d8b8f'], ['c', 5, 50, 3.2, '#5c9a63'], ['c', 16, 50, 3.2, '#5c9a63'], ['c', 27, 50, 3.2, '#5c9a63'], ['c', 38, 50, 3.2, '#5c9a63'], ['c', 49, 50, 3.2, '#5c9a63'], ['c', 60, 50, 3.2, '#5c9a63'], ['c', 71, 50, 3.2, '#5c9a63'], ['c', 82, 50, 3.2, '#5c9a63'], ['c', 93, 50, 3.2, '#5c9a63']]
  },
  vatican: {
    base: '#cdbf9c',
    radius: 0.08,
    shapes: [['r', 3, 3, 30, 36, '#5c9a63', 0.15], ['r', 67, 3, 30, 36, '#5c9a63', 0.15], ['e', 18, 18, 7, 6, '#74ad6e'], ['e', 82, 22, 8, 6, '#74ad6e'], ['r', 37, 4, 26, 24, '#b9a57f'], ['r', 31, 10, 38, 10, '#b9a57f'], ['c', 50, 15, 8.5, '#9c8a64'], ['c', 50, 15, 5.5, '#c8b68e'], ['c', 50, 15, 1.6, '#8a7650'], ['r', 33, 28, 34, 4, '#a8956d'], ['p', [35, 32, 65, 32, 61, 44, 39, 44], '#e6dcc2'], ['l', 35, 32, 39, 44, '#9c8a64', 3], ['l', 65, 32, 61, 44, '#9c8a64', 3], ['e', 50, 63, 37, 21, '#9c8a64'], ['e', 50, 63, 32, 17, '#e6dcc2'], ['r', 40, 40, 20, 8, '#e6dcc2'], ['r', 43, 80, 14, 7, '#cdbf9c'], ['r', 44, 82, 12, 18, '#bfb08a'], ['l', 26, 63, 74, 63, 'rgba(120,100,70,0.18)', 1.5], ['c', 50, 63, 1.8, '#6b5a3a'], ['c', 37, 63, 2.2, '#8fa9b5'], ['c', 63, 63, 2.2, '#8fa9b5'], ['s', 1.5, 1.5, 97, 97, '#8a6b3d', 2.5]]
  },
  central_park: {
    base: '#4f9457',
    radius: 0,
    shapes: [['e', 62, 50, 9, 34, '#3d8fc0'], ['e', 30, 56, 5, 18, '#3d8fc0'], ['e', 46, 50, 5, 27, '#7fbf6a'], ['e', 12, 50, 4, 22, '#7fbf6a'], ['l', 22, 0, 24, 100, 'rgba(244,236,210,0.6)', 5], ['l', 76, 0, 78, 100, 'rgba(244,236,210,0.6)', 5], ['l', 0, 30, 100, 64, 'rgba(244,236,210,0.35)', 3], ['s', 0.2, 1, 99.6, 98, '#3a3a38', 5]]
  }
}

// ARTWORK_MIN is the short side, in pixels, below which a rung is drawn as
// its base color and silhouette alone.
const ARTWORK_MIN = 12

// ANTLERS is the Caribou mark (wallet/ios/icon/appicon.svg) as a polygon, in
// hundredths of its half width.
const ANTLERS = [-100, -3, -98, -13, -95, -15, -91, -14, -89, -11, -87, 4, -82, 11, -72, 19, -68, 19, -66, 17, -70, 3, -88, -24, -91, -39, -88, -52, -84, -61, -77, -70, -70, -71, -67, -68, -67, -65, -74, -55, -77, -45, -77, -34, -74, -26, -72, -25, -59, -44, -52, -47, -49, -45, -48, -41, -59, -25, -60, -13, -43, -26, -38, -26, -34, -22, -36, -18, -49, -5, -53, 4, -52, 17, -47, 29, -44, 30, -38, 5, -32, 2, -28, 6, -31, 27, -30, 38, -25, 40, -21, 21, -16, 19, -12, 21, -13, 40, -11, 49, -8, 51, 7, 51, 10, 49, 13, 42, 12, 21, 13, 20, 18, 19, 21, 21, 26, 40, 29, 37, 31, 28, 28, 5, 30, 3, 34, 2, 38, 5, 44, 30, 48, 27, 52, 14, 53, 4, 48, -6, 35, -18, 34, -23, 37, -26, 43, -26, 60, -13, 59, -24, 48, -40, 48, -44, 52, -47, 56, -46, 62, -41, 72, -25, 74, -26, 77, -34, 78, -45, 75, -52, 67, -66, 68, -70, 73, -72, 79, -68, 87, -55, 90, -42, 90, -34, 87, -21, 69, 5, 66, 18, 68, 19, 73, 18, 83, 10, 88, 0, 89, -11, 91, -14, 95, -15, 98, -13, 100, -2, 95, 15, 81, 30, 36, 53, 13, 70, 1, 72, -11, 71, -37, 53, -80, 31, -95, 16, -98, 8]

// COIN_DETAIL_RADIUS is the face radius, in pixels, from which a coin shows
// its beads and lettering.
export const COIN_DETAIL_RADIUS = 22

// STAMP_FONT is the face of the stamps on the coin and the bars.
const STAMP_FONT = 'Inter, system-ui, sans-serif'

/*
 * Drawing
 */

type Ctx = CanvasRenderingContext2D
type Vec3 = [number, number, number]

// Surface is an offscreen canvas: an HTMLCanvasElement in a browser, or a
// stand-in under test.
export interface Surface {
  width: number
  height: number
  getContext: (id: '2d') => Ctx | null
}

export type SurfaceFactory = () => Surface

function defaultSurface (): Surface {
  return document.createElement('canvas') as unknown as Surface
}

// image passes a surface to drawImage.
function image (s: Surface): CanvasImageSource {
  return s as unknown as CanvasImageSource
}

interface Extent {
  top: number
  bottom: number
}

// BAR_KINDS fill along their length; the round objects fill from the bottom.
function isBar (kind: SolidKindID): boolean {
  return kind === 'bar' || kind === 'vault'
}

interface Sprites {
  key: string
  m: number
  W: number
  H: number
  full: Surface
  bare: Surface
  slot: Surface
  top: number
  bottom: number
}

interface Stage {
  key: string
  base: Surface
  mask: Surface
}

// LEAF_CACHE is how many leaf textures a GoldArtist keeps.
const LEAF_CACHE = 4

// GoldArtist draws scenes and keeps what is rendered once per size: up to
// LEAF_CACHE leaf textures, one set of object sprites and one laid-out tray.
// One artist serves one canvas.
export class GoldArtist {
  private readonly makeSurface: SurfaceFactory
  private leaves: Array<{ key: string, s: Surface }> = []
  private kept: Sprites | null = null
  private staged: Stage | null = null
  private flash: Surface | null = null

  constructor (makeSurface: SurfaceFactory = defaultSurface) {
    this.makeSurface = makeSurface
  }

  // surface makes an offscreen canvas of w by h CSS pixels at pixel ratio q,
  // with its context scaled to CSS pixels.
  private surface (w: number, h: number, q: number): [Surface, Ctx] {
    const s = this.makeSurface()
    s.width = Math.max(1, Math.ceil(w * q))
    s.height = Math.max(1, Math.ceil(h * q))
    const ctx = s.getContext('2d')
    if (!ctx) throw new Error('no 2d context')
    ctx.scale(q, q)
    return [s, ctx]
  }

  // paint draws a scene on ctx, which is already scaled to CSS pixels, over
  // W by H pixels. glint, from 0 to 1, is the position of the light crossing
  // the gold, or null for none.
  paint (ctx: Ctx, W: number, H: number, q: number, scene: GoldScene, glint: number | null): void {
    ctx.clearRect(0, 0, W, H)
    if (W < 1 || H < 1) return
    if (scene.mode === 'solid') {
      this.solid(ctx, W, H, q, scene.kind, finite(scene.count), scene.slots, glint)
      return
    }
    const idx = Math.max(0, Math.min(rungs.length - 1, Math.round(scene.rung)))
    const ratio = Math.max(0, finite(scene.ratio))
    if (scene.mode === 'leaf' && ratio >= 1) {
      if (ratio <= MAX_IMPRESSIONS) this.sheetScene(ctx, W, H, q, idx, ratio, glint)
      else this.bigSheetScene(ctx, W, H, q, idx, ratio, glint)
      return
    }
    this.gildScene(ctx, W, H, q, idx, ratio, glint)
  }

  // sheetScene lays the leaf as object-sized cells: the object on the first,
  // its impression on each further whole one, and the leftover.
  private sheetScene (ctx: Ctx, W: number, H: number, q: number, idx: number, ratio: number, glint: number | null): void {
    const rung = rungs[idx]
    const art = rungArt[rung.id]
    const base = H - PAD - BASE_LIFT
    const L = sheetLayout(ratio, rung.w, rung.h, W - PAD * 2, H - PAD * 2 - BASE_LIFT)
    const cw = rung.w * L.k
    const ch = rung.h * L.k
    const seed = idx + 7
    const edge = sheetCorners(PAD, base, cw, ch, L)
    const amp = waveAmp(cw, ch)
    const m = cellMargin(cw, ch)
    const cells = impressionCells(L)
    this.laySheet(ctx, q, edge, seed, amp, PAD - 5, base - L.hc * ch - 5, L.wc * cw + 10, L.hc * ch + 10, tileSize(cw, ch), glint, () => {
      for (const c of cells) {
        this.gilded(ctx, art, PAD + c.col * cw + m, base - (c.row + 1) * ch + m, cw - m * 2, ch - m * 2)
      }
    })
    this.lying(ctx, q, art, PAD + m, base - ch + m, cw - m * 2, ch - m * 2, 8, 2, 3)
  }

  // bigSheetScene draws one sheet shaped to fill the drawing with the object
  // small in its corner.
  private bigSheetScene (ctx: Ctx, W: number, H: number, q: number, idx: number, ratio: number, glint: number | null): void {
    const rung = rungs[idx]
    const art = rungArt[rung.id]
    const base = H - PAD - BASE_LIFT
    const S = bigSheet(ratio, rung.w, rung.h, W - PAD * 2, H - PAD * 2 - BASE_LIFT)
    const seed = idx + 7
    const edge = [PAD, base - S.fh, PAD + S.fw, base - S.fh, PAD + S.fw, base, PAD, base]
    this.laySheet(ctx, q, edge, seed, 2.2, PAD - 5, base - S.fh - 5, S.fw + 10, S.fh + 10, 32, glint, null)
    this.keyed(ctx, q, art, PAD + 5, base - 5 - S.oh, S.ow, S.oh)
  }

  // keyed draws an object small on the leaf, with a light keyline so it
  // reads against the gold.
  private keyed (ctx: Ctx, q: number, art: RungArt, x: number, y: number, w: number, h: number): void {
    this.lying(ctx, q, art, x, y, w, h, 4, 1, 1.5)
    ctx.save()
    ctx.strokeStyle = 'rgba(255, 252, 238, 0.9)'
    ctx.lineWidth = 1
    outline(ctx, art, x - 0.5, y - 0.5, w + 1, h + 1)
    ctx.stroke()
    ctx.restore()
  }

  // laySheet draws a sheet of leaf inside a waved outline: its shadow, the
  // texture over the box x, y, w, h, any marks pressed into it, and its lip.
  private laySheet (ctx: Ctx, q: number, edge: number[], seed: number, amp: number, x: number, y: number, w: number, h: number, tile: number, glint: number | null, marks: (() => void) | null): void {
    const outline = wavyPoints(edge, seed, amp)
    // A soft drop shadow, and a tight contact shadow that separates the edge
    // from a light surface.
    for (const [color, blur, dy] of [['rgba(0, 0, 0, 0.55)', 14, 4], ['rgba(40, 24, 0, 0.5)', 3, 1.5]] as Array<[string, number, number]>) {
      ctx.save()
      shadow(ctx, q, color, blur, 0, dy)
      ctx.fillStyle = '#b8902e'
      smooth(ctx, outline, 0, 0, 1, 1)
      ctx.fill()
      ctx.restore()
    }
    ctx.save()
    smooth(ctx, outline, 0, 0, 1, 1)
    ctx.clip()
    this.gold(ctx, q, x, y, w, h, tile, seed, glint)
    if (marks) marks()
    burnishEdge(ctx, outline)
    ctx.restore()
    lip(ctx, outline)
  }

  // lying draws a rung's object resting on the leaf, with the shadow it
  // casts.
  private lying (ctx: Ctx, q: number, art: RungArt, x: number, y: number, w: number, h: number, blur: number, dx: number, dy: number): void {
    ctx.save()
    shadow(ctx, q, 'rgba(50, 30, 0, 0.55)', blur, dx, dy)
    ctx.fillStyle = art.base
    outline(ctx, art, x, y, w, h)
    ctx.fill()
    ctx.restore()
    drawRung(ctx, art, x, y, w, h)
  }

  // gildScene draws the object to fill the drawing, gilded from the bottom to
  // the fraction f behind one waved working edge.
  private gildScene (ctx: Ctx, W: number, H: number, q: number, idx: number, ratio: number, glint: number | null): void {
    const rung = rungs[idx]
    const art = rungArt[rung.id]
    const f = Math.min(1, ratio)
    const base = H - PAD - BASE_LIFT
    const k = Math.min((W - PAD * 2) / rung.w, (H - PAD * 2 - BASE_LIFT) / rung.h)
    const ow = rung.w * k
    const oh = rung.h * k
    const ox = PAD
    const oy = base - oh
    const seed = idx + 7
    ctx.save()
    shadow(ctx, q, 'rgba(0, 0, 0, 0.5)', 12, 0, 4)
    ctx.fillStyle = art.base
    outline(ctx, art, ox, oy, ow, oh)
    ctx.fill()
    ctx.restore()
    drawRung(ctx, art, ox, oy, ow, oh)
    if (f <= GILD_MIN) return
    const amp = waveAmp(ow, oh)
    const reach = amp * 3 + 2
    const top = gildTop(f, oy, oh, reach)
    const edge = wavyPoints([ox - reach, top, ox + ow + reach, top, ox + ow + reach, oy + oh + reach, ox - reach, oy + oh + reach], seed, amp)
    ctx.save()
    outline(ctx, art, ox, oy, ow, oh)
    ctx.clip()
    smooth(ctx, edge, 0, 0, 1, 1)
    ctx.clip()
    this.gold(ctx, q, ox, oy, ow, oh, tileSize(ow, oh), seed, glint)
    pressThrough(ctx, art, ox, oy, ow, oh)
    ctx.restore()
    ctx.save()
    outline(ctx, art, ox, oy, ow, oh)
    ctx.clip()
    lip(ctx, edge)
    ctx.restore()
  }

  // gilded draws an object as it would look under leaf: the leaf's own color
  // with the object's form pressed through, and a lit edge over a dark one.
  private gilded (ctx: Ctx, art: RungArt, x: number, y: number, w: number, h: number): void {
    pressThrough(ctx, art, x, y, w, h)
    ctx.save()
    ctx.lineWidth = 1
    ctx.strokeStyle = 'rgba(96, 64, 10, 0.55)'
    outline(ctx, art, x + 0.5, y + 0.5, w - 1, h - 1)
    ctx.stroke()
    ctx.strokeStyle = 'rgba(255, 246, 214, 0.5)'
    outline(ctx, art, x + 1.5, y + 1.5, w - 3, h - 3)
    ctx.stroke()
    ctx.restore()
  }

  // gold lays leaf over the current clip inside x, y, w, h, with the glint.
  private gold (ctx: Ctx, q: number, x: number, y: number, w: number, h: number, tile: number, seed: number, glint: number | null): void {
    ctx.drawImage(image(this.leaf(w, h, tile, seed, q)), x, y, w, h)
    if (glint === null) return
    const band = Math.max(18, w * 0.22)
    const gx = x - band + (w + band * 2) * glint
    const g = ctx.createLinearGradient(gx - band, y, gx + band, y + h * 0.35)
    g.addColorStop(0, 'rgba(255, 252, 238, 0)')
    g.addColorStop(0.5, 'rgba(255, 252, 238, 0.6)')
    g.addColorStop(1, 'rgba(255, 252, 238, 0)')
    ctx.fillStyle = g
    ctx.fillRect(x, y, w, h)
  }

  // leaf renders a w by h piece of gilding once and keeps it. Real leaf is
  // laid in rows of squares, each lapping the last, so the ground is many
  // leaves of almost one tone. Each row is shifted by a part of a leaf and
  // each leaf sits a little high or low, so no seam runs straight past one
  // leaf, and the seams show only as faint broken laps. The metal comes from
  // what lies over the leaves: mottling at a scale larger than a leaf, short
  // hairline wrinkles that catch the light on one side, a fine grain, and a
  // broad diagonal sheen with a bright band, as a burnished surface reflects
  // a window.
  private leaf (w: number, h: number, tile: number, seed: number, q: number): Surface {
    const key = [w.toFixed(1), h.toFixed(1), tile.toFixed(2), seed, q].join('|')
    const hit = this.leaves.find(l => l.key === key)
    if (hit) return hit.s
    const [s, ctx] = this.surface(w, h, q)
    const r = rnd(seed)
    ctx.fillStyle = 'hsl(44, 80%, 52%)'
    ctx.fillRect(0, 0, w, h)
    const rows = Math.ceil(h / tile)
    const jit = () => (r() - 0.5) * tile * 0.06
    for (let row = 0; row < rows; row++) {
      const shift = -r() * tile
      const cols = Math.ceil((w - shift) / tile)
      for (let col = 0; col < cols; col++) {
        // One leaf, a little out of square and lapping its neighbors.
        const x0 = shift + col * tile
        const y1 = h - row * tile + (r() - 0.5) * tile * 0.3
        const lap = 1 + r() * 2
        const pts: Array<[number, number]> = [[x0 + jit(), y1 + jit()], [x0 + tile + lap + jit(), y1 + jit()], [x0 + tile + lap + jit(), y1 - tile - lap + jit()], [x0 + jit(), y1 - tile - lap + jit()]]
        ctx.save()
        ctx.beginPath()
        for (const p of pts) ctx.lineTo(p[0], p[1])
        ctx.closePath()
        ctx.clip()
        // Leaves differ by under one percent of lightness.
        ctx.fillStyle = `hsla(${(43.7 + r() * 0.6).toFixed(2)}, ${(79.5 + r()).toFixed(2)}%, ${(51.6 + r() * 0.8).toFixed(2)}%, 0.9)`
        ctx.fillRect(x0 - tile, y1 - tile * 2, tile * 3, tile * 3)
        // Each leaf catches the light at its own angle, faintly.
        const a = r() * Math.PI * 2
        const gx = Math.cos(a) * tile * 0.7
        const gy = Math.sin(a) * tile * 0.7
        const g = ctx.createLinearGradient(x0 + tile / 2 - gx, y1 - tile / 2 - gy, x0 + tile / 2 + gx, y1 - tile / 2 + gy)
        g.addColorStop(0, 'rgba(255, 247, 214, 0.025)')
        g.addColorStop(1, 'rgba(98, 62, 6, 0.02)')
        ctx.fillStyle = g
        ctx.fillRect(x0 - tile, y1 - tile * 2, tile * 3, tile * 3)
        ctx.restore()
        // The lap along its top and right edges, broken where it lies flat.
        ctx.lineWidth = 0.7
        for (const [dx, dy, tone] of [[0, 0, 'rgba(104, 68, 8, 0.08)'], [-0.9, 0.9, 'rgba(255, 250, 226, 0.11)']] as Array<[number, number, string]>) {
          ctx.strokeStyle = tone
          ctx.setLineDash([tile * (0.15 + r() * 0.5), tile * (0.15 + r() * 0.5)])
          ctx.lineDashOffset = r() * tile
          ctx.beginPath()
          ctx.moveTo(pts[3][0] + dx, pts[3][1] + dy)
          ctx.lineTo(pts[2][0] + dx, pts[2][1] + dy)
          ctx.lineTo(pts[1][0] + dx, pts[1][1] + dy)
          ctx.stroke()
        }
        ctx.setLineDash([])
      }
    }
    // Mottling: broad soft patches, lighter and darker, larger than a leaf so
    // they cross its seams.
    const patches = Math.round(w * h / (tile * tile) * 0.9) + 4
    for (let i = 0; i < patches; i++) {
      const px = r() * w
      const py = r() * h
      const pr = tile * (0.8 + r() * 1.8)
      const g = ctx.createRadialGradient(px, py, 0, px, py, pr)
      const light = r() < 0.55
      g.addColorStop(0, light ? 'rgba(255, 238, 170, 0.2)' : 'rgba(120, 70, 0, 0.16)')
      g.addColorStop(1, light ? 'rgba(255, 238, 170, 0)' : 'rgba(120, 70, 0, 0)')
      ctx.fillStyle = g
      ctx.fillRect(px - pr, py - pr, pr * 2, pr * 2)
    }
    // Hairline wrinkles: a short ridge, lit on the side toward the light and
    // shaded on the other.
    ctx.lineWidth = 0.6
    ctx.lineCap = 'round'
    const wrinkles = Math.round(w * h / 700)
    for (let i = 0; i < wrinkles; i++) {
      let px = r() * w
      let py = r() * h
      let a = r() * Math.PI * 2
      const steps = 2 + Math.floor(r() * 4)
      const len = tile * (0.06 + r() * r() * 0.22)
      const line: Array<[number, number]> = [[px, py]]
      for (let k = 0; k < steps; k++) {
        a += (r() - 0.5) * 0.7
        px += Math.cos(a) * len
        py += Math.sin(a) * len
        line.push([px, py])
      }
      const depth = 0.06 + r() * 0.1
      for (const [d, tone] of [[0.7, `rgba(110, 64, 0, ${depth.toFixed(3)})`], [0, `rgba(255, 250, 222, ${(depth * 2.4).toFixed(3)})`]] as Array<[number, string]>) {
        ctx.strokeStyle = tone
        ctx.beginPath()
        for (const p of line) ctx.lineTo(p[0] + d, p[1] + d)
        ctx.stroke()
      }
    }
    // Grain, and a few flecks where the leaf did not take.
    const grains = Math.min(16000, Math.round(w * h / 7))
    for (let i = 0; i < grains; i++) {
      ctx.fillStyle = r() < 0.5 ? 'rgba(255, 250, 225, 0.08)' : 'rgba(96, 56, 0, 0.07)'
      ctx.fillRect(r() * w, r() * h, 1, 1)
    }
    const flecks = Math.round(w * h / 5200)
    ctx.fillStyle = 'rgba(96, 60, 6, 0.3)'
    for (let i = 0; i < flecks; i++) {
      ctx.beginPath()
      ctx.ellipse(r() * w, r() * h, 0.5 + r() * 1.1, 0.4 + r() * 0.7, r() * Math.PI, 0, Math.PI * 2)
      ctx.fill()
    }
    // The broad sheen of a burnished surface: light at the upper left, a
    // bright band a third of the way across, and shade toward the lower
    // right. It is fixed; the glint is drawn over it.
    const sheen = ctx.createLinearGradient(0, 0, w, h)
    sheen.addColorStop(0, 'rgba(255, 248, 215, 0.32)')
    sheen.addColorStop(0.18, 'rgba(255, 248, 215, 0.04)')
    sheen.addColorStop(0.34, 'rgba(255, 251, 228, 0.46)')
    sheen.addColorStop(0.42, 'rgba(255, 248, 215, 0.1)')
    sheen.addColorStop(0.6, 'rgba(96, 54, 0, 0)')
    sheen.addColorStop(0.84, 'rgba(96, 54, 0, 0.18)')
    sheen.addColorStop(1, 'rgba(80, 44, 0, 0.34)')
    ctx.fillStyle = sheen
    ctx.fillRect(0, 0, w, h)
    this.leaves.push({ key, s })
    if (this.leaves.length > LEAF_CACHE) this.leaves.shift()
    return s
  }

  // piece draws one solid object in the cell x, y, w, h, with or without the
  // shadow it casts, and returns its top and bottom. A bar can be drawn cut
  // to a fraction of its length, as the part of the next bar a holding has.
  piece (ctx: Ctx, kind: SolidKindID, x: number, y: number, w: number, h: number, q: number, withShadow: boolean, length = 1): Extent {
    if (kind === 'ring') return ring(ctx, x + w / 2, y + h / 2, Math.min(w, h), withShadow)
    if (kind === 'coin') return coin(ctx, x + w / 2, y + h / 2, Math.min(w, h), withShadow)
    return bar(ctx, kind === 'vault', x, y, w, h, q, withShadow, length)
  }

  // sprites draws one object of a kind at a cell size once and keeps it: the
  // object with its shadow, its bare silhouette, and the empty slot a missing
  // object leaves pressed into the felt.
  private sprites (kind: SolidKindID, cw: number, ch: number, q: number): Sprites {
    const key = [kind, cw.toFixed(2), ch.toFixed(2), q].join('|')
    if (this.kept && this.kept.key === key) return this.kept
    const m = Math.ceil(Math.min(cw, ch) * 0.14)
    const W = cw + m * 2
    const H = ch + m * 2
    const [full, fx] = this.surface(W, H, q)
    const ext = this.piece(fx, kind, m, m, cw, ch, q, true)
    const [bare, bx] = this.surface(W, H, q)
    this.piece(bx, kind, m, m, cw, ch, q, false)
    const tint = (color: string): Surface => {
      const [c, x] = this.surface(W, H, q)
      x.drawImage(image(bare), 0, 0, W, H)
      x.globalCompositeOperation = 'source-in'
      x.fillStyle = color
      x.fillRect(0, 0, W, H)
      return c
    }
    // The slot is the object's shape pressed into the felt: the felt a little
    // darker inside, an inner shadow under its upper edge where the felt
    // falls away from the light, and a lit lower edge where it rises again.
    const press = Math.max(1, Math.min(cw, ch) * 0.05)
    const [slot, sx] = this.surface(W, H, q)
    sx.drawImage(image(tint('rgba(255, 255, 255, 0.2)')), 0, press * 0.6, W, H)
    sx.globalCompositeOperation = 'destination-out'
    sx.drawImage(image(bare), 0, 0, W, H)
    sx.globalCompositeOperation = 'source-over'
    sx.drawImage(image(tint('rgba(4, 22, 15, 0.2)')), 0, 0, W, H)
    const [rim, rx] = this.surface(W, H, q)
    rx.drawImage(image(tint('rgba(0, 0, 0, 0.42)')), 0, 0, W, H)
    rx.globalCompositeOperation = 'destination-out'
    rx.drawImage(image(bare), 0, press, W, H)
    sx.drawImage(image(rim), 0, 0, W, H)
    this.kept = { key, m, W, H, full, bare, slot, top: ext.top - m, bottom: ext.bottom - m }
    return this.kept
  }

  // stage lays out count objects on a felt tray of slots places and keeps the
  // drawing. Whole ones are drawn in full, the next fills from the bottom by
  // the leftover, and further slots are empty. mask holds the gold alone, for
  // the glint.
  private stage (W: number, H: number, q: number, kind: SolidKindID, count: number, slots: number): Stage {
    const key = [kind, count, slots, W, H, q].join('|')
    if (this.staged && this.staged.key === key) return this.staged
    const [base, ctx] = this.surface(W, H, q)
    const [mask, mx] = this.surface(W, H, q)
    const T = trayLayout(kind, slots, W, H)
    const { tx, ty, tw, th } = T
    // A count too large to lay out fills the tray, every slot whole.
    const fillCount = T.many ? T.slots : count
    // The tray: a walnut rim around pine felt.
    ctx.save()
    shadow(ctx, q, 'rgba(0, 0, 0, 0.55)', 14, 0, 4)
    const wood = ctx.createLinearGradient(tx, ty, tx, ty + th)
    wood.addColorStop(0, '#6f4b2a')
    wood.addColorStop(1, '#4a3019')
    ctx.fillStyle = wood
    box(ctx, tx, ty, tw, th, 8)
    ctx.fill()
    ctx.restore()
    ctx.strokeStyle = 'rgba(255, 226, 180, 0.22)'
    ctx.lineWidth = 1
    box(ctx, tx + 0.5, ty + 0.5, tw - 1, th - 1, 8)
    ctx.stroke()
    ctx.save()
    box(ctx, tx + 4, ty + 4, tw - 8, th - 8, 5)
    ctx.clip()
    const felt = ctx.createLinearGradient(tx, ty, tx + tw * 0.3, ty + th)
    felt.addColorStop(0, '#1c5440')
    felt.addColorStop(1, '#24674c')
    ctx.fillStyle = felt
    ctx.fillRect(tx, ty, tw, th)
    // The nap of the felt, then the shade the rim throws on it.
    const r = rnd(91)
    const flecks = Math.min(2400, Math.round(tw * th / 22))
    for (let i = 0; i < flecks; i++) {
      ctx.fillStyle = r() < 0.5 ? 'rgba(255, 255, 255, 0.035)' : 'rgba(0, 0, 0, 0.06)'
      ctx.fillRect(tx + r() * tw, ty + r() * th, 1.2, 1.2)
    }
    const shade = ctx.createLinearGradient(0, ty + 4, 0, ty + 16)
    shade.addColorStop(0, 'rgba(0, 0, 0, 0.4)')
    shade.addColorStop(1, 'rgba(0, 0, 0, 0)')
    ctx.fillStyle = shade
    ctx.fillRect(tx, ty + 4, tw, 12)
    ctx.restore()
    if (T.cw >= 1) {
      const sp = this.sprites(kind, T.cw, T.ch, q)
      for (let i = 0; i < T.slots; i++) {
        const x = T.gx + (i % T.cols) * T.cw - sp.m
        const y = T.gy + Math.floor(i / T.cols) * T.ch - sp.m
        const f = slotFill(fillCount, i)
        if (f >= SLOT_FULL) {
          ctx.drawImage(image(sp.full), x, y, sp.W, sp.H)
          mx.drawImage(image(sp.bare), x, y, sp.W, sp.H)
          continue
        }
        ctx.drawImage(image(sp.slot), x, y, sp.W, sp.H)
        if (f <= SLOT_EMPTY) continue
        if (isBar(kind)) {
          // A bar fills along its length, so the gold shown is in proportion
          // to the leftover.
          this.piece(ctx, kind, x + sp.m, y + sp.m, T.cw, T.ch, q, true, f)
          this.piece(mx, kind, x + sp.m, y + sp.m, T.cw, T.ch, q, false, f)
          continue
        }
        // A ring or coin fills from its foot to the leftover fraction of its
        // height.
        const level = y + sp.m + sp.bottom - (sp.bottom - sp.top) * f
        for (const [c, img] of [[ctx, sp.full], [mx, sp.bare]] as Array<[Ctx, Surface]>) {
          c.save()
          c.beginPath()
          c.rect(x, level, sp.W, sp.H)
          c.clip()
          c.drawImage(image(img), x, y, sp.W, sp.H)
          c.restore()
        }
      }
    }
    this.staged = { key, base, mask }
    return this.staged
  }

  // solid draws the tray of solid gold, and a glint that touches only the
  // gold.
  private solid (ctx: Ctx, W: number, H: number, q: number, kind: SolidKindID, count: number, slots: number, glint: number | null): void {
    const st = this.stage(W, H, q, kind, Math.max(0, count), slots)
    ctx.drawImage(image(st.base), 0, 0, W, H)
    if (glint === null) return
    if (!this.flash || this.flash.width !== st.mask.width || this.flash.height !== st.mask.height) {
      this.flash = this.makeSurface()
      this.flash.width = st.mask.width
      this.flash.height = st.mask.height
    }
    const fx = this.flash.getContext('2d')
    if (!fx) return
    fx.setTransform(q, 0, 0, q, 0, 0)
    fx.globalCompositeOperation = 'source-over'
    fx.clearRect(0, 0, W, H)
    fx.drawImage(image(st.mask), 0, 0, W, H)
    fx.globalCompositeOperation = 'source-in'
    const band = Math.max(30, W * 0.16)
    const gx = -band + (W + band * 2) * glint
    const g = fx.createLinearGradient(gx - band, 0, gx + band, H * 0.5)
    g.addColorStop(0, 'rgba(255, 253, 240, 0)')
    g.addColorStop(0.5, 'rgba(255, 253, 240, 0.7)')
    g.addColorStop(1, 'rgba(255, 253, 240, 0)')
    fx.fillStyle = g
    fx.fillRect(0, 0, W, H)
    ctx.drawImage(image(this.flash), 0, 0, W, H)
  }
}

function finite (v: number): number {
  return Number.isFinite(v) ? v : 0
}

// tileSize is the side of one leaf for a sheet of cw by ch cells: about a
// third of the cell, within 20 to 38 pixels.
function tileSize (cw: number, ch: number): number {
  return Math.max(20, Math.min(38, Math.min(cw, ch) / 3))
}

// waveAmp is the depth of a sheet's waved edge: 3.5% of its short side,
// within 1 to 2.4 pixels.
function waveAmp (cw: number, ch: number): number {
  return Math.max(1, Math.min(2.4, Math.min(cw, ch) * 0.035))
}

// cellMargin is the gap between an object or impression and its cell's
// edge.
function cellMargin (cw: number, ch: number): number {
  return Math.max(1.5, Math.min(cw, ch) * 0.04)
}

// shadow sets a drop shadow, scaling blur and offset to device pixels.
function shadow (ctx: Ctx, q: number, color: string, blur: number, dx: number, dy: number): void {
  ctx.shadowColor = color
  ctx.shadowBlur = blur * q
  ctx.shadowOffsetX = dx * q
  ctx.shadowOffsetY = dy * q
}

// box traces a rounded rectangle.
function box (ctx: Ctx, x: number, y: number, w: number, h: number, r: number): void {
  const rr = Math.max(0, Math.min(r, w / 2, h / 2))
  ctx.beginPath()
  ctx.moveTo(x + rr, y)
  ctx.lineTo(x + w - rr, y)
  ctx.arcTo(x + w, y, x + w, y + rr, rr)
  ctx.lineTo(x + w, y + h - rr)
  ctx.arcTo(x + w, y + h, x + w - rr, y + h, rr)
  ctx.lineTo(x + rr, y + h)
  ctx.arcTo(x, y + h, x, y + h - rr, rr)
  ctx.lineTo(x, y + rr)
  ctx.arcTo(x, y, x + rr, y, rr)
  ctx.closePath()
}

// smooth traces a closed curve through the midpoints of a polygon's sides.
// pts is a flat list of x, y pairs scaled by kx, ky from the origin ox, oy. A
// point given twice makes a corner.
function smooth (ctx: Ctx, pts: number[], ox: number, oy: number, kx: number, ky: number): void {
  const n = pts.length / 2
  ctx.beginPath()
  if (n < 2) return
  const at = (i: number): [number, number] => {
    const j = ((i % n) + n) % n
    return [ox + pts[j * 2] * kx, oy + pts[j * 2 + 1] * ky]
  }
  const a = at(n - 1)
  const b = at(0)
  ctx.moveTo((a[0] + b[0]) / 2, (a[1] + b[1]) / 2)
  for (let i = 0; i < n; i++) {
    const p = at(i)
    const nx = at(i + 1)
    ctx.quadraticCurveTo(p[0], p[1], (p[0] + nx[0]) / 2, (p[1] + nx[1]) / 2)
  }
  ctx.closePath()
}

// lip strokes a waved outline as the edge of the leaf: a crisp bright line
// over a dark rim, which holds the edge against a light surface as well as a
// dark one.
function lip (ctx: Ctx, pts: number[]): void {
  ctx.save()
  ctx.lineJoin = 'round'
  ctx.strokeStyle = 'rgba(64, 38, 0, 0.6)'
  ctx.lineWidth = 1.8
  smooth(ctx, pts, 0, 0, 1, 1)
  ctx.stroke()
  ctx.strokeStyle = 'rgba(255, 250, 226, 0.92)'
  ctx.lineWidth = 0.8
  smooth(ctx, pts, 0, 0, 1, 1)
  ctx.stroke()
  ctx.restore()
}

// burnishEdge darkens the leaf a little toward its edge, as burnished leaf
// does where the tool reaches it less. It strokes the outline inside the
// current clip in widening, fainter bands.
function burnishEdge (ctx: Ctx, pts: number[]): void {
  ctx.save()
  ctx.lineJoin = 'round'
  for (const [width, alpha] of [[16, 0.07], [8, 0.08], [3, 0.1]]) {
    ctx.strokeStyle = `rgba(96, 54, 0, ${alpha})`
    ctx.lineWidth = width
    smooth(ctx, pts, 0, 0, 1, 1)
    ctx.stroke()
  }
  ctx.restore()
}

// outline traces a rung's silhouette in the box x, y, w, h.
function outline (ctx: Ctx, art: RungArt, x: number, y: number, w: number, h: number): void {
  if (art.path) smooth(ctx, art.path, x, y, w / 100, h / 100)
  else box(ctx, x, y, w, h, art.radius * Math.min(w, h))
}

// IMPRESSION is the strength at which an object's form shows through leaf:
// strong enough that a gilded bed is still a bed, weak enough that it is
// still gold.
const IMPRESSION = 0.3

// pressThrough lays a rung's artwork over the gold in luminosity at
// IMPRESSION, so the object's form shows through the leaf as light and
// shade. The impressions on a sheet and the gilded part of a next goal use
// it alike.
function pressThrough (ctx: Ctx, art: RungArt, x: number, y: number, w: number, h: number): void {
  ctx.save()
  ctx.globalCompositeOperation = 'luminosity'
  ctx.globalAlpha = IMPRESSION
  drawRung(ctx, art, x, y, w, h)
  ctx.restore()
}

// drawRung draws a rung's artwork into the box x, y, w, h.
export function drawRung (ctx: Ctx, art: RungArt, x: number, y: number, w: number, h: number): void {
  const m = Math.min(w, h)
  const lw = (v: number) => Math.max(0.75, v * m / 100)
  const X = (v: number) => x + v / 100 * w
  const Y = (v: number) => y + v / 100 * h
  ctx.save()
  outline(ctx, art, x, y, w, h)
  ctx.clip()
  ctx.fillStyle = art.base
  ctx.fillRect(x, y, w, h)
  const shapes = m < ARTWORK_MIN ? [] : art.shapes
  for (const p of shapes) {
    ctx.setLineDash([])
    switch (p[0]) {
      case 'p':
        ctx.beginPath()
        for (let i = 0; i < p[1].length; i += 2) ctx.lineTo(X(p[1][i]), Y(p[1][i + 1]))
        ctx.closePath()
        ctx.fillStyle = p[2]
        ctx.fill()
        break
      case 't': {
        const [, cx, cy, r1, r2, n, stroke, w0] = p
        ctx.strokeStyle = stroke
        ctx.lineWidth = lw(w0)
        ctx.beginPath()
        for (let i = 0; i < n; i++) {
          const a = i / n * Math.PI * 2
          ctx.moveTo(X(cx) + Math.cos(a) * r1 / 100 * m, Y(cy) + Math.sin(a) * r1 / 100 * m)
          ctx.lineTo(X(cx) + Math.cos(a) * r2 / 100 * m, Y(cy) + Math.sin(a) * r2 / 100 * m)
        }
        ctx.stroke()
        break
      }
      case 'r': {
        const rw = p[3] / 100 * w
        const rh = p[4] / 100 * h
        ctx.fillStyle = p[5]
        box(ctx, X(p[1]), Y(p[2]), rw, rh, (p[6] ?? 0) * Math.min(rw, rh))
        ctx.fill()
        break
      }
      case 's':
        ctx.strokeStyle = p[5]
        ctx.lineWidth = lw(p[6])
        if (p[7]) ctx.setLineDash(p[7].map(d => d * m / 100))
        ctx.strokeRect(X(p[1]), Y(p[2]), p[3] / 100 * w, p[4] / 100 * h)
        break
      case 'c':
        ctx.beginPath()
        ctx.arc(X(p[1]), Y(p[2]), p[3] / 100 * m, 0, Math.PI * 2)
        ctx.fillStyle = p[4]
        ctx.fill()
        break
      case 'o':
        ctx.beginPath()
        ctx.arc(X(p[1]), Y(p[2]), p[3] / 100 * m, 0, Math.PI * 2)
        ctx.strokeStyle = p[4]
        ctx.lineWidth = lw(p[5])
        ctx.stroke()
        break
      case 'e':
        ctx.beginPath()
        ctx.ellipse(X(p[1]), Y(p[2]), p[3] / 100 * w, p[4] / 100 * h, 0, 0, Math.PI * 2)
        ctx.fillStyle = p[5]
        ctx.fill()
        break
      case 'l':
        ctx.strokeStyle = p[5]
        ctx.lineWidth = lw(p[6])
        if (p[7]) ctx.setLineDash(p[7].map(d => d * m / 100))
        ctx.beginPath()
        ctx.moveTo(X(p[1]), Y(p[2]))
        ctx.lineTo(X(p[3]), Y(p[4]))
        ctx.stroke()
        break
    }
  }
  ctx.restore()
}

/*
 * Solid gold objects
 */

// tone maps a brightness from 0 to 1 onto polished gold.
function tone (t: number): string {
  const s = [[0, 58, 36, 6], [0.2, 122, 84, 18], [0.45, 198, 150, 44], [0.68, 233, 196, 98], [0.86, 250, 230, 166], [1, 255, 252, 236]]
  const v = Math.max(0, Math.min(1, t))
  let i = 1
  while (i < s.length - 1 && v > s[i][0]) i++
  const a = s[i - 1]
  const b = s[i]
  const k = (v - a[0]) / (b[0] - a[0])
  const c = (j: number) => Math.round(a[j] + (b[j] - a[j]) * k)
  return `rgb(${c(1)},${c(2)},${c(3)})`
}

// shine is the brightness a polished face with unit normal n reflects toward
// the viewer in a studio: light overhead and to the left, a dark horizon, and
// a glow off the floor.
function shine (n: Vec3): number {
  const rx = 2 * n[2] * n[0]
  const ry = 2 * n[2] * n[1]
  const rz = 2 * n[2] * n[2] - 1
  const ease = (a: number, b: number, v: number) => {
    const t = Math.max(0, Math.min(1, (v - a) / (b - a)))
    return t * t * (3 - 2 * t)
  }
  const lobe = (x: number, y: number, z: number, p: number) => Math.pow(Math.max(0, rx * x + ry * y + rz * z), p)
  return 0.1 + 0.5 * ease(0.2, 0.7, ry) + 0.3 * ease(0.78, 0.96, ry) + 0.22 * ease(-0.15, -0.9, ry) +
    0.6 * lobe(-0.86, 0.3, 0.42, 4) + 0.6 * lobe(-0.48, 0.66, 0.58, 22) + 0.3 * lobe(0.8, 0.1, 0.59, 8)
}

// turner rotates a point about the vertical axis by yaw, then tips it toward
// the viewer by pitch. z points at the viewer.
function turner (yaw: number, pitch: number): (x: number, y: number, z: number) => Vec3 {
  const cy = Math.cos(yaw)
  const sy = Math.sin(yaw)
  const cp = Math.cos(pitch)
  const sp = Math.sin(pitch)
  return (x, y, z) => {
    const x1 = x * cy + z * sy
    const z1 = -x * sy + z * cy
    return [x1, y * cp - z1 * sp, y * sp + z1 * cp]
  }
}

// cast lays a soft shadow on the felt: an ellipse, darkest at its center.
function cast (ctx: Ctx, cx: number, cy: number, rx: number, ry: number, alpha: number): void {
  ctx.save()
  ctx.translate(cx, cy)
  ctx.scale(1, ry / rx)
  const g = ctx.createRadialGradient(0, 0, rx * 0.35, 0, 0, rx)
  g.addColorStop(0, `rgba(0, 0, 0, ${alpha})`)
  g.addColorStop(1, 'rgba(0, 0, 0, 0)')
  ctx.fillStyle = g
  ctx.beginPath()
  ctx.arc(0, 0, rx, 0, Math.PI * 2)
  ctx.fill()
  ctx.restore()
}

// ring draws a plain wedding band standing on its edge, turned so the inside
// of the band shows. The band is a mesh of small flat faces, each given the
// tone a polished surface would reflect, drawn back to front. s is the cell's
// side.
function ring (ctx: Ctx, cx: number, cy: number, s: number, withShadow: boolean): Extent {
  const k = s * 0.445
  const N = 168
  const M = 30
  const turn = turner(-0.74, 0.3)
  // The band's profile: domed on the outside, flatter against the finger.
  const round = (u: number, e: number) => Math.sign(u) * Math.pow(Math.abs(u), e)
  const grid: Vec3[][] = []
  for (let i = 0; i < N; i++) {
    const phi = i / N * Math.PI * 2
    const row: Vec3[] = []
    for (let j = 0; j < M; j++) {
      const psi = j / M * Math.PI * 2
      const e = Math.cos(psi) > 0 ? 0.92 : 0.6
      const rho = 0.88 + 0.09 * round(Math.cos(psi), e)
      row.push(turn(rho * Math.cos(phi), rho * Math.sin(phi), 0.235 * round(Math.sin(psi), e)))
    }
    grid.push(row)
  }
  const faces: Array<{ z: number, pts: Vec3[], t: number }> = []
  for (let i = 0; i < N; i++) {
    const mid = (i + 0.5) / N * Math.PI * 2
    const core = turn(0.88 * Math.cos(mid), 0.88 * Math.sin(mid), 0)
    for (let j = 0; j < M; j++) {
      const a = grid[i][j]
      const b = grid[(i + 1) % N][j]
      const c = grid[(i + 1) % N][(j + 1) % M]
      const d = grid[i][(j + 1) % M]
      const u = [c[0] - a[0], c[1] - a[1], c[2] - a[2]]
      const v = [d[0] - b[0], d[1] - b[1], d[2] - b[2]]
      const n = [u[1] * v[2] - u[2] * v[1], u[2] * v[0] - u[0] * v[2], u[0] * v[1] - u[1] * v[0]]
      const mp = [(a[0] + b[0] + c[0] + d[0]) / 4, (a[1] + b[1] + c[1] + d[1]) / 4, (a[2] + b[2] + c[2] + d[2]) / 4]
      const len = Math.hypot(n[0], n[1], n[2]) || 1
      const out = n[0] * (mp[0] - core[0]) + n[1] * (mp[1] - core[1]) + n[2] * (mp[2] - core[2]) < 0 ? -1 / len : 1 / len
      const unit: Vec3 = [n[0] * out, n[1] * out, n[2] * out]
      if (unit[2] <= 0) continue
      faces.push({ z: mp[2], pts: [a, b, c, d], t: shine(unit) })
    }
  }
  faces.sort((p, r) => p.z - r.z)
  if (withShadow) cast(ctx, cx + s * 0.07, cy + k * 0.93, s * 0.36, s * 0.085, 0.6)
  ctx.save()
  ctx.lineJoin = 'round'
  ctx.lineWidth = 0.6
  for (const f of faces) {
    const tn = tone(f.t)
    ctx.fillStyle = tn
    ctx.strokeStyle = tn
    ctx.beginPath()
    for (const p of f.pts) ctx.lineTo(cx + p[0] * k, cy - p[1] * k)
    ctx.closePath()
    ctx.fill()
    ctx.stroke()
  }
  ctx.restore()
  return { top: cy - k * 0.97, bottom: cy + k * 0.97 }
}

// relief presses a shape into a coin: a shadow below and to the right, a
// bright edge above and to the left, then the raised face.
function relief (ctx: Ctx, draw: () => void, d: number, face: CanvasGradient): void {
  ctx.save()
  ctx.translate(d, d)
  ctx.fillStyle = 'rgba(74, 46, 4, 0.75)'
  draw()
  ctx.translate(-d * 1.8, -d * 1.8)
  ctx.fillStyle = 'rgba(255, 253, 240, 0.9)'
  draw()
  ctx.translate(d * 0.8, d * 0.8)
  ctx.fillStyle = face
  draw()
  ctx.restore()
}

// coinFace draws the coin's face flat, centered on the origin with radius R:
// a raised rim, a ring of beads, the antlers in relief and the weight. Beads
// and lettering drop away below COIN_DETAIL_RADIUS.
function coinFace (ctx: Ctx, R: number): void {
  const TAU = Math.PI * 2
  // The face: a frosted rim around a darker, mirror-bright field.
  ctx.save()
  ctx.beginPath()
  ctx.arc(0, 0, R, 0, TAU)
  const frost = ctx.createLinearGradient(-R, -R, R, R)
  frost.addColorStop(0, '#fff3c6')
  frost.addColorStop(0.5, '#eccb72')
  frost.addColorStop(1, '#c79a36')
  ctx.fillStyle = frost
  ctx.fill()
  const fr = R * 0.895
  ctx.beginPath()
  ctx.arc(0, 0, fr, 0, TAU)
  if (typeof ctx.createConicGradient === 'function') {
    const field = ctx.createConicGradient(-Math.PI * 0.75, 0, 0)
    field.addColorStop(0, '#e9c668')
    field.addColorStop(0.14, '#c99b38')
    field.addColorStop(0.3, '#b58628')
    field.addColorStop(0.5, '#d9b150')
    field.addColorStop(0.68, '#b88a2b')
    field.addColorStop(0.86, '#c99b38')
    field.addColorStop(1, '#e9c668')
    ctx.fillStyle = field
  } else {
    ctx.fillStyle = '#c99b38'
  }
  ctx.fill()
  // The rim's inner wall: in shade toward the light, lit away from it.
  const wall = ctx.createLinearGradient(-fr, -fr, fr, fr)
  wall.addColorStop(0, 'rgba(70, 44, 4, 0.75)')
  wall.addColorStop(0.5, 'rgba(70, 44, 4, 0.2)')
  wall.addColorStop(1, 'rgba(255, 250, 226, 0.85)')
  ctx.strokeStyle = wall
  ctx.lineWidth = Math.max(0.7, R * 0.03)
  ctx.stroke()
  const lipGrad = ctx.createLinearGradient(-R, -R, R, R)
  lipGrad.addColorStop(0, 'rgba(255, 253, 240, 0.95)')
  lipGrad.addColorStop(0.5, 'rgba(255, 253, 240, 0.15)')
  lipGrad.addColorStop(1, 'rgba(84, 54, 6, 0.6)')
  ctx.strokeStyle = lipGrad
  const lipW = Math.max(0.7, R * 0.028)
  ctx.lineWidth = lipW
  ctx.beginPath()
  ctx.arc(0, 0, Math.max(0, R - lipW / 2), 0, TAU)
  ctx.stroke()
  const face = ctx.createLinearGradient(0, -R * 0.6, 0, R * 0.7)
  face.addColorStop(0, '#fff5cf')
  face.addColorStop(1, '#eccb74')
  const d = Math.max(0.45, R * 0.02)
  const detail = R >= COIN_DETAIL_RADIUS
  if (detail) {
    const beads = 40
    const br = Math.max(0.6, R * 0.027)
    relief(ctx, () => {
      ctx.beginPath()
      for (let i = 0; i < beads; i++) {
        const a = i / beads * TAU
        const bx = Math.cos(a) * fr * 0.9
        const by = Math.sin(a) * fr * 0.9
        ctx.moveTo(bx + br, by)
        ctx.arc(bx, by, br, 0, TAU)
      }
      ctx.fill()
    }, d * 0.6, face)
  }
  const hw = R * (detail ? 0.47 : 0.56)
  const ay = detail ? -R * 0.13 : 0
  relief(ctx, () => {
    smooth(ctx, ANTLERS, 0, ay, hw / 100, hw / 100)
    ctx.fill()
  }, d, face)
  if (detail) {
    ctx.font = `700 ${(R * 0.27).toFixed(2)}px ${STAMP_FONT}`
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    relief(ctx, () => ctx.fillText('1 oz', 0, R * 0.47), d * 0.8, face)
  }
  // A band of light across the upper left.
  ctx.beginPath()
  ctx.arc(0, 0, R, 0, TAU)
  ctx.clip()
  const band = ctx.createLinearGradient(-R, -R, R, R)
  band.addColorStop(0.2, 'rgba(255, 255, 255, 0)')
  band.addColorStop(0.33, 'rgba(255, 255, 255, 0.3)')
  band.addColorStop(0.4, 'rgba(255, 255, 255, 0.06)')
  band.addColorStop(0.5, 'rgba(255, 255, 255, 0)')
  ctx.fillStyle = band
  ctx.fillRect(-R, -R, R * 2, R * 2)
  ctx.restore()
}

// coinRadius is the face radius of a coin drawn in a cell of side s.
export function coinRadius (s: number): number {
  return s * 0.45
}

// coin draws a one-ounce bullion coin standing on its edge and turned like
// the ring, so the reeded edge shows beside the face.
function coin (ctx: Ctx, cx: number, cy: number, s: number, withShadow: boolean): Extent {
  const TAU = Math.PI * 2
  const k = coinRadius(s)
  const thick = 0.17
  const turn = turner(-0.66, 0.3)
  if (withShadow) cast(ctx, cx + s * 0.08, cy + k * 0.95, s * 0.36, s * 0.085, 0.6)
  // The edge: a strip of reeds around the half of the rim that faces out.
  const reeds = Math.max(20, Math.min(96, Math.round(k * 1.5)))
  const N = reeds * 2
  ctx.save()
  ctx.lineJoin = 'round'
  ctx.lineWidth = 0.5
  for (let i = 0; i < N; i++) {
    const a0 = i / N * TAU
    const a1 = (i + 1) / N * TAU
    const n = turn(Math.cos((a0 + a1) / 2), Math.sin((a0 + a1) / 2), 0)
    if (n[2] <= 0) continue
    const t = shine(n)
    const tn = tone(i % 2 === 1 ? t * 0.55 + 0.05 : t * 0.9 + 0.2)
    const quad = [turn(Math.cos(a0), Math.sin(a0), thick / 2), turn(Math.cos(a1), Math.sin(a1), thick / 2), turn(Math.cos(a1), Math.sin(a1), -thick / 2), turn(Math.cos(a0), Math.sin(a0), -thick / 2)]
    ctx.fillStyle = tn
    ctx.strokeStyle = tn
    ctx.beginPath()
    for (const p of quad) ctx.lineTo(cx + p[0] * k, cy - p[1] * k)
    ctx.closePath()
    ctx.fill()
    ctx.stroke()
  }
  ctx.restore()
  // The face, drawn flat and laid into the coin's plane.
  const u = turn(1, 0, 0)
  const v = turn(0, 1, 0)
  const c = turn(0, 0, thick / 2)
  ctx.save()
  ctx.transform(u[0], -u[1], -v[0], v[1], cx + c[0] * k, cy - c[1] * k)
  coinFace(ctx, k)
  ctx.restore()
  return { top: cy - k, bottom: cy + k }
}

// BAR_LETTERING is the scale, in pixels per bar length, from which a bar's
// stamp carries its lettering.
const BAR_LETTERING = 64

// bar draws a cast gold bar seen from above and to one side: the kilo bar a
// squat slab, the vault bar the long tapered ingot. The stamp lies on the top
// face. length, from 0 to 1, cuts the bar square across at that fraction of
// its length from the left end, showing the cut face; the bar keeps the place
// and scale of a whole one.
function bar (ctx: Ctx, vault: boolean, x: number, y: number, w: number, h: number, q: number, withShadow: boolean, length = 1): Extent {
  // The vault bar tapers steeply, which tells it from the kilo slab at a
  // glance.
  const D = vault ? 0.34 : 0.54
  const T = vault ? 0.2 : 0.17
  const ix = vault ? 0.13 : 0.04
  const iz = vault ? 0.08 : 0.04
  const cyw = Math.cos(-0.42)
  const syw = Math.sin(-0.42)
  const cp = Math.cos(0.72)
  const sp = Math.sin(0.72)
  const flat = (X: number, Y: number, Z: number): [number, number] => [X * cyw + Z * syw, -Y * cp + (-X * syw + Z * cyw) * sp]
  const whole = [-1, 1].flatMap(sx => [-1, 1].flatMap(sz => [flat(sx * 0.5, 0, sz * D / 2), flat(sx * (0.5 - ix), T, sz * (D / 2 - iz))]))
  // A cut bar ends square at X = c: the cut face is upright, where a whole
  // bar's end slopes.
  const cut = length < 1
  const c = -0.5 + Math.max(0, length)
  const lowRight = cut ? c : 0.5
  const highRight = cut ? Math.max(-(0.5 - ix), Math.min(0.5 - ix, c)) : 0.5 - ix
  const low = (sx: number, sz: number) => flat(sx < 0 ? -0.5 : lowRight, 0, sz * D / 2)
  const high = (sx: number, sz: number) => flat(sx < 0 ? -(0.5 - ix) : highRight, T, sz * (D / 2 - iz))
  const all = whole
  let x0 = Infinity
  let x1 = -Infinity
  let y0 = Infinity
  let y1 = -Infinity
  for (const p of all) {
    x0 = Math.min(x0, p[0])
    x1 = Math.max(x1, p[0])
    y0 = Math.min(y0, p[1])
    y1 = Math.max(y1, p[1])
  }
  const k = Math.min(w * 0.9 / (x1 - x0), h * 0.86 / (y1 - y0))
  const ox = x + w / 2 - (x0 + x1) / 2 * k
  const oy = y + h / 2 - (y0 + y1) / 2 * k
  const at = (p: [number, number]): [number, number] => [ox + p[0] * k, oy + p[1] * k]
  const trace = (pts: Array<[number, number]>) => {
    ctx.beginPath()
    for (const p of pts) {
      const s = at(p)
      ctx.lineTo(s[0], s[1])
    }
    ctx.closePath()
  }
  const sweep = (a: [number, number], b: [number, number], from: string, to: string) => {
    const p = at(a)
    const r = at(b)
    const g = ctx.createLinearGradient(p[0], p[1], r[0], r[1])
    g.addColorStop(0, from)
    g.addColorStop(1, to)
    return g
  }
  ctx.save()
  ctx.lineJoin = 'round'
  if (withShadow) {
    ctx.save()
    ctx.shadowColor = 'rgba(0, 0, 0, 0.6)'
    ctx.shadowBlur = k * 0.06 * q
    ctx.shadowOffsetX = k * 0.012 * q
    ctx.shadowOffsetY = k * 0.03 * q
    ctx.fillStyle = '#3a2706'
    trace([low(-1, -1), low(1, -1), low(1, 1), low(-1, 1)])
    ctx.fill()
    ctx.restore()
  }
  const soft = Math.max(0.8, k * 0.012)
  const paint = (pts: Array<[number, number]>, fill: CanvasGradient) => {
    trace(pts)
    ctx.fillStyle = fill
    ctx.strokeStyle = fill
    ctx.lineWidth = soft
    ctx.fill()
    ctx.stroke()
  }
  // The far faces first, so the near ones cover their seams.
  paint([low(1, 1), low(1, -1), high(1, -1), high(1, 1)], sweep(high(1, -1), low(1, 1), '#a97b23', '#6d4b0e'))
  paint([low(-1, 1), low(1, 1), high(1, 1), high(-1, 1)], sweep(high(-1, 1), low(-1, 1), '#e6bf5e', '#a3761f'))
  // A reflection along the front face.
  trace([low(-1, 1), low(1, 1), high(1, 1), high(-1, 1)])
  ctx.save()
  ctx.clip()
  ctx.fillStyle = sweep(high(-1, 1), high(1, 1), 'rgba(255, 249, 220, 0.55)', 'rgba(255, 249, 220, 0)')
  const a = at(high(-1, 1))
  const b = at(low(1, 1))
  ctx.fillRect(a[0] - k * 0.1, a[1], k * 1.2, (b[1] - a[1]) * 0.42)
  ctx.restore()
  paint([high(-1, -1), high(1, -1), high(1, 1), high(-1, 1)], sweep(high(-1, -1), high(1, 1), '#fff4cb', '#e7c468'))
  // The stamp, drawn in the plane of the top face. One unit is a hundredth of
  // the bar's length.
  const o = at(flat(0, T, 0))
  const ux = at(flat(1, T, 0))
  const vz = at(flat(0, T, 1))
  ctx.save()
  if (cut) {
    trace([high(-1, -1), high(1, -1), high(1, 1), high(-1, 1)])
    ctx.clip()
  }
  ctx.transform((ux[0] - o[0]) / 100, (ux[1] - o[1]) / 100, (vz[0] - o[0]) / 100, (vz[1] - o[1]) / 100, o[0], o[1])
  const half = (D / 2 - iz) * 100
  const wide = (0.5 - ix) * 100
  const deep = 'rgba(112, 78, 12, 0.8)'
  const lit = 'rgba(255, 253, 240, 0.8)'
  const frame = (dx: number, dz: number) => {
    ctx.lineWidth = 1.1
    ctx.strokeRect(-wide * 0.8 + dx, -half * 0.68 + dz, wide * 1.6, half * 1.36)
  }
  ctx.strokeStyle = lit
  frame(0.5, 0.7)
  ctx.strokeStyle = deep
  frame(0, 0)
  if (k >= BAR_LETTERING) {
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    const size = half * (vault ? 0.84 : 0.6)
    ctx.font = `700 ${size.toFixed(2)}px ${STAMP_FONT}`
    const label = vault ? '400 oz' : '1 kg'
    const lz = vault || k < 120 ? half * 0.04 : -half * 0.16
    ctx.fillStyle = lit
    ctx.fillText(label, 0.5, lz + 0.7)
    ctx.fillStyle = deep
    ctx.fillText(label, 0, lz)
    if (!vault && k >= 120) {
      ctx.font = `600 ${(half * 0.24).toFixed(2)}px ${STAMP_FONT}`
      ctx.fillStyle = lit
      ctx.fillText('FINE GOLD 999.9', 0.3, half * 0.4 + 0.4)
      ctx.fillStyle = deep
      ctx.fillText('FINE GOLD 999.9', 0, half * 0.4)
    }
  }
  ctx.restore()
  // The near edges of the top face catch the light.
  ctx.strokeStyle = 'rgba(255, 253, 240, 0.9)'
  ctx.lineWidth = Math.max(0.7, k * 0.008)
  ctx.beginPath()
  for (const p of [high(-1, 1), high(1, 1), high(1, -1)]) {
    const s = at(p)
    ctx.lineTo(s[0], s[1])
  }
  ctx.stroke()
  ctx.restore()
  return { top: oy + y0 * k, bottom: oy + y1 * k }
}

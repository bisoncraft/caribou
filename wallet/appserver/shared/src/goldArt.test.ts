import {
  bigSheet, GoldArtist, GoldScene, gildTop, impressionCells, leafNextScene, leafScene, MAX_IMPRESSIONS, rungArt,
  sceneKey, sheetCorners, sheetLayout, slotFill, solidNextScene, solidScene, Surface, trayLayout, WAVE_MIN, wavyPoints,
  coinRadius, COIN_DETAIL_RADIUS, KEY_MIN, keySize, TRAY_MIN_SLOT
} from './goldArt'
import { GRAMS_PER_TROY_OUNCE, leafView, rungs, solidKinds, SolidKindID, solidView } from './gold'

/*
 * A recording 2D context. jsdom has no canvas, so the drawing code runs
 * against this stand-in, which fails on any non-finite number passed to a
 * method or set on a property, and counts the calls.
 */
interface Recorder {
  calls: Map<string, number>
  bad: string[]
}

function recordingContext (rec: Recorder): CanvasRenderingContext2D {
  const props: Record<string, unknown> = { globalAlpha: 1, lineWidth: 1 }
  const check = (where: string, v: unknown): void => {
    if (typeof v === 'number' && !Number.isFinite(v)) rec.bad.push(`${where}: ${v}`)
    if (Array.isArray(v)) v.forEach((x, i) => check(`${where}[${i}]`, x))
  }
  const gradient = () => ({ addColorStop: (o: number) => check('addColorStop', o) })
  const target = {}
  return new Proxy(target, {
    get (_t, name: string) {
      if (name in props) return props[name]
      return (...args: unknown[]) => {
        rec.calls.set(name, (rec.calls.get(name) ?? 0) + 1)
        args.forEach((a, i) => check(`${name}(${i})`, a))
        if (name.startsWith('create') && name.endsWith('Gradient')) return gradient()
        if (name === 'measureText') return { width: 10 }
        if (name === 'getTransform') return { a: 1 }
        return undefined
      }
    },
    set (_t, name: string, v: unknown) {
      check(`${name}=`, v)
      props[name] = v
      return true
    }
  }) as unknown as CanvasRenderingContext2D
}

function recorder (): { rec: Recorder, artist: GoldArtist, ctx: CanvasRenderingContext2D, surfaces: Surface[] } {
  const rec: Recorder = { calls: new Map(), bad: [] }
  const surfaces: Surface[] = []
  const artist = new GoldArtist(() => {
    const s: Surface = { width: 0, height: 0, getContext: () => recordingContext(rec) }
    surfaces.push(s)
    return s
  })
  return { rec, artist, ctx: recordingContext(rec), surfaces }
}

const OZ = GRAMS_PER_TROY_OUNCE
const HOLDINGS_OZ = [0.000001, 0.001, 0.02, 0.214, 0.9, 2.74, 40, 450]
const idx = (id: string) => rungs.findIndex(r => r.id === id)

describe('recording context', () => {
  it('flags a non-finite coordinate', () => {
    const rec: Recorder = { calls: new Map(), bad: [] }
    const ctx = recordingContext(rec)
    ctx.lineTo(1, NaN)
    ctx.lineWidth = Infinity
    ctx.setLineDash([2, NaN])
    expect(rec.bad).toHaveLength(3)
  })
})

describe('sheet layout', () => {
  it('lays a door 2.1 times over in one row with the sliver at the end', () => {
    const door = rungs[idx('door')]
    const L = sheetLayout(2.1, door.w, door.h, 380, 186)
    expect(L).toMatchObject({ full: 2, cols: 3, fullRows: 0, rem: 2 })
    expect(L.frac).toBeCloseTo(0.1, 9)
    expect(impressionCells(L)).toEqual([{ col: 1, row: 0 }])
  })

  it('chooses the grid that draws the cells largest', () => {
    for (const r of rungs) {
      for (const ratio of [1, 1.05, 1.5, 2.1, 3.3, 5.5, 7, 11.9, 12]) {
        const L = sheetLayout(ratio, r.w, r.h, 380, 186)
        for (let c = 1; c <= L.full + 1; c++) {
          const fullRows = Math.floor(L.full / c)
          const rem = L.full - fullRows * c
          const wc = rem === 0 || fullRows > 0 ? c : rem + L.frac
          const hc = rem === 0 ? fullRows + L.frac / c : fullRows + 1
          expect(Math.min(380 / (wc * r.w), 186 / (hc * r.h))).toBeLessThanOrEqual(L.k + 1e-9)
        }
        // The sheet fits the space it was given.
        expect(L.wc * r.w * L.k).toBeLessThanOrEqual(380 + 1e-6)
        expect(L.hc * r.h * L.k).toBeLessThanOrEqual(186 + 1e-6)
        expect(L.full + L.frac).toBeCloseTo(ratio, 9)
      }
    }
  })

  it('draws one impression for each further whole time over', () => {
    for (const ratio of [1, 1.9, 2, 3.3, 7.2, 12]) {
      const L = sheetLayout(ratio, 1, 1, 380, 186)
      const cells = impressionCells(L)
      expect(cells).toHaveLength(Math.floor(ratio) - 1)
      const seen = new Set(cells.map(c => `${c.col},${c.row}`))
      expect(seen.size).toBe(cells.length)
      expect(seen.has('0,0')).toBe(false)
      for (const c of cells) {
        expect(c.col).toBeLessThan(L.cols)
        expect(c.row).toBeLessThan(Math.ceil(L.hc))
      }
    }
  })

  it('outlines a full grid as a rectangle and a short last row as an L', () => {
    const rect = sheetLayout(4, 1, 1, 200, 200)
    expect(rect.rem).toBe(0)
    expect(sheetCorners(10, 100, 20, 20, rect)).toHaveLength(8)
    const L = { k: 1, cols: 3, full: 4, frac: 0.5, fullRows: 1, rem: 1, wc: 3, hc: 2 }
    const corners = sheetCorners(0, 100, 10, 10, L)
    expect(corners).toEqual([0, 80, 15, 80, 15, 90, 30, 90, 30, 100, 0, 100])
  })

  it('leaves out a leftover strip too thin to see', () => {
    const L = { k: 1, cols: 4, full: 4, frac: 0.01, fullRows: 1, rem: 0, wc: 4, hc: 1.0025 }
    expect(sheetCorners(0, 100, 10, 10, L)[1]).toBe(90)
  })

  it('shapes one large sheet beyond twelve times over, with the object to scale', () => {
    const door = rungs[idx('door')]
    const S = bigSheet(40, door.w, door.h, 380, 186)
    expect(S.fw).toBeLessThanOrEqual(380 + 1e-6)
    expect(S.fh).toBeLessThanOrEqual(186 + 1e-6)
    expect((S.fw * S.fh) / (S.ow * S.oh)).toBeCloseTo(40, 6)
    // An object too small to see is raised to KEY_MIN on its short side,
    // keeping its shape.
    const nail = bigSheet(1e6, 0.01, 0.012, 380, 186)
    expect(nail.ow).toBeCloseTo(KEY_MIN, 9)
    expect(nail.oh / nail.ow).toBeCloseTo(1.2, 9)
  })

  it('leaves a key already large enough alone', () => {
    expect(keySize(30, 20)).toEqual({ ow: 30, oh: 20 })
    expect(keySize(6, 3)).toEqual({ ow: 24, oh: 12 })
  })
})

describe('partial gilding', () => {
  it('raises the working edge to the fraction and clears the object when whole', () => {
    expect(gildTop(0.25, 100, 80, 5)).toBe(160)
    expect(gildTop(0.87, 0, 100, 5)).toBeCloseTo(13, 9)
    expect(gildTop(0.9995, 100, 80, 5)).toBe(95)
  })
})

describe('tray layout', () => {
  it('fills the drawing with the tray and centers the grid on the felt', () => {
    for (const kind of ['ring', 'coin', 'bar', 'vault'] as SolidKindID[]) {
      for (const slots of [1, 2, 5, 10, 13, 29, 51, 100, 4001]) {
        for (const [W, H] of [[400, 220], [200, 124], [318, 190], [132, 84]]) {
          const T = trayLayout(kind, slots, W, H)
          // The tray keeps one place and size whatever the count.
          expect([T.tx, T.ty, T.tw, T.th]).toEqual([10, 10, W - 20, H - 24])
          expect(T.cols * T.rows).toBeGreaterThanOrEqual(T.slots)
          expect((T.cols - 1) * T.rows).toBeLessThan(T.slots)
          expect(T.gx - T.tx).toBeCloseTo(T.tx + T.tw - (T.gx + T.cols * T.cw), 9)
          expect(T.gy - T.ty).toBeCloseTo(T.ty + T.th - (T.gy + T.rows * T.ch), 9)
          expect(T.gx).toBeGreaterThanOrEqual(T.tx + 8 - 1e-6)
          expect(T.gy).toBeGreaterThanOrEqual(T.ty + 8 - 1e-6)
          expect(T.cw / T.ch).toBeCloseTo(kind === 'ring' || kind === 'coin' ? 1 : 1.7, 9)
          // Slots are never drawn below the minimum; a count that would need
          // them fills the felt at the minimum.
          if (T.many) {
            expect(Math.min(T.cw, T.ch)).toBeCloseTo(TRAY_MIN_SLOT, 9)
            expect(T.slots).toBe(T.cols * T.rows)
            expect(T.slots).toBeLessThan(slots)
            expect((T.cols + 1) * T.cw).toBeGreaterThan(T.tw - 16)
            expect((T.rows + 1) * T.ch).toBeGreaterThan(T.th - 16)
          } else {
            expect(T.slots).toBe(slots)
          }
          if (slots > 1) expect(Math.min(T.cw, T.ch)).toBeGreaterThanOrEqual(TRAY_MIN_SLOT - 1e-9)
        }
      }
    }
  })

  it('switches to one object by slot size, not count', () => {
    expect(trayLayout('ring', 100, 400, 220).many).toBe(false)
    expect(trayLayout('ring', 100, 132, 84).many).toBe(true)
    expect(trayLayout('ring', 4001, 400, 220).many).toBe(true)
  })

  it('does not swell a single object past its cap', () => {
    expect(trayLayout('ring', 1, 400, 220).cw).toBe(100)
    expect(trayLayout('coin', 1, 400, 220).cw).toBe(112)
    expect(trayLayout('bar', 1, 400, 220).cw).toBe(190)
  })

  it('lays 28.4 rings as 28 whole, one 40% full, and no more', () => {
    const fills = Array.from({ length: 29 }, (_, i) => slotFill(28.4, i))
    expect(fills.slice(0, 28).every(f => f === 1)).toBe(true)
    expect(fills[28]).toBeCloseTo(0.4, 9)
    expect(slotFill(28.4, 29)).toBe(0)
  })

  it('places the coin detail cutoff at a 22 pixel radius', () => {
    expect(coinRadius(48)).toBeLessThan(COIN_DETAIL_RADIUS)
    expect(coinRadius(49)).toBeGreaterThanOrEqual(COIN_DETAIL_RADIUS)
  })
})

describe('waved edges', () => {
  it('stays near the outline, with no wave shorter than the minimum', () => {
    const rect = [10, 10, 390, 10, 390, 200, 10, 200]
    const amp = 2.4
    const pts = wavyPoints(rect, 7, amp)
    expect(pts.length % 2).toBe(0)
    expect(pts.every(Number.isFinite)).toBe(true)
    // Along the top edge, every point lies within the wave depth of the line.
    const top: number[] = []
    for (let i = 0; i < pts.length; i += 2) {
      if (pts[i + 1] < 10 + amp * 1.2 && pts[i + 1] > 10 - amp * 1.2) top.push(pts[i + 1])
      expect(Math.min(Math.abs(pts[i] - 10), Math.abs(pts[i] - 390), Math.abs(pts[i + 1] - 10), Math.abs(pts[i + 1] - 200))).toBeLessThanOrEqual(amp * 1.16)
    }
    // The offset changes slowly: between samples 6 pixels apart it moves by
    // no more than the steepest allowed sine.
    const maxStep = amp * (0.7 * 2 * Math.PI / 70 + 0.25 * 2 * Math.PI / WAVE_MIN) * 6 * 1.05 + 0.5
    for (let i = 1; i < top.length; i++) expect(Math.abs(top[i] - top[i - 1])).toBeLessThanOrEqual(maxStep)
  })

  it('draws the same edge for the same seed', () => {
    expect(wavyPoints([0, 0, 100, 0, 100, 50, 0, 50], 3, 2)).toEqual(wavyPoints([0, 0, 100, 0, 100, 50, 0, 50], 3, 2))
  })
})

describe('scenes from the views', () => {
  it('draws the plan holdings as their views read', () => {
    const scenes = HOLDINGS_OZ.map(oz => {
      const g = oz * OZ
      const lv = leafView(g)
      const sv = solidView(g)
      return { leaf: leafScene(lv), next: leafNextScene(lv), solid: solidScene(sv), solidNext: solidNextScene(sv) }
    })
    expect(scenes[0].leaf).toMatchObject({ mode: 'leaf', rung: idx('fingernail') })
    expect(scenes[0].next).toMatchObject({ mode: 'gild', rung: idx('fingernail') })
    expect(scenes[3].leaf).toMatchObject({ mode: 'leaf', rung: idx('door') })
    expect((scenes[3].leaf as { ratio: number }).ratio).toBeCloseTo(2.1, 1)
    expect(scenes[3].next).toMatchObject({ mode: 'gild', rung: idx('king_bed') })
    expect(scenes[4].next).toMatchObject({ mode: 'solid', kind: 'ring', slots: 10 })
    expect(scenes[5].solid).toMatchObject({ mode: 'solid', kind: 'ring', slots: 29 })
    expect(scenes[5].solidNext).toMatchObject({ mode: 'solid', kind: 'ring', slots: 1 })
    expect(scenes[6].solid).toMatchObject({ mode: 'solid', kind: 'bar', slots: 2 })
    expect(scenes[7].solid).toMatchObject({ mode: 'solid', kind: 'vault', slots: 2 })
  })

  it('has no next drawing past the top of the ladder', () => {
    expect(leafNextScene(leafView(1e9))).toBeNull()
  })

  it('keys a scene by its values', () => {
    expect(sceneKey({ mode: 'leaf', rung: 3, ratio: 0.5 })).toBe(sceneKey({ mode: 'leaf', rung: 3, ratio: 0.5 }))
    expect(sceneKey({ mode: 'leaf', rung: 3, ratio: 0.5 })).not.toBe(sceneKey({ mode: 'gild', rung: 3, ratio: 0.5 }))
    expect(sceneKey({ mode: 'leaf', rung: 3, ratio: 2 })).not.toBe(sceneKey({ mode: 'leaf', rung: 4, ratio: 2 }))
  })
})

describe('rung artwork', () => {
  it('covers every rung, with silhouettes for the fingernail and surfboard', () => {
    expect(Object.keys(rungArt).sort()).toEqual(rungs.map(r => r.id).sort())
    expect(rungArt.fingernail.path).toBeDefined()
    expect(rungArt.surfboard.path).toBeDefined()
    for (const r of rungs) {
      const a = rungArt[r.id]
      if (a.path) expect(a.path.length % 2).toBe(0)
      expect(a.radius).toBeGreaterThanOrEqual(0)
      expect(a.radius).toBeLessThanOrEqual(0.5)
    }
  })
})

describe('drawing', () => {
  const sizes: Array<[number, number, number]> = [[400, 220, 1], [400, 220, 2], [200, 124, 2], [132, 84, 1], [40, 30, 1.5]]

  function paintAll (scene: GoldScene): void {
    for (const [W, H, q] of sizes) {
      for (const glint of [null, 0.5]) {
        const { rec, artist, ctx } = recorder()
        artist.paint(ctx, W, H, q, scene, glint)
        expect(rec.bad, JSON.stringify({ scene, W, H, q, glint })).toEqual([])
        expect(rec.calls.get('clearRect')).toBeGreaterThan(0)
      }
    }
  }

  // The sweep paints every rung at eleven ratios. It takes about 2 s on a
  // workstation and over 5 s on CI runners, past vitest's default timeout.
  it('draws every rung at every ratio without a bad coordinate', () => {
    for (let i = 0; i < rungs.length; i++) {
      for (const ratio of [0, 0.002, 0.13, 0.87, 0.9995, 1, 1.1, 2.1, MAX_IMPRESSIONS, 13, 1e6]) {
        paintAll({ mode: 'leaf', rung: i, ratio })
        if (ratio <= 1) paintAll({ mode: 'gild', rung: i, ratio })
      }
    }
  }, 30_000)

  it('draws every solid kind on its tray', () => {
    for (const k of solidKinds) {
      for (const [count, slots] of [[0, 1], [0.4, 1], [0.004, 1], [0.999, 1], [1, 1], [2.3, 3], [9.3, 10], [28.4, 29], [100, 100], [4000.4, 4001]]) {
        paintAll({ mode: 'solid', kind: k.id, count, slots })
      }
    }
  })

  it('draws the plan holdings in both views', () => {
    for (const oz of HOLDINGS_OZ) {
      const lv = leafView(oz * OZ)
      const sv = solidView(oz * OZ)
      for (const s of [leafScene(lv), leafNextScene(lv), solidScene(sv), solidNextScene(sv)]) if (s) paintAll(s)
    }
  })

  it('tolerates inputs it should never get', () => {
    paintAll({ mode: 'leaf', rung: 99, ratio: NaN })
    paintAll({ mode: 'gild', rung: -3, ratio: Infinity })
    paintAll({ mode: 'solid', kind: 'coin', count: NaN, slots: 0 })
    const { rec, artist, ctx } = recorder()
    artist.paint(ctx, 0, 0, 1, { mode: 'leaf', rung: 0, ratio: 1 }, null)
    expect(rec.bad).toEqual([])
  })

  it('draws each object, with the coin dropping its lettering below the cutoff', () => {
    for (const kind of ['ring', 'coin', 'bar', 'vault'] as SolidKindID[]) {
      for (const s of [20, 60]) {
        const { rec, artist, ctx } = recorder()
        artist.piece(ctx, kind, 0, 0, kind === 'ring' || kind === 'coin' ? s : s * 1.7, s, 2, true)
        expect(rec.bad).toEqual([])
      }
    }
    const text = (s: number) => {
      const { rec, artist, ctx } = recorder()
      artist.piece(ctx, 'coin', 0, 0, s, s, 1, false)
      return rec.calls.get('fillText') ?? 0
    }
    expect(text(48)).toBe(0)
    expect(text(49)).toBeGreaterThan(0)
  })

  it('cuts a bar to any length without a bad coordinate', () => {
    for (const kind of ['bar', 'vault'] as SolidKindID[]) {
      for (const length of [0, 0.01, 0.06, 0.24, 0.5, 0.9, 0.99, 1]) {
        const { rec, artist, ctx } = recorder()
        const e = artist.piece(ctx, kind, 0, 0, 102, 60, 2, true, length)
        expect(rec.bad).toEqual([])
        // A cut bar keeps the extent of a whole one, so it sits in its slot.
        const whole = recorder()
        expect(e).toEqual(whole.artist.piece(whole.ctx, kind, 0, 0, 102, 60, 2, true))
      }
    }
  })

  it('renders the leaf texture and the sprites once per size', () => {
    const { artist, ctx, surfaces } = recorder()
    const leaf: GoldScene = { mode: 'leaf', rung: idx('door'), ratio: 2.1 }
    artist.paint(ctx, 400, 220, 2, leaf, null)
    const afterLeaf = surfaces.length
    artist.paint(ctx, 400, 220, 2, leaf, 0.5)
    expect(surfaces.length).toBe(afterLeaf)
    const tray: GoldScene = { mode: 'solid', kind: 'ring', count: 28.4, slots: 29 }
    artist.paint(ctx, 400, 220, 2, tray, null)
    const afterTray = surfaces.length
    artist.paint(ctx, 400, 220, 2, tray, null)
    expect(surfaces.length).toBe(afterTray)
    // The glint adds one surface, kept across frames.
    artist.paint(ctx, 400, 220, 2, tray, 0.2)
    artist.paint(ctx, 400, 220, 2, tray, 0.6)
    expect(surfaces.length).toBe(afterTray + 1)
    // Offscreen canvases are made at the pixel ratio.
    expect(surfaces.every(s => s.width >= 1 && s.height >= 1)).toBe(true)
  })
})

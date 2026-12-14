import { useEffect, useRef, useState } from 'react'
import { GoldArtist, GoldScene, sceneKey } from '../goldArt'

interface GoldLeafProps {
  scene: GoldScene
  // width and height are the drawing's size in CSS pixels. The canvas never
  // grows past its container's width and keeps its aspect ratio.
  width: number
  height: number
  // glint runs one light across the gold when the drawing first appears or
  // its scene changes.
  glint?: boolean
}

// GLINT_MS is how long the glint takes to cross the drawing.
const GLINT_MS = 1100

// MAX_PIXEL_RATIO caps the ratio the drawing and its offscreen caches are
// drawn at. Each cached canvas grows with the square of the ratio, and a
// phone at 3x keeps several, two or three drawings on screen at once; the
// gold texture reads the same at 2x.
const MAX_PIXEL_RATIO = 2

function pixelRatio (): number {
  return window.devicePixelRatio || 1
}

// usePixelRatio follows the display's pixel ratio, which changes when the
// window moves to another display or the page is zoomed.
function usePixelRatio (): number {
  const [q, setQ] = useState(pixelRatio)
  useEffect(() => {
    if (!window.matchMedia) return
    const mq = window.matchMedia(`(resolution: ${q}dppx)`)
    const changed = () => setQ(pixelRatio())
    mq.addEventListener('change', changed)
    return () => mq.removeEventListener('change', changed)
  }, [q])
  return q
}

/*
 * GoldLeaf draws a gold view scene (see goldArt.ts) on a canvas at the
 * display's pixel ratio, up to MAX_PIXEL_RATIO. The drawing is decorative:
 * the caption beside it carries its meaning, so the canvas is hidden from
 * assistive technology. The glint runs when the scene changes, not when the
 * size or pixel ratio does, and never under prefers-reduced-motion.
 */
export default function GoldLeaf ({ scene, width, height, glint = true }: GoldLeafProps) {
  const canvasRef = useRef<HTMLCanvasElement | null>(null)
  const artistRef = useRef<GoldArtist | null>(null)
  // glintedKey is the scene the glint last ran for.
  const glintedKey = useRef<string | null>(null)
  const q = Math.min(usePixelRatio(), MAX_PIXEL_RATIO)
  const key = sceneKey(scene)

  // The scene is compared by its key, so a new object with the same values
  // does not repaint.
  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvas) return
    const ctx = canvas.getContext('2d')
    // Canvas may be unavailable (e.g. jsdom in tests); the caption carries
    // the view.
    if (!ctx) return
    if (!artistRef.current) artistRef.current = new GoldArtist()
    const artist = artistRef.current
    const pw = Math.round(width * q)
    const ph = Math.round(height * q)
    if (canvas.width !== pw || canvas.height !== ph) {
      canvas.width = pw
      canvas.height = ph
    }
    const paint = (g: number | null) => {
      ctx.setTransform(q, 0, 0, q, 0, 0)
      artist.paint(ctx, width, height, q, scene, g)
    }
    paint(null)
    const fresh = glintedKey.current !== key
    glintedKey.current = key
    const still = !fresh || !glint || window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    if (still) return
    let raf = 0
    const t0 = performance.now()
    const step = (now: number) => {
      const t = Math.min(1, (now - t0) / GLINT_MS)
      paint(t < 1 ? t : null)
      raf = t < 1 ? requestAnimationFrame(step) : 0
    }
    raf = requestAnimationFrame(step)
    return () => {
      if (!raf) return
      cancelAnimationFrame(raf)
      // A glint cut short by a resize leaves the drawing still, not marked
      // mid-glint.
      paint(null)
    }
  }, [key, width, height, q, glint])

  return (
    <canvas
      ref={canvasRef}
      aria-hidden='true'
      width={width}
      height={height}
      style={{ display: 'block', width: `${width}px`, maxWidth: '100%', aspectRatio: `${width} / ${height}` }}
    />
  )
}

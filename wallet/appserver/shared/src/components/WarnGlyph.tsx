// WarnGlyph is a warning triangle, drawn inline because the icon font has no
// such glyph. It sizes to the font like the ico-* glyphs.
export default function WarnGlyph ({ className }: { className?: string }) {
  return (
    <svg aria-hidden="true" width="1em" height="1em" viewBox="0 0 32 32" fill="none" stroke="currentColor"
      strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" className={className}>
      <path d="M16 4l13 23H3z" />
      <path d="M16 13v6M16 23h.01" />
    </svg>
  )
}

// GoldGlyph is the gold view's icon, drawn inline because the icon font has no
// such glyph: a stack of three gold bars, two below and one on top. It sizes
// to the font like the ico-* glyphs. The line form sits beside the icon-font
// glyphs at their stroke weight. The filled form is for small sizes on a gold
// fill, where thin lines blur.
export default function GoldGlyph ({ className, filled }: { className?: string, filled?: boolean }) {
  if (filled) {
    return (
      <svg aria-hidden="true" width="1em" height="1em" viewBox="0 0 32 32" fill="currentColor" stroke="currentColor"
        strokeWidth="1" strokeLinejoin="round" className={className}>
        <path d="M2.5 25.5h12l-2.6-8h-6.8z" />
        <path d="M17.5 25.5h12l-2.6-8h-6.8z" />
        <path d="M10 14.5h12l-2.6-8h-6.8z" />
      </svg>
    )
  }
  return (
    <svg aria-hidden="true" width="1em" height="1em" viewBox="0 0 32 32" fill="none" stroke="currentColor"
      strokeWidth="2" strokeLinejoin="round" className={className}>
      <path d="M1.7 26.65H13.8L11.05 18.4H4.45Z" />
      <path d="M18.2 26.65H30.3L27.55 18.4H20.95Z" />
      <path d="M9.95 13.6H22.05L19.3 5.35H12.7Z" />
    </svg>
  )
}

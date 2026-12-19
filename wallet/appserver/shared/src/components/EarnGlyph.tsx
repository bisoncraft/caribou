// EarnGlyph is the Earn view's icon, drawn inline because the icon font has
// no such glyph: a percent sign in a circle. It sizes to the font like the
// ico-* glyphs, at their stroke weight.
export default function EarnGlyph ({ className }: { className?: string }) {
  return (
    <svg aria-hidden="true" width="1em" height="1em" viewBox="0 0 32 32" fill="none" stroke="currentColor"
      strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" className={className}>
      <circle cx="16" cy="16" r="13" />
      <path d="M11 21l10-10" />
      <circle cx="11.5" cy="11.5" r="1.5" />
      <circle cx="20.5" cy="20.5" r="1.5" />
    </svg>
  )
}

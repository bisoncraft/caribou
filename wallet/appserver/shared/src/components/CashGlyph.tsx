// CashGlyph is the cash view's icon, drawn inline because the icon font has no
// such glyph: a banknote with a coin at its center and a dot at each end. It
// sizes to the font like the ico-* glyphs, at their stroke weight.
export default function CashGlyph ({ className }: { className?: string }) {
  return (
    <svg aria-hidden="true" width="1em" height="1em" viewBox="0 0 32 32" fill="none" stroke="currentColor"
      strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" className={className}>
      <rect x="2" y="7" width="28" height="18" rx="2" />
      <circle cx="16" cy="16" r="4" />
      <path d="M7 16h.01M25 16h.01" />
    </svg>
  )
}

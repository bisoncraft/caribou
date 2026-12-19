import { Fragment, MouseEvent, useId } from 'react'
import { consentParts } from '@caribou/shared/earnPage'

interface LendConsentProps {
  ticked: boolean
  setTicked: (b: boolean) => void
  disabled: boolean
}

// LendConsent is the tick a first lend asks for: one sentence with RHEA
// Finance's terms and privacy policy linked inline. The sentence names the
// checkbox and ticks it when clicked, except on a link, which opens its page
// and leaves the tick as it is. It isn't a <label>, so that a link's click
// never reaches the checkbox.
export default function LendConsent ({ ticked, setTicked, disabled }: LendConsentProps) {
  const textID = useId()
  const toggle = (e: MouseEvent<HTMLSpanElement>) => {
    if (disabled || (e.target as Element).closest('a')) return
    setTicked(!ticked)
  }
  return (
    <div className="earn-consent d-flex align-items-start p-3 mt-3 pointer">
      <input type="checkbox" className="me-3 mt-1" aria-labelledby={textID} checked={ticked} disabled={disabled} onChange={e => setTicked(e.target.checked)} />
      <span id={textID} className="fs13" onClick={toggle}>
        {consentParts().map((p, i) => p.href
          ? <a key={i} href={p.href} className="accent-text" target="_blank" rel="noopener noreferrer">{p.text}</a>
          : <Fragment key={i}>{p.text}</Fragment>)}
      </span>
    </div>
  )
}

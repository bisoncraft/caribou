import t from '@caribou/shared/intl'

// RetryLine says a list could not be updated, with a button to read it again.
// The rows already shown stay.
export default function RetryLine ({ onRetry }: { onRetry: () => void }) {
  return (
    <div className="d-flex align-items-center justify-content-between fs13 grey my-2" role="alert">
      <span>{t('Could not update the list.')}</span>
      <button type="button" className="noborder accent-text fs13 p-0" onClick={onRetry}>{t('Retry')}</button>
    </div>
  )
}

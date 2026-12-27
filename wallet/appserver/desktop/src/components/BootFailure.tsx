import { bootFailureText } from '@caribou/shared/application'

// BootFailure shows when startup fails, or when the state refresh after a
// completed step (terms, unlock, setup) does. Its text is fixed English, since
// it can show before any dictionary is installed. Retry reloads the page,
// which starts the app from scratch and picks up a newer bundle if the server
// was updated.
export default function BootFailure () {
  return (
    <div className="fill-abs flex-center flex-column" lang="en">
      <p className="fs16 mb-3" role="alert">{bootFailureText.message}</p>
      <button type="button" className="feature fs16 px-4" onClick={() => window.location.reload()}>
        {bootFailureText.retry}
      </button>
    </div>
  )
}

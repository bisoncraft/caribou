import { bootFailureText } from '@caribou/shared/application'

// BootFailure shows when startup fails, or when the state refresh after a
// completed step (terms, unlock, setup) does. Its text is fixed English, since
// it can show before any dictionary is installed. Retry reloads the page,
// which starts the app from scratch and picks up a newer bundle if the server
// was updated.
export default function BootFailure () {
  return (
    <div className='center-col' lang='en'>
      <p role='alert'>{bootFailureText.message}</p>
      <button type='button' className='btn' onClick={() => window.location.reload()}>
        {bootFailureText.retry}
      </button>
    </div>
  )
}

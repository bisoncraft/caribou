import { useState, ChangeEvent } from 'react'
import t from '@caribou/shared/intl'

interface PasswordInputParams {
  onChange: (e: ChangeEvent<HTMLInputElement>) => void
  value?: string
  placeholder?: string
  disabled?: boolean
  autoFocus?: boolean
  // id names the input, for a label's htmlFor.
  id?: string
}

export default function PasswordInput ({ onChange, placeholder, value, disabled, autoFocus, id }: PasswordInputParams) {
  const [showPW, setShowPW] = useState(false)

  const showPWClicked = () => {
    if (disabled) return
    setShowPW(!showPW)
  }

  return (
    <div className={`d-flex align-items-center form-input-bg br5 ${disabled ? 'is-disabled' : ''}`}>
      <span className="ico-key fs16 p-2"></span>
      <input
        id={id}
        type={showPW ? 'text' : 'password'}
        onChange={onChange}
        placeholder={placeholder || t('password')}
        value={value}
        disabled={disabled}
        autoFocus={autoFocus}
      ></input>
      <div
        className={`p-2 ${disabled ? '' : 'hoverbg pointer'} ${showPW ? 'ico-eyeopen' : 'ico-eyeclosed'}`}
        onClick={showPWClicked}
      ></div>
    </div>
  )
}

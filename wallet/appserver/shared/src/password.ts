// MinAppPasswordLength is the fewest characters a new app password can have.
// The server refuses a shorter one (core.MinAppPasswordLength).
export const MinAppPasswordLength = 8

// passwordTooShort reports whether pw is too short to be set as the app
// password. Characters are counted as code points, the way the server counts
// them, so a character outside the BMP counts once.
export function passwordTooShort (pw: string): boolean {
  return Array.from(pw).length < MinAppPasswordLength
}

// passwordMinLengthArgs fills the password_min_length hint.
export const passwordMinLengthArgs = { n: String(MinAppPasswordLength) }

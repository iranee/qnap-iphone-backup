const IDENTITY_CHANGED = 'account_identity_changed';

// A refused directory keeps the session; a failed login or a changed account ends it.
export function isIdentityError(error) {
  if (!error) return false;
  if (error.status === 401) return true;
  return error.status === 403 && error.code === IDENTITY_CHANGED;
}

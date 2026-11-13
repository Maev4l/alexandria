// The API answers 409 for a write that is valid in itself but contradicts the current state
// (already lent, not lent, still shared, ...). The generic per-status copy in api/client.js
// would mislead there, and the server's own message is never shown, so each call site that can
// hit a conflict says what to fix. Anything other than the expected status keeps err.message.
export const ITEM_CHANGED = 'This item changed since you opened it.';
export const UNSHARE_FIRST = 'Unshare this library from every reader before deleting it.';
export const NO_SUCH_READER = 'No reader has that email address.';
export const ALREADY_SHARED = 'This library is already shared with that reader.';
export const RETURN_FIRST = 'Mark this item returned before clearing its record.';

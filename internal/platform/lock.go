package platform

import "errors"

// ErrLocked: another process has the lock (TryLock).
var ErrLocked = errors.New("another process has the lock") // internal: matched by who takes a lock (TryLock)

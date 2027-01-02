package platform

import "errors"

// ErrLocked: another process has the lock (TryLock).
var ErrLocked = errors.New("another process has the lock")

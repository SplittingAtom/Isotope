package identity

import "time"

// CacheLife and SetClock let the tests move time.
const CacheLife = cacheLife

// SetClock replaces the clock.
func (a *Authenticator) SetClock(now func() time.Time) { a.now = now }

//go:build oneconn

package store

// One connection, for the tests alone (go test -tags oneconn): code that asks for a second
// connection while it holds one stops here for good, where 16 would only hide it till the
// pool is full.
const maxConns = 1

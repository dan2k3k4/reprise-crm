package update

import "crypto/ed25519"

// KeepFrom is Keep with a test feed and target.
var KeepFrom = keepFrom

// UseKey makes Check trust key during a test.
func UseKey(key ed25519.PublicKey) (restore func()) {
	old := publicKey
	publicKey = key
	return func() { publicKey = old }
}

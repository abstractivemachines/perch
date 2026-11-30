//go:build !unix

package monitor

// No reliable local ownership inference without a supported filesystem owner.
func ownedByCurrentUser(path string) bool { return false }

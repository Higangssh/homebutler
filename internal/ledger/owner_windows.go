//go:build windows

package ledger

// remedy has nothing to say on Windows, where a home is not shared with an
// administrator's run the way sudo shares one.
func remedy(string) string { return "" }

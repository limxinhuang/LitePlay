package movesink

// VaultRequest is only accepted on the supervisor's private socketpair.
// A video identity is supplied by the catalog, never a client filesystem path.
type VaultRequest struct {
	Op, Token   string
	Path, Key   string
	Size, Mtime int64
}

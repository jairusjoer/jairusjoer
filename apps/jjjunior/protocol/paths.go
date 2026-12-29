package protocol

import (
	"os"
	"path/filepath"
)

// SocketName is the server's socket inside its directory.
const SocketName = "server.sock"

// DefaultDir is where the server keeps its clones, worktrees and socket.
func DefaultDir() (string, error) {
	cache, err := os.UserCacheDir()
	return filepath.Join(cache, "jjjunior"), err
}

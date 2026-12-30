package hmibuild

import (
	"os"
	"path/filepath"
)

// PackFile reads one file of the packages naut carries, by its path under
// node_modules ("@joyautomation/nautilus-hmi/dist/index.js").
func PackFile(name string) ([]byte, error) {
	root, err := packRoot(nil)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(root, "node_modules", filepath.FromSlash(name)))
}

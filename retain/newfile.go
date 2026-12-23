//go:build !js

package retain

// NewFile is the file store at path whatever the environment says: New would
// take a cluster's ConfigMap where there is one.
func NewFile(path string) Store { return &fileStore{path: path} }

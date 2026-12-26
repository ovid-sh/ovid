package module

// Windows only needs the shared marker. Holding the manifest open would
// prevent fetch --pin from replacing it.
func tryManifestLock(string) (func(), error) { return func() {}, nil }

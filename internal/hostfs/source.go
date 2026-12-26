// Package hostfs implements the file replacement used by the CLI and
// generated programs.
package hostfs

import "embed"

//go:embed rename_*.go
var Source embed.FS

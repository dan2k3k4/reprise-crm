// Package web holds the browser app: hand-written files in static/ and the compiled TypeScript in
// dist/ (built by `make web`).
package web

import "embed"

// Files is embedded in the binary, so a release is a single file.
//
//go:embed static all:dist
var Files embed.FS

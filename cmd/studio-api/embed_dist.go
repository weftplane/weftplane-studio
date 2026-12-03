//go:build studioembed

package main

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var builtDist embed.FS

// embeddedDist returns the SPA compiled into the binary via the
// studioembed tag: web/dist copied to cmd/studio-api/dist before the go
// build. Image builds are the only consumer — a plain go build never
// sets the tag, so the source tree needs no dist to compile.
func embeddedDist() fs.FS { return builtDist }

// embeddedDistAvailable reports whether the build carries a dist.
const embeddedDistAvailable = true

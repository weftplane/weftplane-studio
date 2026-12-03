//go:build !studioembed

package main

import "io/fs"

// embeddedDist returns the SPA compiled into the binary. The studioembed
// tag is set by image builds that copy web/dist next to this package;
// without it the SPA is served from STUDIO_STATIC_DIR only.
func embeddedDist() fs.FS { return nil }

// embeddedDistAvailable reports whether the build carries a dist at all;
// tests use it to skip the no-source posture, which cannot exist under
// the studioembed tag.
const embeddedDistAvailable = false

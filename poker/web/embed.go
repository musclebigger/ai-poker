// Package web holds the static front end: two HTML entry points (player and
// admin console), their scripts and the shared stylesheet.
//
// Go's embed directive cannot reach outside its own package directory, so the
// assets live next to this file and the HTTP layer only ever sees an fs.FS. That
// keeps the backend ignorant of which files exist, and lets the front end be
// served from disk (POKER_WEB_DIR) or by a separate static host instead.
package web

import (
	"embed"
	"io/fs"
)

//go:embed *.html *.js *.css cards vendor
var files embed.FS

// FS returns the packaged front end, rooted at this directory.
func FS() fs.FS {
	return files
}

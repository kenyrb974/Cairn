// Package assets embeds the stylesheet and the fonts, for the console and
// for the customer portal, which must not import the console.
package assets

import (
	"embed"
	"io/fs"
)

//go:embed static
var files embed.FS

// Files is the content of the static folder.
func Files() fs.FS {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err) // the folder is embedded
	}
	return sub
}

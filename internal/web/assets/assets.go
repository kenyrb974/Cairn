// Package assets embeds the stylesheet and the fonts, for the console and
// for the customer portal, which must not import the console.
package assets

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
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

// URL is the address of one of them, with a mark of its content: browsers
// keep it, and take the new one after an update.
func URL(name string) (string, error) {
	b, err := files.ReadFile("static/" + name)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "/static/" + name + "?v=" + hex.EncodeToString(sum[:6]), nil
}

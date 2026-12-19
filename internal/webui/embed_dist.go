//go:build tgui

package webui

import (
	"embed"
	"io/fs"
)

// With the tgui build tag the binary embeds the built admin UI from
// internal/webui/dist, which the release build step fills (docs/guide.md,
// "Building with the admin UI"). The folder is not tracked; a tgui build
// without it fails to compile, so a release cannot ship without the UI by
// mistake.

//go:embed dist
var dist embed.FS

func embedded() (fs.FS, bool) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic("webui: " + err.Error())
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		panic("webui: the embedded UI has no index.html")
	}
	return sub, true
}

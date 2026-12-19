//go:build !tgui

package webui

import (
	"embed"
	"io/fs"
)

// Without the tgui build tag the binary embeds only a page that says the UI
// was not built, so Go builds and tests never need Node or a UI build.

//go:embed placeholder
var placeholder embed.FS

func embedded() (fs.FS, bool) {
	sub, err := fs.Sub(placeholder, "placeholder")
	if err != nil {
		panic("webui: " + err.Error())
	}
	return sub, false
}

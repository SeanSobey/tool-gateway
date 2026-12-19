// Command fakebk is the fake backend for tests (internal/fakebackend), as a
// small program of its own. The test packages that run the fake build it
// once into their temp folder (fakebackend.Build) and copy it under the
// names their packs run. It is never part of a release.
package main

import (
	"os"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
)

func main() { os.Exit(fakebackend.Main()) }

// Package buildinfo carries the release version shared by the Natcatty app and
// its natcatty-mcp stdio helper.
//
// Both binaries are linked from the version in mygo.json and must report the
// same value, so the helper can refuse to talk to an app built from a different
// release. The app receives the version through MyGo's extra linker flags:
//
//	MYGO_LDFLAGS="-X github.com/mslxl/natcatty/internal/buildinfo.Version=<version>"
//
// and the helper through its own flags:
//
//	go build -ldflags "-X github.com/mslxl/natcatty/internal/buildinfo.Version=<version>" ./cmd/natcatty-mcp
//
// A source build that passes no flags keeps the "dev" default.
package buildinfo

// Version is the release version. The linker overrides it with -X.
var Version = "dev"

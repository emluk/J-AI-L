// Package images embeds the built-in container templates (Dockerfile and
// template.json per directory) so the worker binary is self-contained.
package images

import "embed"

//go:embed */Dockerfile */template.json
var FS embed.FS

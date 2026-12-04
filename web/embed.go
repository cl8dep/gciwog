// Package web holds the web app. `pnpm build` writes it to dist, which the binary embeds.
// dist/.gitkeep, copied from public/, lets the binary build before the app is built.
package web

import "embed"

//go:embed all:dist
var Dist embed.FS

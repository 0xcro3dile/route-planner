// Package web contains the map page, so that the finished program is a single file.
package web

import _ "embed"

var (
	//go:embed index.html
	Page string
	//go:embed app.js
	Script string // Made from app.ts with "node web/build.mjs"
	//go:embed style.css
	Style string
)

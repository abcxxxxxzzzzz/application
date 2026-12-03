// Package main — 静态资源内嵌
//
// 通过 go:embed 把 templates/ 与 static/ 打进二进制，编译产物即为**单文件**，
// 部署时只需一个可执行文件（外加可选的 .env），不再需要携带模板和静态目录。
//
// 开发期如果想改模板不重新编译，可设置环境变量：
//
//	ASSETS_FROM_DISK=1 go run .
//
// 此时优先读取磁盘上的 templates/ 与 static/（见 routes.Setup）。
package main

import "embed"

// templatesFS 内嵌全部 HTML 模板（templates/*.html）
//
//go:embed templates/*.html
var templatesFS embed.FS

// staticFS 内嵌静态资源目录（static/css/admin.css、static/js/app.js 等）
//
//go:embed static
var staticFS embed.FS

package console

import (
	"io/fs"
	"net/http"

	"embed"
)

//go:embed web
var webFS embed.FS

// static 返回 embed 的控制台前端 (SPA fallback 到 index.html)。
func (s *Server) static() http.Handler {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			// 若文件不存在则回落到 index.html
			if _, err := fs.Stat(sub, r.URL.Path[1:]); err != nil {
				r.URL.Path = "/"
			}
		}
		fileServer.ServeHTTP(w, r)
	})
}

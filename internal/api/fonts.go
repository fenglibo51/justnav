package api

import (
	"io"
	"net/http"
	"strings"

	"justnav/internal/fonts"
)

// handleFontUpload 上传字体文件：POST /api/fonts/upload（multipart，字段 file）
func (s *Server) handleFontUpload(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.storeFor(w, r); !ok {
		return
	}
	if s.Fonts == nil {
		writeErr(w, http.StatusInternalServerError, "字体存储未启用")
		return
	}
	limit := int64(fonts.MaxBytes) + (1 << 20)
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseMultipartForm(limit); err != nil {
		writeErr(w, http.StatusBadRequest, "上传内容过大或格式不对")
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "缺少文件字段 file")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(fonts.MaxBytes)+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "读取上传内容失败")
		return
	}
	if len(data) > fonts.MaxBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "字体文件不能超过 12MB")
		return
	}
	saved, err := s.Fonts.Save(data)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"font": saved,
		// 前端把它写进 settings.fontFamily
		"value":    "custom:" + saved.Name,
		"url":      fonts.URLPrefix + saved.Name,
		"maxBytes": fonts.MaxBytes,
	})
}

// handleFontList 已上传的字体：GET /api/fonts
func (s *Server) handleFontList(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.storeFor(w, r); !ok {
		return
	}
	if s.Fonts == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "fonts": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"fonts": s.Fonts.List(),
	})
}

// handleFontFile 取字体文件：GET /api/fonts/custom/<name>
// 内容哈希命名 → 可以给浏览器发 immutable 长缓存。
func (s *Server) handleFontFile(w http.ResponseWriter, r *http.Request) {
	if s.Fonts == nil {
		http.NotFound(w, r)
		return
	}
	name := r.PathValue("name")
	p, ok := s.Fonts.Path(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", fonts.ContentType(strings.ToLower(name)))
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	// 字体是二进制字体容器，不是文档；nosniff 防止被当别的东西解释
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFile(w, r, p)
}

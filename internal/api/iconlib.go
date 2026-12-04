package api

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"justnav/internal/icons"
	"justnav/internal/store"
	"justnav/internal/svgscan"
)

// handleIconSearch 在线图标库搜索：GET /api/icons/search?q=plex&limit=60
func (s *Server) handleIconSearch(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.storeFor(w, r); !ok {
		return
	}
	if s.IconLib == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "图标库未启用"})
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := 60
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	items, err := s.IconLib.Search(ctx, q, limit)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"count": s.IconLib.Count(ctx),
		"items": items,
	})
}

// handleIconGet 图标代理：GET /api/icons/get?name=plex
// 服务端拉一次并落盘缓存，前端只认同源 URL —— 换设备/换网络都一样能用。
func (s *Server) handleIconGet(w http.ResponseWriter, r *http.Request) {
	if s.IconLib == nil {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	name = strings.TrimSuffix(name, ".svg")
	name = strings.TrimSuffix(name, ".png")
	if name == "" {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	body, ct, err := s.IconLib.Get(ctx, name)
	if err != nil {
		http.Error(w, "找不到图标", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", ct)
	// 图标基本不变：缓存一周，省得每次开页面都来回打
	w.Header().Set("Cache-Control", "public, max-age=604800")
	// SVG 是唯一会被浏览器当「文档」渲染的图标格式：谁把 /api/icons/get
	// 的链接直接打开，浏览器就在 JustNav 自己的源下渲染它 —— 里面的脚本
	// 能读 cookie、能调写接口。icons.svgUnsafe 已经按 XML 解析结果拦了
	// script / on* 事件 / 伪协议，但那是黑名单，不能当唯一边界。
	//
	// 这条 CSP 把它关进沙箱：就算漏过黑名单，脚本也执行不了。PNG 是位图，
	// 没有执行能力，不需要。style-src 放开内联是为了让图标自己的样式生效。
	if strings.HasPrefix(ct, "image/svg") {
		w.Header().Set("Content-Security-Policy", svgscan.CSP)
		w.Header().Set("X-Content-Type-Options", "nosniff")
	}
	w.Write(body)
}

// handleCustomIconUpload 用户自己上传图标：POST /api/icons/upload（multipart，字段 file）
// 落盘在 <data>/custom-icons，文件名是内容哈希 —— 同一张图传两次只存一份。
func (s *Server) handleCustomIconUpload(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.storeFor(w, r); !ok {
		return
	}
	if s.CustomIcons == nil {
		writeErr(w, http.StatusInternalServerError, "自定义图标未启用")
		return
	}
	// 请求体上限比文件上限略大（multipart 有边界和表单开销）
	limit := int64(icons.MaxCustomBytes) + (1 << 20)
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

	data, err := io.ReadAll(io.LimitReader(f, int64(icons.MaxCustomBytes)+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "读取上传内容失败")
		return
	}
	if len(data) > icons.MaxCustomBytes {
		writeErr(w, http.StatusRequestEntityTooLarge,
			"图标不能超过 2MB，压一下再传")
		return
	}

	saved, err := s.CustomIcons.Save(data)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"icon":           saved, // 前端把 saved.url 写进条目 icon 字段
		"minRecommendPx": icons.MinRecommendPx,
		"maxBytes":       icons.MaxCustomBytes,
	})
}

// handleCustomIconCleanup 清理没有被任何条目引用的自定义图标：POST /api/icons/cleanup
// 「引用」按所有账号的 nav.json 里 icon 字段是否以 /api/icons/custom/ 开头统计。
func (s *Server) handleCustomIconCleanup(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.storeFor(w, r); !ok {
		return
	}
	if s.CustomIcons == nil {
		writeErr(w, http.StatusInternalServerError, "自定义图标未启用")
		return
	}
	ids := make([]string, 0, 4)
	if s.Cfg.AuthEnabled && s.Auth != nil {
		for _, pu := range s.Auth.List() {
			ids = append(ids, pu.ID)
		}
	} else {
		ids = append(ids, store.LocalUserID)
	}

	used := map[string]bool{}
	for _, uid := range ids {
		st, err := s.Store.For(uid)
		if err != nil {
			// ⚠️ 读不出某个账号的数据就整体放弃清理。
			// 这时它的图标在内存里看着「没人引用」，真删了就是删用户数据。
			writeErr(w, http.StatusConflict,
				"有账号的数据读不出来（"+uid+"），为了不误删先不清理")
			return
		}
		for _, it := range st.List() {
			if name, ok := strings.CutPrefix(it.Icon, icons.CustomURLPrefix); ok && name != "" {
				used[name] = true
			}
		}
	}

	var dead []string
	total := 0
	for _, name := range s.CustomIcons.List() {
		total++
		if !used[name] {
			dead = append(dead, name)
		}
	}
	removed, freed := s.CustomIcons.Remove(dead)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"total":   total,
		"kept":    total - removed,
		"removed": removed,
		"freed":   freed,
	})
}

// handleCustomIcon 取用户上传的图标：GET /api/icons/custom/<name>
// 名字只可能是 <16位哈希>.<ext>，别的形式直接 404（路径穿越挡在 CustomStore.Path 里）。
func (s *Server) handleCustomIcon(w http.ResponseWriter, r *http.Request) {
	if s.CustomIcons == nil {
		http.NotFound(w, r)
		return
	}
	name := r.PathValue("name")
	p, ok := s.CustomIcons.Path(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	// 文件名带内容哈希，内容一变名字就变 → 可以放心 immutable
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// 跟 /api/icons/get 一样：SVG 会被浏览器当文档渲染，落盘时已经过 svgscan，
	// 这里再加一层 sandbox CSP，黑名单漏了也执行不起来。
	if strings.HasSuffix(name, ".svg") {
		w.Header().Set("Content-Security-Policy", svgscan.CSP)
	}
	http.ServeFile(w, r, p)
}

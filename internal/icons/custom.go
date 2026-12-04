package icons

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // 注册解码器：DecodeConfig 只认注册过的格式
	_ "image/jpeg" // 同上
	_ "image/png"  // 同上
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"justnav/internal/svgscan"
)

// 用户上传的自定义图标。
//
// 跟上面那套「在线图标库」是两回事：
//   - 在线图标库（Client）从 jsDelivr 拉 homarr 的图标，缓存在 <data>/iconcache
//   - 这里存的是【用户自己传的图】，落在 <data>/custom-icons，属于用户数据，别混着清
//
// 文件名用内容哈希（sha1 前 16 位）而不是原文件名：
//   - 天然去重（同一张图传两次存一份）
//   - 不可能路径穿越、不可能重名覆盖
//   - 内容变了必然换名，所以可以给浏览器发 immutable 长缓存

const (
	// MaxCustomBytes 单个图标文件上限。图标是 32~256px 的小图，2MB 已经非常宽松
	MaxCustomBytes = 2 << 20
	// MaxCustomPixels 像素上限：防止「20000×20000 的空白 PNG 只有几 KB」这种解码炸弹
	MaxCustomPixels = 1024 * 1024
	// MinRecommendPx 低于这个边长就不太够看，前端据此提示
	MinRecommendPx = 128

	// CustomURLPrefix 自定义图标的站内前缀，条目 icon 字段里存的就是它 + 文件名
	CustomURLPrefix = "/api/icons/custom/"

	customSubdir = "custom-icons"
)

// 文件名只可能是 save() 生成的那种，别的形式一律不认 —— 顺带把路径穿越挡在正则里
var customNameRe = regexp.MustCompile(`^[a-f0-9]{16}\.(png|jpg|gif|webp|svg)$`)

// CustomSaved 是一次上传的结果。
type CustomSaved struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Format string `json:"format"`
	Width  int    `json:"width"`  // webp 拿不到（标准库没有解码器），是 0
	Height int    `json:"height"` // 同上
	Bytes  int    `json:"bytes"`
}

// CustomStore 管自定义图标目录。
type CustomStore struct {
	dir string
}

// NewCustomStore dataRoot 是 <data> 目录（跟 nav.json / iconcache 同级）。
func NewCustomStore(dataRoot string) *CustomStore {
	return &CustomStore{dir: filepath.Join(dataRoot, customSubdir)}
}

// Dir 返回落盘目录，排错时用。
func (c *CustomStore) Dir() string { return c.dir }

// Save 校验并落盘，返回可以拼进 Item.icon 的站内路径。
func (c *CustomStore) Save(data []byte) (CustomSaved, error) {
	if len(data) == 0 {
		return CustomSaved{}, errors.New("上传内容为空")
	}
	if len(data) > MaxCustomBytes {
		return CustomSaved{}, fmt.Errorf("图标超过 %d KB，压一下再传", MaxCustomBytes>>10)
	}
	ext, w, h, err := sniffIcon(data)
	if err != nil {
		return CustomSaved{}, err
	}

	sum := sha1.Sum(data)
	name := hex.EncodeToString(sum[:])[:16] + "." + ext
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return CustomSaved{}, err
	}
	final := filepath.Join(c.dir, name)
	// 同一张图重复上传：文件已经在就跳过写盘（不是错误）
	if st, err := os.Stat(final); err == nil && st.Size() == int64(len(data)) {
		return CustomSaved{Name: name, URL: CustomURLPrefix + name,
			Format: ext, Width: w, Height: h, Bytes: len(data)}, nil
	}

	tmp, err := os.CreateTemp(c.dir, ".icon-*.tmp")
	if err != nil {
		return CustomSaved{}, err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return CustomSaved{}, err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return CustomSaved{}, err
	}
	_ = os.Chmod(tmpName, 0o644)
	// 原子替换：上传到一半断掉不会留半张图
	if err := os.Rename(tmpName, final); err != nil {
		os.Remove(tmpName)
		return CustomSaved{}, err
	}
	return CustomSaved{Name: name, URL: CustomURLPrefix + name,
		Format: ext, Width: w, Height: h, Bytes: len(data)}, nil
}

// List 返回目录里所有合法图标文件名（没有目录时返回空）。
func (c *CustomStore) List() []string {
	ents, err := os.ReadDir(c.dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() || !customNameRe.MatchString(e.Name()) {
			continue
		}
		out = append(out, e.Name())
	}
	return out
}

// Remove 删掉指定文件，返回删掉的个数和总字节数。
// 名字不合法的直接跳过 —— 绝不按外部传进来的路径拼 filepath。
func (c *CustomStore) Remove(names []string) (int, int64) {
	var n int
	var bytes int64
	for _, name := range names {
		if !customNameRe.MatchString(name) {
			continue
		}
		p := filepath.Join(c.dir, name)
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		if err := os.Remove(p); err != nil {
			continue
		}
		n++
		bytes += st.Size()
	}
	return n, bytes
}

// Path 把 URL 里的名字换成磁盘路径。名字非法 / 文件不存在都返回 false。
func (c *CustomStore) Path(name string) (string, bool) {
	if !customNameRe.MatchString(name) {
		return "", false
	}
	p := filepath.Join(c.dir, name)
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	return p, true
}

// sniffIcon 判真实格式（不看扩展名、不看 Content-Type），返回扩展名与像素尺寸。
func sniffIcon(data []byte) (string, int, int, error) {
	if looksLikeSVG(data) {
		// 跟 /api/icons/get、/api/favicon 一条线：SVG 是唯一会被浏览器当文档
		// 渲染的图标格式，带脚本的一律不收。黑名单不是唯一边界 —— handler 里
		// 还会给 .svg 响应加 sandbox CSP。
		if svgscan.Unsafe(data) {
			return "", 0, 0, errors.New("这个 SVG 里含可执行脚本，不收")
		}
		w, h := svgSize(data)
		return "svg", w, h, nil
	}

	if cfg, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		var ext string
		switch format {
		case "png":
			ext = "png"
		case "jpeg":
			ext = "jpg"
		case "gif":
			ext = "gif"
		default:
			return "", 0, 0, fmt.Errorf("不支持 %s 格式，用 png / jpg / gif / webp / svg", format)
		}
		if cfg.Width <= 0 || cfg.Height <= 0 {
			return "", 0, 0, errors.New("图片尺寸无效")
		}
		if cfg.Width*cfg.Height > MaxCustomPixels {
			return "", 0, 0, fmt.Errorf("图片太大（%d×%d），图标压到 %d 像素以内就够",
				cfg.Width, cfg.Height, MaxCustomPixels)
		}
		return ext, cfg.Width, cfg.Height, nil
	}

	// webp：标准库没有解码器，DecodeConfig 认不出来，只能看文件头
	if isWebP(data) {
		return "webp", 0, 0, nil
	}
	return "", 0, 0, errors.New("不是可识别的图片（支持 png / jpg / gif / webp / svg）")
}

// looksLikeSVG 先做文本判据，避免把「前 512 字节里有 <svg 的 HTML」当成图标。
func looksLikeSVG(data []byte) bool {
	head := data
	if len(head) > 1024 {
		head = head[:1024]
	}
	low := strings.ToLower(strings.TrimSpace(string(head)))
	if strings.HasPrefix(low, "<!doctype html") || strings.HasPrefix(low, "<html") {
		return false
	}
	if strings.HasPrefix(low, "<svg") || (strings.HasPrefix(low, "<?xml") && strings.Contains(low, "<svg")) {
		return true
	}
	return false
}

// svgSize 从 width/height/viewBox 里抠尺寸。拿不到就返回 0（前端只提示「未知」）。
func svgSize(data []byte) (int, int) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return 0, 0
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if !strings.EqualFold(se.Name.Local, "svg") {
			return 0, 0
		}
		var w, h int
		var vb string
		for _, a := range se.Attr {
			switch strings.ToLower(a.Name.Local) {
			case "width":
				w = leadingPx(a.Value)
			case "height":
				h = leadingPx(a.Value)
			case "viewbox":
				vb = a.Value
			}
		}
		if (w <= 0 || h <= 0) && vb != "" {
			f := strings.Fields(strings.ReplaceAll(vb, ",", " "))
			if len(f) == 4 {
				if v, err := strconv.ParseFloat(f[2], 64); err == nil && v > 0 {
					w = int(v + 0.5)
				}
				if v, err := strconv.ParseFloat(f[3], 64); err == nil && v > 0 {
					h = int(v + 0.5)
				}
			}
		}
		return w, h
	}
}

// leadingPx 把 "256" / "256px" / "12.5em" 里的数字抠出来；"100%" 这类相对值当未知。
func leadingPx(s string) int {
	s = strings.TrimSpace(strings.ToLower(s))
	if strings.HasSuffix(s, "%") {
		return 0
	}
	end := 0
	for end < len(s) && (s[end] == '.' || (s[end] >= '0' && s[end] <= '9')) {
		end++
	}
	if end == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(s[:end], 64)
	if err != nil || v <= 0 {
		return 0
	}
	return int(v + 0.5)
}

// isWebP 只认 RIFF....WEBP 这个壳。
func isWebP(data []byte) bool {
	return len(data) >= 12 &&
		string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP"
}

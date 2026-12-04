package icons

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 0x40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("造 png 失败: %v", err)
	}
	return buf.Bytes()
}

func TestCustomSaveAcceptsPNG(t *testing.T) {
	cs := NewCustomStore(t.TempDir())
	data := makePNG(t, 256, 256)

	saved, err := cs.Save(data)
	if err != nil {
		t.Fatalf("应接受 png: %v", err)
	}
	if saved.Width != 256 || saved.Height != 256 {
		t.Errorf("尺寸应为 256x256，得到 %dx%d", saved.Width, saved.Height)
	}
	if saved.Format != "png" {
		t.Errorf("格式应为 png，得到 %s", saved.Format)
	}
	if saved.URL != "/api/icons/custom/"+saved.Name {
		t.Errorf("URL 不对: %s", saved.URL)
	}
	if _, ok := cs.Path(saved.Name); !ok {
		t.Error("落盘后 Path() 应能取到")
	}
	raw, err := os.ReadFile(filepath.Join(cs.Dir(), saved.Name))
	if err != nil || !bytes.Equal(raw, data) {
		t.Errorf("文件内容应与上传字节一致（err=%v）", err)
	}
}

func TestCustomSaveDedupesByContent(t *testing.T) {
	cs := NewCustomStore(t.TempDir())
	data := makePNG(t, 128, 128)

	a, err := cs.Save(data)
	if err != nil {
		t.Fatal(err)
	}
	b, err := cs.Save(data)
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != b.Name {
		t.Errorf("同一张图应复用同一个文件，得到 %s / %s", a.Name, b.Name)
	}
	ents, _ := os.ReadDir(cs.Dir())
	if len(ents) != 1 {
		t.Errorf("目录里应该只有 1 个文件，实际 %d 个", len(ents))
	}
}

func TestCustomSaveRejectsNonImage(t *testing.T) {
	cs := NewCustomStore(t.TempDir())
	for _, bad := range []string{
		"<html><body>not an image</body></html>",
		"just some text",
		"",
	} {
		if _, err := cs.Save([]byte(bad)); err == nil {
			t.Errorf("应拒绝非图片内容: %q", bad)
		}
	}
	if ents, _ := os.ReadDir(cs.Dir()); len(ents) != 0 {
		t.Errorf("失败时不该产生文件，实际 %d 个", len(ents))
	}
}

func TestCustomSaveRejectsExecutableSVG(t *testing.T) {
	cs := NewCustomStore(t.TempDir())
	evil := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload = "alert(1)"></svg>`)
	if _, err := cs.Save(evil); err == nil {
		t.Error("带 onload 的 SVG 应被拒绝")
	}
}

func TestCustomSaveAcceptsCleanSVG(t *testing.T) {
	cs := NewCustomStore(t.TempDir())
	clean := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 48 48"><circle cx="24" cy="24" r="20" fill="#4f6ef7"/></svg>`)

	saved, err := cs.Save(clean)
	if err != nil {
		t.Fatalf("干净 SVG 应被接受: %v", err)
	}
	if saved.Format != "svg" || !strings.HasSuffix(saved.Name, ".svg") {
		t.Errorf("应为 svg: %+v", saved)
	}
	// 没有 width/height，回退 viewBox
	if saved.Width != 48 || saved.Height != 48 {
		t.Errorf("应从 viewBox 读出 48x48，得到 %dx%d", saved.Width, saved.Height)
	}
}

func TestCustomSVGSizeFromWidthHeight(t *testing.T) {
	w, h := svgSize([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="256px" height="128"></svg>`))
	if w != 256 || h != 128 {
		t.Errorf("应为 256x128，得到 %dx%d", w, h)
	}
	// 相对单位当未知，不瞎猜
	if w, h := svgSize([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="100%" height="100%"></svg>`)); w != 0 || h != 0 {
		t.Errorf("百分比宽度应视为未知，得到 %dx%d", w, h)
	}
}

func TestCustomSaveRejectsHugePixels(t *testing.T) {
	cs := NewCustomStore(t.TempDir())
	// 1100×1000 = 110 万像素 > 100 万上限
	if _, err := cs.Save(makePNG(t, 1100, 1000)); err == nil {
		t.Error("超过像素上限应被拒绝")
	}
}

func TestCustomSaveRejectsOversize(t *testing.T) {
	cs := NewCustomStore(t.TempDir())
	big := bytes.Repeat([]byte("x"), MaxCustomBytes+1)
	if _, err := cs.Save(big); err == nil || !strings.Contains(err.Error(), "KB") {
		t.Errorf("超过体积上限应被拒绝并提示 KB，得到 %v", err)
	}
}

func TestCustomSaveAcceptsWebPHeader(t *testing.T) {
	cs := NewCustomStore(t.TempDir())
	// 标准库没有 webp 解码器，只能认壳；尺寸留空由前端按「未知」处理
	webp := append([]byte("RIFF\x00\x00\x00\x00WEBP"), bytes.Repeat([]byte{0}, 32)...)
	saved, err := cs.Save(webp)
	if err != nil {
		t.Fatalf("webp 壳应被接受: %v", err)
	}
	if saved.Format != "webp" || saved.Width != 0 || saved.Height != 0 {
		t.Errorf("webp 应无尺寸信息: %+v", saved)
	}
}

func TestCustomPathRejectsBadNames(t *testing.T) {
	cs := NewCustomStore(t.TempDir())
	if _, err := cs.Save(makePNG(t, 64, 64)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"", "..", "../nav.json", "../../etc/passwd",
		"0123456789abcdef.png/../../nav.json",
		"notahash.png", "0123456789abcdef.exe",
	} {
		if p, ok := cs.Path(bad); ok {
			t.Errorf("非法名字应被拒绝: %q → %s", bad, p)
		}
	}
	// 合法格式但文件不存在 → 也是 false
	if _, ok := cs.Path("0123456789abcdef.png"); ok {
		t.Error("不存在的文件应为 false")
	}
}

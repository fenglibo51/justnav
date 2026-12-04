package wallpaper

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func makePNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 0x60, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestSaveCustomWallAcceptsPNG(t *testing.T) {
	m := NewManager(t.TempDir(), t.TempDir())
	w, h, name, err := m.SaveCustomWall("u1", makePNG(800, 600))
	if err != nil {
		t.Fatalf("应接受 png: %v", err)
	}
	if w != 800 || h != 600 {
		t.Errorf("尺寸应为 800x600, got %dx%d", w, h)
	}
	if name == "" || !customWallRe.MatchString(name) {
		t.Errorf("文件名应是 <hash>.jpg，得到 %q", name)
	}
	p, ok := m.CustomWallPath("u1", name)
	if !ok {
		t.Fatal("落盘后 CustomWallPath 应能取到")
	}
	if st, err := os.Stat(p); err != nil || st.Size() == 0 {
		t.Errorf("文件应为非空（err=%v）", err)
	}
	raw, _ := os.ReadFile(p)
	if _, format, err := image.DecodeConfig(bytes.NewReader(raw)); err != nil || format != "jpeg" {
		t.Errorf("应重编码为 jpeg, got %s err=%v", format, err)
	}
	if !m.HasCustom("u1") {
		t.Error("落盘后 HasCustom 应为 true")
	}
}

func TestSaveCustomWallRejectsNonImage(t *testing.T) {
	m := NewManager(t.TempDir(), t.TempDir())
	if _, _, _, err := m.SaveCustomWall("u1", []byte("<html>not an image</html>")); err == nil {
		t.Error("HTML 应被拒绝")
	}
	if m.HasCustom("u1") {
		t.Error("失败时不该产生文件")
	}
}

func TestSaveCustomWallRejectsHugePixels(t *testing.T) {
	m := NewManager(t.TempDir(), t.TempDir())
	// 6000×5000 = 3000 万像素 > 2400 万
	if _, _, _, err := m.SaveCustomWall("u1", makePNG(6000, 5000)); err == nil {
		t.Error("超过像素上限应被拒绝")
	}
}

// 多张共存 + 同图去重
func TestSaveCustomWallKeepsMultiple(t *testing.T) {
	m := NewManager(t.TempDir(), t.TempDir())
	_, _, n1, err := m.SaveCustomWall("u1", makePNG(100, 100))
	if err != nil {
		t.Fatal(err)
	}
	_, _, n2, err := m.SaveCustomWall("u1", makePNG(200, 200))
	if err != nil {
		t.Fatal(err)
	}
	if n1 == n2 {
		t.Error("两张不同的图不该同名")
	}
	list := m.ListCustomWalls("u1")
	if len(list) != 2 {
		t.Errorf("应有两张，实际 %d", len(list))
	}
	// 同一张再传一次 → 复用，不产生第 3 个文件
	_, _, n3, err := m.SaveCustomWall("u1", makePNG(100, 100))
	if err != nil {
		t.Fatal(err)
	}
	if n3 != n1 {
		t.Errorf("同一张图应复用文件名，得到 %s / %s", n3, n1)
	}
	if got := len(m.ListCustomWalls("u1")); got != 2 {
		t.Errorf("去重后仍应是 2 张，实际 %d", got)
	}
}

// 旧版单文件 wallpaper.jpg 要能被读出来，并自动迁进 walls/
func TestLegacyCustomWallMigrates(t *testing.T) {
	customRoot := t.TempDir()
	m := NewManager(t.TempDir(), customRoot)
	legacy := m.LegacyCustomPath("u1")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, makePNG(64, 48), 0o644); err != nil {
		t.Fatal(err)
	}
	if !m.HasCustom("u1") {
		t.Error("旧结构也要算「有自定义壁纸」")
	}
	list := m.ListCustomWalls("u1")
	if len(list) != 1 {
		t.Fatalf("迁移后应有 1 张，实际 %d", len(list))
	}
	if _, ok := m.CustomWallPath("u1", list[0].Name); !ok {
		t.Error("迁移出来的文件应该取得到")
	}
	// 迁移只做一次：再列一次还是 1 张
	if got := len(m.ListCustomWalls("u1")); got != 1 {
		t.Errorf("重复迁移了，实际 %d 张", got)
	}
}

func TestCustomWallPathRejectsBadNames(t *testing.T) {
	m := NewManager(t.TempDir(), t.TempDir())
	if _, _, _, err := m.SaveCustomWall("u1", makePNG(80, 60)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "..", "../wallpaper.jpg", "abc.jpg",
		"0123456789abcdef.png", "0123456789abcdef.jpg/../../nav.json"} {
		if p, ok := m.CustomWallPath("u1", bad); ok {
			t.Errorf("非法名字应被拒绝: %q → %s", bad, p)
		}
	}
	// 合法格式但不存在
	if _, ok := m.CustomWallPath("u1", "0123456789abcdef.jpg"); ok {
		t.Error("不存在的文件应为 false")
	}
}

// 自定义图不能被日期清理删掉
func TestCleanupKeepsCustomWall(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, t.TempDir())
	if _, _, _, err := m.SaveCustomWall("u1", makePNG(50, 50)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := m.SaveCustomWall("u1", makePNG(60, 60)); err != nil {
		t.Fatal(err)
	}
	writeFake(t, dir, day(-90)+".jpg", 100)

	if _, err := m.Cleanup(30, 1); err != nil {
		t.Fatal(err)
	}
	if !m.HasCustom("u1") {
		t.Error("自定义壁纸被清理掉了")
	}
	if got := len(m.ListCustomWalls("u1")); got != 2 {
		t.Errorf("清理后两张都该在，实际 %d", got)
	}
}

// 两个用户的自定义壁纸必须互不影响
func TestCustomWallIsolatedPerUser(t *testing.T) {
	m := NewManager(t.TempDir(), t.TempDir())
	if _, _, _, err := m.SaveCustomWall("u1", makePNG(120, 90)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := m.SaveCustomWall("u2", makePNG(60, 40)); err != nil {
		t.Fatal(err)
	}
	if len(m.ListCustomWalls("u1")) != 1 || len(m.ListCustomWalls("u2")) != 1 {
		t.Fatal("两个人各该有 1 张")
	}
	// u1 的图不能拿 u2 的名字去取
	n1 := m.ListCustomWalls("u1")[0].Name
	n2 := m.ListCustomWalls("u2")[0].Name
	if n1 == n2 {
		t.Error("不同内容的图不该同名")
	}
	if p, ok := m.CustomWallPath("u2", n1); ok {
		t.Errorf("u1 的文件不该在 u2 名下取到: %s", p)
	}
	if m.HasCustom("u3") {
		t.Error("没上传过的用户不该有壁纸")
	}
}

package fonts

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 造一个「文件头合法」的假字体：只验证魔数判定，不要求真能渲染
func fakeFont(magic string) []byte {
	b := make([]byte, 64)
	copy(b, magic)
	for i := 4; i < len(b); i++ {
		b[i] = byte(i)
	}
	return b
}

func TestSaveAcceptsknownContainers(t *testing.T) {
	cases := []struct{ magic, want string }{
		{"wOF2", "woff2"},
		{"wOFF", "woff"},
		{"OTTO", "otf"},
		{"\x00\x01\x00\x00", "ttf"},
		{"true", "ttf"},
	}
	for _, c := range cases {
		st := NewStore(t.TempDir())
		saved, err := st.Save(fakeFont(c.magic))
		if err != nil {
			t.Errorf("%s 应被接受: %v", c.want, err)
			continue
		}
		if saved.Ext != c.want {
			t.Errorf("魔数 %q 应判成 %s，得到 %s", c.magic, c.want, saved.Ext)
		}
		if !strings.HasSuffix(saved.Name, "."+c.want) {
			t.Errorf("文件名应以 .%s 结尾: %s", c.want, saved.Name)
		}
		if p, ok := st.Path(saved.Name); !ok || p == "" {
			t.Error("落盘后应能取到路径")
		}
	}
}

func TestSaveRejectsNonFont(t *testing.T) {
	st := NewStore(t.TempDir())
	for _, bad := range [][]byte{
		[]byte("<!DOCTYPE html><html>nope</html>"),
		[]byte("PK\x03\x04 zip file"),
		bytes.Repeat([]byte("x"), 100),
		{},
	} {
		if _, err := st.Save(bad); err == nil {
			t.Errorf("应拒绝非字体内容: %q", string(bad[:min(12, len(bad))]))
		}
	}
	if ents, _ := os.ReadDir(st.Dir()); len(ents) != 0 {
		t.Errorf("失败时不该产生文件，实际 %d 个", len(ents))
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestSaveRejectsOversize(t *testing.T) {
	st := NewStore(t.TempDir())
	big := make([]byte, MaxBytes+1)
	copy(big, "wOF2")
	if _, err := st.Save(big); err == nil || !strings.Contains(err.Error(), "MB") {
		t.Errorf("超过体积上限应被拒绝并提示 MB，得到 %v", err)
	}
}

func TestSaveDedupesByContent(t *testing.T) {
	st := NewStore(t.TempDir())
	a, err := st.Save(fakeFont("wOF2"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Save(fakeFont("wOF2"))
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != b.Name {
		t.Errorf("同一份内容应复用文件名: %s / %s", a.Name, b.Name)
	}
	if got := len(st.List()); got != 1 {
		t.Errorf("目录里应只有 1 个文件，实际 %d", got)
	}
}

func TestPathRejectsBadNames(t *testing.T) {
	st := NewStore(t.TempDir())
	if _, err := st.Save(fakeFont("wOF2")); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "..", "../font.ttf", "abc.ttf",
		"0123456789abcdef.exe", "0123456789abcdef.ttf/../../nav.json"} {
		if p, ok := st.Path(bad); ok {
			t.Errorf("非法名字应被拒绝: %q → %s", bad, p)
		}
	}
}

func TestContentType(t *testing.T) {
	for name, want := range map[string]string{
		"a.woff2": "font/woff2", "a.woff": "font/woff",
		"a.otf": "font/otf", "a.ttf": "font/ttf",
	} {
		if got := ContentType(filepath.Join("/x", name)); got != want {
			t.Errorf("%s → %s，期望 %s", name, got, want)
		}
	}
}

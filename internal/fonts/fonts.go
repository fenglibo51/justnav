// Package fonts 存用户自己上传的字体文件（全局字体设置用）。
//
// 为什么要单独一个目录：跟图标一样，这属于用户数据，不能跟缓存混在一起。
// 位置：<data>/fonts/<sha1前16>.<ext>
//
// 只认真正的字体容器（看文件头魔数，不看扩展名）：
//
//	woff2  wOF2      woff   wOFF      ttf  0x00010000 / "true"      otf  OTTO
//
// 字体文件本身不能执行代码，但体积很容易失控 —— 中文全字库动辄 10MB+，所以限 12MB。
package fonts

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	// MaxBytes 单个字体文件上限。中文全字库 ttf 常见 10~18MB，12MB 够放下一款精简楷体
	MaxBytes = 12 << 20

	fontSubdir = "fonts"
)

// URLPrefix 字体文件的站内前缀，settings.fontFamily 里存 "custom:<文件名>"
const URLPrefix = "/api/fonts/custom/"

var fontNameRe = regexp.MustCompile(`^[a-f0-9]{16}\.(woff2|woff|ttf|otf)$`)

// Font 是一个已上传的字体。
type Font struct {
	Name  string `json:"name"`
	Ext   string `json:"ext"`
	Bytes int64  `json:"bytes"`
	At    int64  `json:"at"`
}

type Store struct{ dir string }

func NewStore(dataRoot string) *Store {
	return &Store{dir: filepath.Join(dataRoot, fontSubdir)}
}

func (s *Store) Dir() string { return s.dir }

// Save 校验魔数 → 内容哈希命名 → 原子落盘。
func (s *Store) Save(data []byte) (Font, error) {
	if len(data) < 12 {
		return Font{}, errors.New("上传内容为空")
	}
	if len(data) > MaxBytes {
		return Font{}, fmt.Errorf("字体文件超过 %d MB，换精简版再传", MaxBytes>>20)
	}
	ext, err := sniffFont(data)
	if err != nil {
		return Font{}, err
	}
	sum := sha1.Sum(data)
	name := hex.EncodeToString(sum[:])[:16] + "." + ext
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return Font{}, err
	}
	final := filepath.Join(s.dir, name)
	if st, err := os.Stat(final); err == nil && st.Size() == int64(len(data)) {
		return Font{Name: name, Ext: ext, Bytes: st.Size(), At: st.ModTime().Unix()}, nil
	}
	tmp, err := os.CreateTemp(s.dir, ".font-*.tmp")
	if err != nil {
		return Font{}, err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return Font{}, err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return Font{}, err
	}
	_ = os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, final); err != nil {
		os.Remove(tmpName)
		return Font{}, err
	}
	st, _ := os.Stat(final)
	at := int64(0)
	var bytes int64 = int64(len(data))
	if st != nil {
		at = st.ModTime().Unix()
		bytes = st.Size()
	}
	return Font{Name: name, Ext: ext, Bytes: bytes, At: at}, nil
}

// Path 名字白名单 + 文件存在。
func (s *Store) Path(name string) (string, bool) {
	if !fontNameRe.MatchString(name) {
		return "", false
	}
	p := filepath.Join(s.dir, name)
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return "", false
	}
	return p, true
}

// List 列出已上传的字体（新的在前）。
func (s *Store) List() []Font {
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	out := make([]Font, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() || !fontNameRe.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		ext := strings.TrimPrefix(filepath.Ext(e.Name()), ".")
		out = append(out, Font{Name: e.Name(), Ext: ext, Bytes: info.Size(), At: info.ModTime().Unix()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out
}

// ContentType 给 http.ServeFile 之外的场合用；ServeFile 会自己嗅探，这里只是备着。
func ContentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	case ".otf":
		return "font/otf"
	default:
		return "font/ttf"
	}
}

// sniffFont 只看文件头，不信任扩展名和 Content-Type。
func sniffFont(b []byte) (string, error) {
	if len(b) >= 4 {
		switch string(b[0:4]) {
		case "wOF2":
			return "woff2", nil
		case "wOFF":
			return "woff", nil
		case "OTTO":
			return "otf", nil
		case "true", "ttcf":
			return "ttf", nil
		}
		if b[0] == 0x00 && b[1] == 0x01 && b[2] == 0x00 && b[3] == 0x00 {
			return "ttf", nil
		}
	}
	return "", errors.New("不是可识别的字体（支持 woff2 / woff / ttf / otf）")
}

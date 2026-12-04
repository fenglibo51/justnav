package wallpaper

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	_ "image/png" // 注册 png 解码器（DecodeConfig 只认注册过的格式）
)

// 自定义壁纸：每个账号一个目录，一张一个文件。
//
// 为什么要从「固定 wallpaper.jpg」改成多文件：
// 用户传了第二张以后要能在「我的图」里选、也要能轮换 —— 单文件结构做不到。
// 文件名用内容哈希（sha1 前 16 位）：
//   - 同一张图传两次只存一份
//   - 内容变了名字就变，取图可以放心长缓存
//   - 不可能路径穿越
//
// 旧的那张 wallpaper.jpg（1.4.0 之前只有一张）继续能读：第一次列目录时
// 自动复制进 walls/，旧的留着不清 —— 老的 ?custom=1 链接还能打开。

const customWallSubdir = "walls"

var customWallRe = regexp.MustCompile(`^[a-f0-9]{16}\.jpg$`)

// CustomWall 是「我的图」里的一张。
type CustomWall struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	At    int64  `json:"at"` // 修改时间，用来把最新的排前面
}

func (m *Manager) customWallDir(userID string) string {
	return filepath.Join(m.customRoot, userID, customWallSubdir)
}

// SaveCustomWall 校验 → 重编码 JPEG → 内容哈希命名 → 原子落盘。
func (m *Manager) SaveCustomWall(userID string, data []byte) (int, int, string, error) {
	if userID == "" {
		return 0, 0, "", errors.New("缺少用户标识")
	}
	// 文件类型真伪由 DecodeConfig 判定，这里只挡空包。
	// ⚠️ 不要用「体积太小」当判据：50×50 的纯色 PNG 只有几十字节，是合法图片。
	if len(data) < 8 {
		return 0, 0, "", errors.New("上传内容为空")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, "", fmt.Errorf("不是可识别的图片: %w", err)
	}
	if format != "jpeg" && format != "png" {
		return 0, 0, "", fmt.Errorf("只支持 jpg / png，收到的是 %s", format)
	}
	if cfg.Width*cfg.Height > maxCustomPixels {
		return 0, 0, "", fmt.Errorf("图片太大（%d×%d），请压到 2400 万像素以内", cfg.Width, cfg.Height)
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return 0, 0, "", fmt.Errorf("解码失败: %w", err)
	}
	// 统一重编码成 JPEG：PNG 截图动辄几十 MB，当背景没必要
	var buf bytes.Buffer
	buf.Grow(1 << 20)
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88}); err != nil {
		return 0, 0, "", fmt.Errorf("重编码失败: %w", err)
	}
	out := buf.Bytes()
	sum := sha1.Sum(out)
	name := hex.EncodeToString(sum[:])[:16] + ".jpg"

	dir := m.customWallDir(userID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, 0, "", err
	}
	final := filepath.Join(dir, name)
	// 同一张图重复上传：已经在就不重写（不是错误）
	if st, err := os.Stat(final); err == nil && st.Size() == int64(len(out)) {
		return cfg.Width, cfg.Height, name, nil
	}
	tmp, err := os.CreateTemp(dir, ".wall-*.tmp")
	if err != nil {
		return 0, 0, "", err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return 0, 0, "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return 0, 0, "", err
	}
	_ = os.Chmod(tmpName, 0o644)
	// 原子替换：上传到一半断掉也不会留半张图
	if err := os.Rename(tmpName, final); err != nil {
		os.Remove(tmpName)
		return 0, 0, "", err
	}
	return cfg.Width, cfg.Height, name, nil
}

// ListCustomWalls 列出某个账号传过的壁纸，最新的排前面。
// 第一次调用时顺手把旧的 wallpaper.jpg 迁进 walls/。
func (m *Manager) ListCustomWalls(userID string) []CustomWall {
	if userID == "" {
		return nil
	}
	dir := m.customWallDir(userID)
	ents, err := os.ReadDir(dir)
	if err == nil {
		out := make([]CustomWall, 0, len(ents))
		for _, e := range ents {
			if e.IsDir() || !customWallRe.MatchString(e.Name()) {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			out = append(out, CustomWall{Name: e.Name(), Bytes: info.Size(), At: info.ModTime().Unix()})
		}
		if len(out) > 0 {
			sort.Slice(out, func(i, j int) bool { return out[i].At > out[j].At })
			return out
		}
	}
	// 目录里没有 → 看看有没有旧版那张，有就迁进来（只迁一次，旧的保留）
	if m.migrateLegacyCustom(userID) {
		return m.ListCustomWalls(userID)
	}
	return nil
}

// migrateLegacyCustom 把旧的 <uid>/wallpaper.jpg 复制成 walls/<hash>.jpg。
// 返回是否真的拷了东西。
func (m *Manager) migrateLegacyCustom(userID string) bool {
	legacy := m.LegacyCustomPath(userID)
	data, err := os.ReadFile(legacy)
	if err != nil || len(data) < 8 {
		return false
	}
	sum := sha1.Sum(data)
	name := hex.EncodeToString(sum[:])[:16] + ".jpg"
	dir := m.customWallDir(userID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	dst := filepath.Join(dir, name)
	if _, err := os.Stat(dst); err == nil {
		return false
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return false
	}
	return true
}

// DeleteCustomWall 删掉某一张自己传的壁纸。
// 名字走白名单（^[a-f0-9]{16}\.jpg$），不可能删到目录外的东西。
func (m *Manager) DeleteCustomWall(userID, name string) error {
	if userID == "" {
		return errors.New("缺少用户标识")
	}
	if !customWallRe.MatchString(name) {
		return errors.New("壁纸名不合法")
	}
	p := filepath.Join(m.customWallDir(userID), name)
	if err := os.Remove(p); err != nil {
		if os.IsNotExist(err) {
			return errors.New("这张壁纸不存在")
		}
		return err
	}
	return nil
}

// CustomWallPath 校验名字并确认文件存在。
func (m *Manager) CustomWallPath(userID, name string) (string, bool) {
	if userID == "" || !customWallRe.MatchString(name) {
		return "", false
	}
	p := filepath.Join(m.customWallDir(userID), name)
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return "", false
	}
	return p, true
}

// FirstCustomWall 给老的 ?custom=1 链接兜底：返回最新的那张。
func (m *Manager) FirstCustomWall(userID string) string {
	list := m.ListCustomWalls(userID)
	if len(list) == 0 {
		return ""
	}
	return list[0].Name
}

// HasCustom 这个账号有没有自定义壁纸（新旧两种结构都算）。
func (m *Manager) HasCustom(userID string) bool {
	if m.FirstCustomWall(userID) != "" {
		return true
	}
	st, err := os.Stat(m.LegacyCustomPath(userID))
	return err == nil && st.Size() > 0
}

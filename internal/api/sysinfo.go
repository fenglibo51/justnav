package api

import (
	"bufio"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// HostStats 宿主机（NAS）实时资源占用：CPU / 内存 / 存储池。
// 容器内 /proc/stat 与 /proc/meminfo 直接反映宿主机内核数据，
// 对 s.Cfg.DataDir (/data) 做 Statfs 即为宿主机 /volume1 存储池容量。
type HostStats struct {
	CPUPercent float64 `json:"cpuPercent"`
	MemUsed    uint64  `json:"memUsed"`
	MemTotal   uint64  `json:"memTotal"`
	MemPercent float64 `json:"memPercent"`
	DiskUsed   uint64  `json:"diskUsed"`
	DiskTotal  uint64  `json:"diskTotal"`
	DiskPct    float64 `json:"diskPercent"`
}

// CPU 占用：后台每 2 秒采一次，请求直接读缓存值。
//
// 不能在 handler 里现采：早先的写法是「首次 / 超过 2 分钟没采过 → time.Sleep(120ms)
// 现算一个 120ms 窗口」。4 核机器上 120ms 只有 ~48 个 jiffies，再正好落在
// 「打开页面」那一瞬的请求突发上，读出来就是 90%+，而持续占用其实只有 30% 左右。
// 后台常驻采样把窗口拉到 2 秒，且算的是【请求到来之前】那 2 秒，
// 不会把这次请求自己引起的瞬时负载算进去。
const cpuSampleInterval = 2 * time.Second

type cpuSampler struct {
	once sync.Once

	mu    sync.Mutex
	idle  uint64
	total uint64
	pct   float64
}

var hostCPU = &cpuSampler{}

// StartHostStats 启动宿主机 CPU 采样（幂等）。main 里启动一次，保证页面打开前就有值。
func StartHostStats() { hostCPU.start() }

func (c *cpuSampler) start() {
	c.once.Do(func() { go c.loop() })
}

func (c *cpuSampler) loop() {
	idle, total, ok := readCPUTicks()
	if !ok {
		return // 读不到 /proc/stat（非 Linux）就不转了，Percent 恒为 0
	}
	c.mu.Lock()
	c.idle, c.total = idle, total
	c.mu.Unlock()

	wait := 500 * time.Millisecond // 启动后先快采一次，别让头两秒打开页面看到 0%
	for {
		time.Sleep(wait)
		wait = cpuSampleInterval
		idle, total, ok := readCPUTicks()
		if !ok {
			continue
		}
		c.mu.Lock()
		if total > c.total {
			dIdle := float64(idle - c.idle)
			dTot := float64(total - c.total)
			if dTot > 0 {
				c.pct = clampPct((1.0 - dIdle/dTot) * 100.0)
			}
			c.idle, c.total = idle, total
		}
		c.mu.Unlock()
	}
}

func (c *cpuSampler) Percent() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pct
}

func readCPUTicks() (idle, total uint64, ok bool) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return 0, 0, false
		}
		for i := 1; i < len(fields); i++ {
			v, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				continue
			}
			total += v
			if i == 4 || i == 5 { // idle + iowait
				idle += v
			}
		}
		return idle, total, true
	}
	return 0, 0, false
}

func sampleCPUPercent() float64 {
	hostCPU.start()
	return hostCPU.Percent()
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return float64(int(v*10+0.5)) / 10.0
}

func readMemStats() (used, total uint64, pct float64) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0, 0
	}
	defer f.Close()
	var memTotalKB, memAvailKB, memFreeKB, buffersKB, cachedKB uint64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Fields(sc.Text())
		if len(parts) < 2 {
			continue
		}
		val, err := strconv.ParseUint(parts[1], 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSuffix(parts[0], ":") {
		case "MemTotal":
			memTotalKB = val
		case "MemAvailable":
			memAvailKB = val
		case "MemFree":
			memFreeKB = val
		case "Buffers":
			buffersKB = val
		case "Cached":
			cachedKB = val
		}
	}
	if memTotalKB == 0 {
		return 0, 0, 0
	}
	if memAvailKB == 0 {
		memAvailKB = memFreeKB + buffersKB + cachedKB
	}
	total = memTotalKB * 1024
	if memTotalKB > memAvailKB {
		used = (memTotalKB - memAvailKB) * 1024
	}
	pct = clampPct(float64(used) / float64(total) * 100.0)
	return used, total, pct
}

func readDiskStats(path string) (used, total uint64, pct float64) {
	if path == "" {
		path = "."
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		if err2 := syscall.Statfs("/", &st); err2 != nil {
			return 0, 0, 0
		}
	}
	bsize := uint64(st.Bsize)
	total = st.Blocks * bsize
	avail := st.Bavail * bsize
	if total > avail {
		used = total - avail
	}
	if total > 0 {
		pct = clampPct(float64(used) / float64(total) * 100.0)
	}
	return used, total, pct
}

func (s *Server) collectHostStats() HostStats {
	cpu := sampleCPUPercent()
	mu, mt, mp := readMemStats()
	du, dt, dp := readDiskStats(s.Cfg.DataDir)
	return HostStats{
		CPUPercent: cpu,
		MemUsed:    mu,
		MemTotal:   mt,
		MemPercent: mp,
		DiskUsed:   du,
		DiskTotal:  dt,
		DiskPct:    dp,
	}
}

func (s *Server) handleSysinfo(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.storeFor(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"host": s.collectHostStats(),
	})
}

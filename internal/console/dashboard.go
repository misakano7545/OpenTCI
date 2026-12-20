package console

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

func (s *Server) registerDashboardRoutes() {
	s.handle("POST", "/api/dashboard/stats", s.hDashStats)
	s.handle("POST", "/api/dashboard/groups", s.hDashGroups)
	s.handle("POST", "/api/dashboard/distribution/disk-size", func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		s.hDashDist(w, "disk_size", []bucketSpec{{"<256GB", 0, 256 << 30}, {"256-512GB", 256 << 30, 512 << 30}, {"512GB-1TB", 512 << 30, 1 << 40}, {">1TB", 1 << 40, 1 << 62}})
	})
	s.handle("POST", "/api/dashboard/distribution/disk-count", s.hDashDiskCount)
	s.handle("POST", "/api/dashboard/distribution/memory-size", func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		s.hDashDist(w, "memory_size", []bucketSpec{{"<4GB", 0, 4 << 30}, {"4-8GB", 4 << 30, 8 << 30}, {"8-16GB", 8 << 30, 16 << 30}, {">16GB", 16 << 30, 1 << 62}})
	})
	s.handle("POST", "/api/dashboard/distribution/cpu-model", func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		s.hDashGroupBy(w, "cpu_model")
	})
	s.handle("POST", "/api/dashboard/distribution/image-count", func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		s.hDashDist(w, "image_count", []bucketSpec{{"0", 0, 1}, {"1-3", 1, 4}, {"4-10", 4, 11}, {">10", 11, 1 << 62}})
	})
	s.handle("POST", "/api/dashboard/distribution/image-size", func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		s.hDashDist(w, "image_size", []bucketSpec{{"<10GB", 0, 10 << 30}, {"10-50GB", 10 << 30, 50 << 30}, {"50-200GB", 50 << 30, 200 << 30}, {">200GB", 200 << 30, 1 << 62}})
	})
	s.handle("POST", "/api/dashboard/distribution/cloud-desktop-version", func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		s.hDashGroupBy(w, "cloud_desktop_version")
	})
	s.handle("POST", "/api/dashboard/distribution/gt-version", func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		s.hDashGroupBy(w, "gt_version")
	})
	s.handle("POST", "/api/dashboard/distribution/uptime", s.hDashUptime)
	s.handle("POST", "/api/dashboard/distribution/energy", s.hDashUptime)
	s.handle("POST", "/api/dashboard/ranking/software-usage", s.hDashSoftware)
	s.handle("POST", "/api/dashboard/performance", s.hDashPerformance)
}

type bucketSpec struct {
	Label    string
	Min, Max int64
}

func (s *Server) hDashStats(w http.ResponseWriter, r *http.Request, c *Ctx) {
	var total, online, groups int
	_ = s.db.QueryRow(`SELECT count(*) FROM devices WHERE deleted_at IS NULL`).Scan(&total)
	_ = s.db.QueryRow(`SELECT count(*) FROM device_info WHERE online_status=1 AND deleted_at IS NULL`).Scan(&online)
	_ = s.db.QueryRow(`SELECT count(*) FROM device_groups WHERE is_deleted=0`).Scan(&groups)
	images := 0
	_ = filepath.Walk(s.imageRoot(), func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && filepath.Dir(path) != filepath.Join(s.imageRoot(), "image-tmp") {
			images++
		}
		return nil
	})
	s.tasksMu.Lock()
	running := 0
	for _, t := range s.tasks {
		if t.Status == "running" || t.Status == "queued" {
			running++
		}
	}
	s.tasksMu.Unlock()
	common.OK(w, map[string]any{
		"deviceTotal": total, "deviceOnline": online, "deviceOffline": total - online, "groupTotal": groups,
		"imageTotal": images, "runningTasks": running, "uptimeSeconds": int64(time.Since(s.startedAt).Seconds()),
	})
}

func (s *Server) hDashGroups(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT g.id,g.group_name,count(d.id) FROM device_groups g LEFT JOIN device_group_devices d ON d.group_id=g.id AND d.is_deleted=0 WHERE g.is_deleted=0 GROUP BY g.id ORDER BY count(d.id) DESC`)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id int64
		var name string
		var cnt int
		if rows.Scan(&id, &name, &cnt) == nil {
			items = append(items, map[string]any{"groupId": id, "groupName": name, "count": cnt})
		}
	}
	common.OK(w, map[string]any{"groups": items, "total": len(items)})
}

func (s *Server) hDashDist(w http.ResponseWriter, field string, buckets []bucketSpec) {
	counts := make([]int, len(buckets))
	rows, err := s.db.Query(`SELECT COALESCE(` + field + `,0) FROM device_info WHERE deleted_at IS NULL`)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var v int64
			if rows.Scan(&v) == nil {
				for i, b := range buckets {
					if v >= b.Min && v < b.Max {
						counts[i]++
						break
					}
				}
			}
		}
	}
	items := make([]map[string]any, 0, len(buckets))
	for i, b := range buckets {
		items = append(items, map[string]any{"label": b.Label, "count": counts[i], "value": counts[i]})
	}
	common.OK(w, map[string]any{"distribution": items, "total": sumInts(counts)})
}

func sumInts(v []int) int {
	n := 0
	for _, x := range v {
		n += x
	}
	return n
}

func (s *Server) hDashGroupBy(w http.ResponseWriter, field string) {
	rows, err := s.db.Query(`SELECT COALESCE(` + field + `,''),count(*) FROM device_info WHERE deleted_at IS NULL GROUP BY ` + field + ` ORDER BY count(*) DESC`)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var k string
		var n int
		if rows.Scan(&k, &n) == nil {
			if k == "" {
				k = "未知"
			}
			items = append(items, map[string]any{"label": k, "name": k, "count": n, "value": n})
		}
	}
	common.OK(w, map[string]any{"distribution": items, "total": len(items)})
}

func (s *Server) hDashDiskCount(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT COALESCE(disk_info,'') FROM device_info WHERE deleted_at IS NULL`)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	counts := map[int]int{}
	total := 0
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil && raw != "" {
			n := strings.Count(raw, "{") + 1
			if n < 1 {
				n = 1
			}
			counts[n]++
			total++
		}
	}
	var items []map[string]any
	for n, cnt := range counts {
		items = append(items, map[string]any{"label": fmt.Sprintf("%d 块", n), "diskCount": n, "count": cnt})
	}
	sort.Slice(items, func(i, j int) bool {
		return fmt.Sprintf("%v", items[i]["diskCount"]) < fmt.Sprintf("%v", items[j]["diskCount"])
	})
	common.OK(w, map[string]any{"distribution": items, "total": total})
}

func (s *Server) hDashUptime(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT COALESCE(device_id,''),COALESCE(sum(duration),0) FROM device_running_time WHERE deleted_at IS NULL GROUP BY device_id ORDER BY sum(duration) DESC LIMIT 20`)
	items := []map[string]any{}
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var did string
			var dur int64
			if rows.Scan(&did, &dur) == nil {
				items = append(items, map[string]any{"deviceId": did, "duration": dur, "value": dur, "label": did})
			}
		}
	}
	common.OK(w, map[string]any{"items": items, "distribution": items, "total": len(items)})
}

func (s *Server) hDashSoftware(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT software_name,COALESCE(version,''),COALESCE(sum(duration),0),COALESCE(sum(times),0) FROM software_usage WHERE deleted_at IS NULL GROUP BY software_name,version ORDER BY sum(duration) DESC LIMIT 20`)
	items := []map[string]any{}
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var name, ver string
			var dur, times int64
			if rows.Scan(&name, &ver, &dur, &times) == nil {
				items = append(items, map[string]any{"softwareName": name, "version": ver, "duration": dur, "times": times})
			}
		}
	}
	common.OK(w, map[string]any{"ranking": items, "total": len(items)})
}

func (s *Server) hDashPerformance(w http.ResponseWriter, r *http.Request, c *Ctx) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	common.OK(w, map[string]any{
		"goroutines": runtime.NumGoroutine(), "allocBytes": ms.Alloc, "sysBytes": ms.Sys,
		"cpuCount": runtime.NumCPU(), "goVersion": runtime.Version(), "uptimeSeconds": int64(time.Since(s.startedAt).Seconds()),
	})
}

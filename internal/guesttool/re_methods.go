package guesttool

// Implementations for the method.* whose request/response fields were pinned
// by SeewoTCI RE rounds 14-15 (RE/evidence/guesttool/method_fields.json).

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

const openURLTimeout = 5 * time.Second // RE: OnOpenUrl waits 5000 ms then replies {result}

// method.device.openUrl — RE round 16: single string field `url`; rejected when it
// contains '"' or lacks the http:// / https:// prefix (reply {"result": -1}).
func (a *Agent) openURL(params map[string]any) map[string]any {
	url := common.Str(params, "url")
	valid := strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://")
	if strings.Contains(url, `"`) {
		valid = false
	}
	_ = a.writeState("open-url.json", map[string]any{"url": url, "valid": valid, "at": common.Now()})
	if !valid {
		return map[string]any{"result": -1}
	}
	if !a.cfg.AllowSystemActions {
		return map[string]any{"result": 0, "dryRun": true}
	}
	ctx, cancel := context.WithTimeout(context.Background(), openURLTimeout)
	defer cancel()
	var err error
	if runtime.GOOS == "windows" {
		err = exec.CommandContext(ctx, "cmd", "/c", "start", "", url).Run()
	} else {
		err = exec.CommandContext(ctx, "xdg-open", url).Run()
	}
	if err != nil {
		return map[string]any{"result": -1}
	}
	return map[string]any{"result": 0}
}

// method.device.status.monitor — RE: response fields status(bool), isOpen.
func (a *Agent) statusMonitor(params map[string]any) map[string]any {
	open := common.Bool(params, "isOpen", common.Bool(params, "open", false))
	_ = a.writeState("status-monitor.json", map[string]any{"isOpen": open, "at": common.Now()})
	return map[string]any{"status": open, "isOpen": open}
}

// method.deviceCode.edit — DeviceEditCode{key,type,deviceCode} ->
// DeviceEditCodeResp{state,deviceCode}.
func (a *Agent) deviceCodeEdit(params map[string]any) map[string]any {
	code := common.FirstNonEmpty(common.Str(params, "deviceCode"), common.Str(params, "code"))
	_ = a.writeState("device-code.json", map[string]any{
		"deviceCode": code, "key": common.Str(params, "key"), "type": common.Str(params, "type"), "at": common.Now(),
	})
	// shortcut: state enum not pinned by RE; 0 = accepted, revisit if a capture shows another value
	return map[string]any{"state": 0, "deviceCode": code}
}

// method.deviceCode.prepare — DevicePrepareCode{code,deviceCode}.
func (a *Agent) deviceCodePrepare(params map[string]any) map[string]any {
	code := common.Str(params, "code")
	deviceCode := common.FirstNonEmpty(common.Str(params, "deviceCode"), code)
	if code == "" {
		code = common.RandomID(4)
	}
	if deviceCode == "" {
		deviceCode = code
	}
	_ = a.writeState("device-code.json", map[string]any{"code": code, "deviceCode": deviceCode, "at": common.Now()})
	return map[string]any{"code": code, "deviceCode": deviceCode}
}

// method.property.config.clear — PropertyConfigClearParam{type,all,key}.
func (a *Agent) clearPropertyConfig(params map[string]any) map[string]any {
	if common.Bool(params, "all", false) || common.Str(params, "key") == "" {
		_ = os.Remove(a.statePath("property.json"))
		return map[string]any{"success": true, "all": true}
	}
	var m map[string]any
	if !a.readState("property.json", &m) || m == nil {
		m = map[string]any{}
	}
	key := common.Str(params, "key")
	delete(m, key)
	_ = a.writeState("property.json", m)
	return map[string]any{"success": true, "key": key, "count": len(m)}
}

// method.property.config.set — PropertyConfigParamRes{type,key,value}; key
// "schoolLogo" writes the decoded logo to <dataDisk>/logo.bmp (RE: handler
// compares key == schoolLogo, then appends "/logo.bmp" to the data disk dir).
func (a *Agent) saveSchoolLogo(value string) (int, error) {
	b64 := value
	if i := strings.Index(b64, "base64,"); i >= 0 {
		b64 = b64[i+len("base64,"):]
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(a.cfg.DiskDir, 0o755); err != nil {
		return 0, err
	}
	return len(raw), common.AtomicWriteFile(filepath.Join(a.cfg.DiskDir, "logo.bmp"), raw, 0o644)
}

// method.software_activity.v2.activity.get — request {startTime,endTime,perPage,
// page,sortBy,sortOrder}; GetActivityResponse has 19 keys.
func (a *Agent) softwareActivity(params map[string]any) map[string]any {
	page := common.Int(params, "page", 1)
	if page < 1 {
		page = 1
	}
	perPage := common.Int(params, "perPage", 20)
	if perPage < 1 {
		perPage = 20
	}
	sortBy := common.FirstNonEmpty(common.Str(params, "sortBy"), "duration")
	sortOrder := common.FirstNonEmpty(common.Str(params, "sortOrder"), "desc")
	col := map[string]string{"duration": "dur", "timesOfRun": "runs", "name": "software", "software": "software"}[sortBy]
	if col == "" {
		col = "dur"
	}
	dir := "DESC"
	if strings.EqualFold(sortOrder, "asc") {
		dir = "ASC"
	}
	where := ""
	args := []any{}
	if s := common.Str(params, "startTime"); s != "" {
		where = " WHERE start_at >= ?"
		args = append(args, s)
	}
	if e := common.Str(params, "endTime"); e != "" {
		if where == "" {
			where = " WHERE start_at <= ?"
		} else {
			where += " AND start_at <= ?"
		}
		args = append(args, e)
	}
	total, totalDur, totalRuns := 0, int64(0), 0
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM activity`+where+` GROUP BY software, version)`, args...).Scan(&total); err != nil {
		total = 0
	}
	_ = a.db.QueryRow(`SELECT COALESCE(SUM(duration_ms),0), COUNT(*) FROM activity`+where, args...).Scan(&totalDur, &totalRuns)
	items := []map[string]any{}
	q := `SELECT COALESCE(software,''),COALESCE(version,''),COALESCE(SUM(duration_ms),0),COUNT(*) FROM activity` + where +
		` GROUP BY software, version ORDER BY ` + col + ` ` + dir + ` LIMIT ? OFFSET ?`
	rows, err := a.db.Query(q, append(args, perPage, (page-1)*perPage)...)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var sw, ver string
			var dur int64
			var runs int
			if rows.Scan(&sw, &ver, &dur, &runs) == nil {
				items = append(items, map[string]any{
					"id": sw + "@" + ver, "software": sw, "name": sw, "version": ver,
					"duration": dur, "timesOfRun": runs, "size": 0, "presence": runs,
					"iconData": "", "metrics": []any{}, "dimensions": []any{},
				})
			}
		}
	}
	return map[string]any{
		"asc": strings.EqualFold(sortOrder, "asc"), "desc": !strings.EqualFold(sortOrder, "asc"),
		"dimensions": []any{}, "duration": totalDur, "iconData": "", "id": "", "items": items,
		"metrics": []any{}, "name": "", "page": page, "perPage": perPage, "presence": len(items),
		"size": 0, "software": items, "sortBy": sortBy, "sortOrder": sortOrder,
		"timesOfRun": totalRuns, "total": total, "version": a.cfg.Version,
	}
}

// softwareIconDataURL returns a locally cached icon for the software, else a
// generated SVG placeholder.
func (a *Agent) softwareIconDataURL(name string) string {
	if n := safeImageName(name); n != "" {
		if b, err := os.ReadFile(filepath.Join(a.cfg.ConfigDir, "icons", n+".png")); err == nil {
			return "data:image/png;base64," + base64Encode(b)
		}
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64"><rect width="64" height="64" rx="12" fill="#4f8cff"/><text x="32" y="40" font-size="24" text-anchor="middle" fill="white">` + svgEscape(firstRune(name)) + `</text></svg>`
	return "data:image/svg+xml;base64," + base64Encode([]byte(svg))
}

// method.software_activity.v3.icon.get_by_software — {softwareName,
// softwareVersion,sha1,dataUrl}.
func (a *Agent) softwareIcon(params map[string]any) map[string]any {
	name := common.FirstNonEmpty(common.Str(params, "softwareName"), common.Str(params, "software"))
	dataURL := common.Str(params, "dataUrl")
	if dataURL == "" {
		dataURL = a.softwareIconDataURL(name)
	}
	sum := sha1.Sum([]byte(dataURL))
	return map[string]any{
		"softwareName": name, "softwareVersion": common.Str(params, "softwareVersion"),
		"sha1": common.FirstNonEmpty(common.Str(params, "sha1"), hex.EncodeToString(sum[:])), "dataUrl": dataURL,
	}
}

// method.shareDataDisk.get — RE round 17 live 12376 answer is {shareDiskList: []}.
func (a *Agent) shareDataDisk() map[string]any {
	var st struct {
		ShareDiskList []any `json:"shareDiskList"`
	}
	_ = a.readState("share-data-disk.json", &st)
	if st.ShareDiskList == nil {
		st.ShareDiskList = []any{}
	}
	return map[string]any{"shareDiskList": st.ShareDiskList}
}

// method.log.collectLog (registered by CollectLogModule; the "colletool" string is
// merged-rodata residue). RE rounds 16-17: guest request {uploadAddr, logName,
// startTime, finishTime}; host answers method.log.collectLog.result {state,code,message}.
func (a *Agent) collectLog(params map[string]any) map[string]any {
	dir := filepath.Join(a.cfg.DataDir, "logs")
	_ = os.MkdirAll(dir, 0o755)
	name := safeImageName(common.FirstNonEmpty(common.Str(params, "logName"), "otci-collect"))
	if name == "" {
		name = "otci-collect"
	}
	p := filepath.Join(dir, name+"-"+time.Now().Format("20060102-150405")+".tar.gz")
	res := map[string]any{"state": 0, "code": "0", "message": "ok", "success": true}
	if size, err := tarGzDir(p, a.cfg.DataDir, dir); err != nil {
		res["state"], res["code"], res["message"], res["success"] = 1, "1", err.Error(), false
	} else {
		res["file"], res["size"] = p, size
		if addr := common.Str(params, "uploadAddr"); addr != "" {
			if uerr := uploadArchive(addr, p); uerr != nil {
				res["uploaded"], res["uploadError"] = false, uerr.Error()
			} else {
				res["uploaded"] = true
			}
		}
	}
	_ = a.writeState("collect-log.json", map[string]any{
		"uploadAddr": common.Str(params, "uploadAddr"), "logName": name,
		"startTime": common.Int(params, "startTime", 0), "finishTime": common.Int(params, "finishTime", 0), "at": common.Now(),
	})
	return res
}

// tarGzDir writes every file under root (skipping skipDir) into a .tar.gz.
func tarGzDir(dst, root, skipDir string) (int64, error) {
	f, err := os.Create(dst)
	if err != nil {
		return 0, err
	}
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == skipDir || p == dst {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return nil
		}
		hdr.Name = filepath.ToSlash(rel)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return nil
		}
		_, err = io.Copy(tw, in)
		in.Close()
		return err
	})
	if cerr := tw.Close(); err == nil {
		err = cerr
	}
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	st, err := os.Stat(dst)
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

// uploadArchive POSTs a packed log archive to the upload address given by the
// collectLog request (RE request field uploadAddr).
func uploadArchive(addr, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	req, err := http.NewRequest(http.MethodPost, addr, f)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/gzip")
	req.Header.Set("Content-Disposition", "attachment; filename="+filepath.Base(path))
	cl := &http.Client{Timeout: 10 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("upload HTTP " + strconv.Itoa(resp.StatusCode))
	}
	return nil
}

package guesttool

// Image transfer into the terminal: HTTP download with chunked, parallel,
// resumable fetching from one or several sources, plus local import copies.
// Every completed transfer is SHA-256 checked, becomes current-image.json and
// arms BootGuestOS=1 (ADR-0002).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

const (
	dlChunkSize     = 4 << 20 // parallel fetch granularity (also resume unit)
	dlWorkers       = 4
	dlSourceRetries = 2
)

var (
	dlClient    = &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 20 * time.Second, MaxIdleConnsPerHost: dlWorkers + 1}}
	errNoRange  = errors.New("source does not honor Range requests")
	errCanceled = errors.New("transfer cancelled")
)

// cancelled reports whether a cancel marker was dropped for this transfer.
func (a *Agent) cancelled(id string) bool {
	return common.PathExists(a.statePath("cancel-" + filepath.Base(id)))
}

// cancelTransfer aborts a running transfer by id (method.image.interruptTransfer,
// method.transfer.progress.cancel, method.imageImport.cancel).
func (a *Agent) cancelTransfer(id string) map[string]any {
	if id == "" {
		return map[string]any{"success": false, "error": "transferId required"}
	}
	_ = common.AtomicWriteFile(a.statePath("cancel-"+filepath.Base(id)), []byte(common.Now()), 0o644)
	return map[string]any{"success": true, "cancelled": true, "transferId": id}
}

func (a *Agent) downloadImage(params map[string]any) (map[string]any, error) {
	primary := common.FirstNonEmpty(common.Str(params, "url"), common.Str(params, "downloadUrl"))
	extra := sourceList(params)
	if primary == "" && len(extra) > 0 {
		primary, extra = extra[0], extra[1:]
	}
	name := safeImageName(common.FirstNonEmpty(common.Str(params, "name"), common.Str(params, "fileName"), common.Str(params, "imageName")))
	if name == "" && primary != "" {
		if u, err := url.Parse(primary); err == nil {
			name = safeImageName(u.Path)
		}
	}
	if primary == "" || name == "" {
		return nil, errors.New("url 与 name 必填")
	}
	id := common.RandomID(10)
	want := strings.ToLower(common.FirstNonEmpty(common.Str(params, "sha256"), common.Str(params, "sha256sum")))
	_ = a.writeState("download-"+id+".json", map[string]any{"id": id, "kind": "download", "name": name, "url": primary, "sources": append([]string{primary}, extra...), "sha256": want, "status": "queued", "at": common.Now()})
	go a.runTransfer(id, "download", primary, "", name, want, extra)
	return map[string]any{"success": true, "accepted": true, "taskId": id, "transferId": id, "name": name}, nil
}

// sourceList reads optional alternate URLs from urls/sources.
func sourceList(params map[string]any) []string {
	for _, key := range []string{"urls", "sources"} {
		arr, ok := params[key].([]any)
		if !ok {
			continue
		}
		out := []string{}
		for _, v := range arr {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// importImages copies a local image file (UDisk / import folder) into the disk
// directory, verifying then arming BootGuestOS like the download path.
func (a *Agent) importImages(params map[string]any) (map[string]any, error) {
	src := common.Str(params, "path")
	if src == "" {
		if imgs, ok := params["images"].([]any); ok && len(imgs) > 0 {
			if m, ok := imgs[0].(map[string]any); ok {
				src = common.FirstNonEmpty(common.Str(m, "qcow2FilePath"), common.Str(m, "path"), common.Str(m, "file"))
			}
		}
	}
	if src == "" {
		return nil, errors.New("images 缺少 path/qcow2FilePath")
	}
	st, err := os.Stat(src)
	if err != nil || st.IsDir() {
		return nil, errors.New("导入源文件不存在")
	}
	id := common.FirstNonEmpty(common.Str(params, "transferId"), common.RandomID(16))
	name := safeImageName(st.Name())
	if name == "" {
		return nil, errors.New("无效的镜像文件名")
	}
	if filepath.Join(a.cfg.DiskDir, name) != src {
		_ = a.writeState("download-"+id+".json", map[string]any{"id": id, "kind": "import", "name": name, "source": src, "total": st.Size(), "bytes": int64(0), "status": "queued", "at": common.Now()})
		go a.runTransfer(id, "import", "", src, name, "", nil)
	}
	return map[string]any{"success": true, "transferId": id, "state": 1, "taskId": id}, nil
}

func safeImageName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "" || name == "." || name == "/" || name == ".." || strings.HasPrefix(name, ".") {
		return ""
	}
	return name
}

// downloadStatus reports one transfer (by taskId) or all known transfers.
func (a *Agent) downloadStatus(params map[string]any) map[string]any {
	id := common.FirstNonEmpty(common.Str(params, "taskId"), common.Str(params, "transferId"), common.Str(params, "id"))
	if id != "" {
		var m map[string]any
		if a.readState("download-"+filepath.Base(id)+".json", &m) {
			withProgress(m)
			return m
		}
		return map[string]any{"id": id, "status": "unknown"}
	}
	items := []map[string]any{}
	if entries, err := os.ReadDir(filepath.Join(a.cfg.DataDir, "state")); err == nil {
		for _, e := range entries {
			n := e.Name()
			if !strings.HasPrefix(n, "download-") || !strings.HasSuffix(n, ".json") {
				continue
			}
			var m map[string]any
			if a.readState(n, &m) {
				withProgress(m)
				items = append(items, m)
			}
		}
	}
	return map[string]any{"transfers": items, "total": len(items)}
}

func withProgress(m map[string]any) {
	total, _ := m["total"].(float64)
	done, _ := m["bytes"].(float64)
	if total > 0 {
		m["progress"] = int(done * 100 / total)
	} else if m["status"] == "completed" {
		m["progress"] = 100
	}
}

// runTransfer downloads (or copies) into <disk>/.<name>.part, checks sha256,
// then records the image as current and arms BootGuestOS=1.
func (a *Agent) runTransfer(id, kind, primary, source, name, want string, extra []string) {
	stateName := "download-" + id + ".json"
	state := func(status string, fields map[string]any) {
		m := map[string]any{"id": id, "kind": kind, "name": name, "url": primary, "source": source, "sha256": want, "status": status, "updatedAt": common.Now()}
		for k, v := range fields {
			m[k] = v
		}
		_ = a.writeState(stateName, m)
	}
	fail := func(err error, fields map[string]any) {
		if fields == nil {
			fields = map[string]any{}
		}
		fields["error"] = err.Error()
		state("failed", fields)
	}
	part := filepath.Join(a.cfg.DiskDir, "."+name+".part")
	var total, n int64 = -1, 0
	var sum string
	var err error
	// A non-nil error from progress aborts the transfer (cancel marker).
	progress := func(done int64) error {
		if a.cancelled(id) {
			return errCanceled
		}
		state("running", map[string]any{"bytes": done, "total": total})
		return nil
	}
	if kind == "import" {
		total = fileSize(source)
		state("running", map[string]any{"bytes": int64(0), "total": total})
		n, sum, err = copyFile(source, part, progress)
	} else {
		sources := uniqSources(append([]string{primary}, extra...))
		total = probeTotal(sources)
		state("running", map[string]any{"bytes": int64(0), "total": total})
		if total > dlChunkSize {
			n, sum, err = fetchChunks(sources, part, total, progress)
			if errors.Is(err, errNoRange) {
				cleanupChunks(part)
				n, sum, err = fetchStream(sources, part, progress)
			}
		} else {
			n, sum, err = fetchStream(sources, part, progress)
		}
	}
	if err != nil {
		if errors.Is(err, errCanceled) {
			_ = os.Remove(part)
			cleanupChunks(part)
			_ = os.Remove(a.statePath("cancel-" + id))
			state("cancelled", map[string]any{"bytes": n, "total": total})
			return
		}
		fail(err, map[string]any{"bytes": n, "total": total})
		return
	}
	if want != "" && !strings.EqualFold(want, sum) {
		_ = os.Remove(part)
		fail(errors.New("sha256 mismatch"), map[string]any{"digest": sum})
		return
	}
	target := filepath.Join(a.cfg.DiskDir, name)
	if err := os.Rename(part, target); err != nil {
		fail(err, nil)
		return
	}
	_, _ = a.switchImage(map[string]any{"imageAliasName": name, "imagePath": target, "sha256": sum})
	_ = a.setEfiVar("BootGuestOS", "1")
	state("completed", map[string]any{"bytes": n, "total": n, "digest": sum, "path": target, "progress": 100})
}

func fileSize(path string) int64 {
	if st, err := os.Stat(path); err == nil {
		return st.Size()
	}
	return -1
}

func uniqSources(list []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// copyFile streams src to dst, hashing as it goes and reporting progress.
func copyFile(src, dst string, progress func(int64) error) (int64, string, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, "", err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return 0, "", err
	}
	h := sha256.New()
	buf := make([]byte, 1<<20)
	var n int64
	last := time.Now()
	for {
		r, er := in.Read(buf)
		if r > 0 {
			if _, werr := out.Write(buf[:r]); werr != nil {
				out.Close()
				return n, "", werr
			}
			h.Write(buf[:r])
			n += int64(r)
			if time.Since(last) > 300*time.Millisecond {
				last = time.Now()
				if perr := progress(n); perr != nil {
					out.Close()
					return n, "", perr
				}
			}
		}
		if er == io.EOF {
			break
		}
		if er != nil {
			out.Close()
			return n, "", er
		}
	}
	if err := out.Close(); err != nil {
		return n, "", err
	}
	if err := progress(n); err != nil {
		return n, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// probeTotal asks the first responsive source for the object size using a
// one-byte Range request. Returns -1 when the size cannot be determined.
func probeTotal(sources []string) int64 {
	for _, src := range sources {
		req, err := http.NewRequest(http.MethodGet, src, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Range", "bytes=0-0")
		resp, err := dlClient.Do(req)
		if err != nil {
			continue
		}
		size := int64(-1)
		if resp.StatusCode == http.StatusPartialContent || resp.StatusCode == http.StatusOK {
			if cr := resp.Header.Get("Content-Range"); cr != "" {
				if i := strings.LastIndex(cr, "/"); i >= 0 {
					if v, err := strconv.ParseInt(cr[i+1:], 10, 64); err == nil {
						size = v
					}
				}
			} else if resp.StatusCode == http.StatusOK && resp.ContentLength > 0 {
				size = resp.ContentLength
			}
		}
		resp.Body.Close()
		if size >= 0 {
			return size
		}
	}
	return -1
}

// fetchStream downloads from the first working source as one stream, resuming
// an existing .part with a Range request when the server supports it.
func fetchStream(sources []string, part string, progress func(int64) error) (int64, string, error) {
	var lastErr error = errors.New("no sources")
	for _, src := range sources {
		n, sum, err := fetchOneStream(src, part, progress)
		if err == nil {
			return n, sum, nil
		}
		lastErr = err
	}
	return 0, "", lastErr
}

func fetchOneStream(src, part string, progress func(int64) error) (int64, string, error) {
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	off := int64(0)
	if st, err := f.Stat(); err == nil {
		off = st.Size()
	}
	req, err := http.NewRequest(http.MethodGet, src, nil)
	if err != nil {
		return 0, "", err
	}
	if off > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(off, 10)+"-")
	}
	resp, err := dlClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent:
		// resume from off
	case http.StatusOK:
		if off > 0 { // server ignored Range: start over
			if err := f.Truncate(0); err != nil {
				return 0, "", err
			}
			off = 0
		}
	case http.StatusRequestedRangeNotSatisfiable:
		// already complete on the server side
	default:
		return 0, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	h := sha256.New()
	if off > 0 {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return 0, "", err
		}
		if _, err := io.CopyN(h, f, off); err != nil {
			return 0, "", err
		}
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return 0, "", err
	}
	buf := make([]byte, 1<<20)
	done := off
	last := time.Now()
	for {
		r, er := resp.Body.Read(buf)
		if r > 0 {
			if _, werr := f.Write(buf[:r]); werr != nil {
				return done, "", werr
			}
			h.Write(buf[:r])
			done += int64(r)
			if time.Since(last) > 300*time.Millisecond {
				last = time.Now()
				if perr := progress(done); perr != nil {
					return done, "", perr
				}
			}
		}
		if er == io.EOF {
			break
		}
		if er != nil {
			return done, "", er
		}
	}
	if err := f.Sync(); err != nil {
		return done, "", err
	}
	if err := progress(done); err != nil {
		return done, "", err
	}
	return done, hex.EncodeToString(h.Sum(nil)), nil
}

// fetchChunks splits [0,total) into dlChunkSize pieces, downloads them with
// dlWorkers goroutines (each chunk may come from any source, retried on
// failure) and keeps finished chunks as <part>.<index> so an interrupted
// transfer resumes without re-fetching completed chunks.
func fetchChunks(sources []string, part string, total int64, progress func(int64) error) (int64, string, error) {
	nChunks := (total + dlChunkSize - 1) / dlChunkSize
	var next, done int64
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var firstErr error
	var errMu sync.Mutex
	setErr := func(err error) {
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
		cancel()
	}
	report := func(bytes int64) {
		if err := progress(atomic.LoadInt64(&done) + bytes); err != nil {
			setErr(err)
			return
		}
		atomic.AddInt64(&done, bytes)
	}
	// Count chunks left by an earlier attempt.
	for i := int64(0); i < nChunks; i++ {
		if chunkDone(part, i, total) {
			report(chunkLen(i, total))
		}
	}
	workers := dlWorkers
	if int64(workers) > nChunks {
		workers = int(nChunks)
	}
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for {
				if ctx.Err() != nil {
					return
				}
				i := atomic.AddInt64(&next, 1) - 1
				if i >= nChunks {
					return
				}
				cp := chunkPath(part, i)
				if chunkDone(part, i, total) {
					continue
				}
				var err error
				for attempt := 0; attempt <= dlSourceRetries; attempt++ {
					src := sources[(worker+attempt+int(i))%len(sources)]
					if err = fetchRange(src, cp, i*dlChunkSize, chunkLen(i, total)); err == nil {
						break
					}
				}
				if err != nil {
					setErr(err)
					return
				}
				report(chunkLen(i, total))
			}
		}(w)
	}
	wg.Wait()
	if firstErr != nil {
		return 0, "", firstErr
	}
	// Concatenate chunks into the final .part and hash.
	f, err := os.Create(part)
	if err != nil {
		return 0, "", err
	}
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for i := int64(0); i < nChunks; i++ {
		in, err := os.Open(chunkPath(part, i))
		if err != nil {
			f.Close()
			return 0, "", err
		}
		if _, err := io.CopyBuffer(io.MultiWriter(f, h), in, buf); err != nil {
			in.Close()
			f.Close()
			return 0, "", err
		}
		in.Close()
		_ = os.Remove(chunkPath(part, i))
	}
	if err := f.Close(); err != nil {
		return 0, "", err
	}
	return total, hex.EncodeToString(h.Sum(nil)), nil
}

func chunkLen(i, total int64) int64 {
	if (i+1)*dlChunkSize > total {
		return total - i*dlChunkSize
	}
	return dlChunkSize
}

func chunkPath(part string, i int64) string {
	return part + "." + strconv.FormatInt(i, 10)
}

// cleanupChunks removes leftover chunk files after falling back to one stream.
func cleanupChunks(part string) {
	if matches, err := filepath.Glob(part + ".*"); err == nil {
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
}

func chunkDone(part string, i, total int64) bool {
	st, err := os.Stat(chunkPath(part, i))
	return err == nil && st.Size() == chunkLen(i, total)
}

// fetchRange downloads bytes [start, start+length) to dst atomically.
func fetchRange(src, dst string, start, length int64) error {
	req, err := http.NewRequest(http.MethodGet, src, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, start+length-1))
	resp, err := dlClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return errNoRange
	}
	if resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmp := dst + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.CopyN(f, resp.Body, length)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if n != length {
		_ = os.Remove(tmp)
		return fmt.Errorf("short chunk %d/%d", n, length)
	}
	return os.Rename(tmp, dst)
}

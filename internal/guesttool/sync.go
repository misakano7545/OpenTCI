package guesttool

// Terminal-to-terminal image sync (method.image.synchronousTransfer.*) wired
// to internal/transfer: HTTP chunked peers (seed URLs) or UDP multicast
// (celink-style) reception and sending.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
	"github.com/misakano7545/OpenTCI/internal/transfer"
)

const (
	syncGroupDefault = "239.10.10.10"
	syncPortDefault  = 47777
)

func (a *Agent) syncSetCancel(cancel context.CancelFunc, id string) {
	a.syncMu.Lock()
	a.syncCtxCancel = cancel
	a.syncID = id
	a.syncMu.Unlock()
}

func (a *Agent) syncGetCancel() (context.CancelFunc, string) {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	return a.syncCtxCancel, a.syncID
}

// syncPatch merges fields into state/sync.json so progress survives restarts.
func (a *Agent) syncPatch(fields map[string]any) {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	m := map[string]any{}
	if !a.readState("sync.json", &m) || m == nil {
		m = map[string]any{}
	}
	for k, v := range fields {
		m[k] = v
	}
	if total, _ := m["total"].(float64); total > 0 {
		done, _ := m["bytes"].(float64)
		m["progress"] = int(done * 100 / total)
	}
	_ = a.writeState("sync.json", m)
}

func (a *Agent) syncCurrent() map[string]any {
	m := map[string]any{}
	_ = a.readState("sync.json", &m)
	return m
}

// paramStrings reads a []string or []any param.
func paramStrings(params map[string]any, key string) []string {
	out := []string{}
	switch v := params[key].(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			out = append(out, strings.TrimSpace(v))
		}
	case []any:
		for _, it := range v {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		out = append(out, v...)
	}
	return out
}

// syncReceive starts a background reception. With seeds it pulls chunks from
// HTTP peers; otherwise it listens on the multicast group (default
// 239.10.10.10:47777). The result waits in state/sync.json until
// confirmReceive promotes it to the current image.
func (a *Agent) syncReceive(params map[string]any) (map[string]any, error) {
	group := common.FirstNonEmpty(common.Str(params, "group"), common.Str(params, "multicastGroup"), syncGroupDefault)
	port := common.Int(params, "port", syncPortDefault)
	seeds := append(paramStrings(params, "seeds"), paramStrings(params, "seedUrls")...)
	if urls := paramStrings(params, "urls"); len(urls) > 0 {
		seeds = append(seeds, urls...)
	}
	id := common.RandomID(10)
	ctx, cancel := context.WithCancel(context.Background())
	a.syncSetCancel(cancel, id)
	a.syncPatch(map[string]any{
		"taskId": id, "kind": "receive", "status": "receiving", "group": group, "port": port,
		"seeds": seeds, "bytes": int64(0), "total": int64(0), "name": "", "path": "", "error": "", "at": common.Now(),
	})
	go func() {
		defer cancel()
		var name, path, digest string
		var size int64
		done := func() (string, string, string, int64, error) {
			if len(seeds) > 0 {
				tmp := filepath.Join(a.cfg.DiskDir, ".sync-"+id+".part")
				m, err := transfer.Fetch(ctx, transfer.FetchOptions{Seeds: seeds, OutPath: tmp, Concurrency: dlWorkers,
					OnProgress: func(b, total int64) {
						a.syncPatch(map[string]any{"bytes": b, "total": total, "status": "receiving"})
					}})
				if err != nil {
					_ = os.Remove(tmp)
					return "", "", "", 0, err
				}
				n := safeImageName(m.Name)
				if n == "" {
					n = "sync-" + id + ".qcow2"
				}
				dst := filepath.Join(a.cfg.DiskDir, n)
				if err := os.Rename(tmp, dst); err != nil {
					return "", "", "", 0, err
				}
				return n, dst, m.SHA256, m.Size, nil
			}
			recv, err := transfer.Listen(group, port, a.cfg.DiskDir)
			if err != nil {
				return "", "", "", 0, err
			}
			defer recv.Close()
			go func() {
				<-ctx.Done()
				_ = recv.Close()
			}()
			rf, err := recv.Wait(ctx)
			if err != nil {
				return "", "", "", 0, err
			}
			return rf.Name, rf.Path, rf.SHA256, rf.Size, nil
		}
		name, path, digest, size, err := done()
		if err != nil {
			if ctx.Err() != nil {
				a.syncPatch(map[string]any{"status": "cancelled", "error": ""})
				return
			}
			a.syncPatch(map[string]any{"status": "failed", "error": err.Error()})
			return
		}
		a.syncPatch(map[string]any{"status": "received", "name": name, "path": path, "sha256": digest, "size": size, "bytes": size, "total": size})
	}()
	return map[string]any{"success": true, "accepted": true, "taskId": id, "group": group, "port": port, "seeds": seeds}, nil
}

// syncConfirmReceive promotes the received image to current-image.json and
// arms BootGuestOS=1 (the next boot uses it).
func (a *Agent) syncConfirmReceive(params map[string]any) (map[string]any, error) {
	st := a.syncCurrent()
	if s, _ := st["status"].(string); s != "received" {
		return nil, errors.New("没有待确认的接收镜像")
	}
	name, _ := st["name"].(string)
	res, err := a.switchImage(map[string]any{
		"imageAliasName": common.FirstNonEmpty(common.Str(params, "imageAliasName"), name),
		"versionId":      common.Str(params, "versionId"),
		"markId":         common.Str(params, "markId"),
	})
	if err != nil {
		return nil, err
	}
	_ = a.setEfiVar("BootGuestOS", "1")
	a.syncPatch(map[string]any{"status": "completed"})
	res["name"] = name
	return res, nil
}

// syncProgress reports the current sync task (or a named taskId).
func (a *Agent) syncProgress(params map[string]any) map[string]any {
	st := a.syncCurrent()
	if id := common.Str(params, "taskId"); id != "" && st["taskId"] != id {
		return map[string]any{"taskId": id, "status": "unknown", "progress": 0}
	}
	return st
}

func (a *Agent) syncCancel(params map[string]any) map[string]any {
	cancel, id := a.syncGetCancel()
	if cancel != nil {
		cancel()
		a.syncSetCancel(nil, "")
	}
	a.syncPatch(map[string]any{"status": "cancelled", "taskId": id})
	return map[string]any{"success": true, "cancelled": true, "taskId": id}
}

// syncStartSend broadcasts or unicasts an image to peers.
func (a *Agent) syncStartSend(params map[string]any) (map[string]any, error) {
	name := safeImageName(common.FirstNonEmpty(common.Str(params, "name"), common.Str(params, "imageName")))
	path := common.Str(params, "path")
	if path == "" && name != "" {
		path = filepath.Join(a.cfg.DiskDir, name)
	}
	if path == "" {
		var cur map[string]any
		if a.readState("current-image.json", &cur) {
			if n, _ := cur["imageAliasName"].(string); n != "" {
				name, path = n, filepath.Join(a.cfg.DiskDir, n)
			}
		}
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return nil, errors.New("待发送的镜像文件不存在")
	}
	group := common.Str(params, "group")
	port := common.Int(params, "port", syncPortDefault)
	targets := paramStrings(params, "targets")
	if group == "" && len(targets) == 0 {
		group = syncGroupDefault
	}
	sender, err := transfer.NewSender(group, port, targets)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	id := common.RandomID(10)
	a.syncSetCancel(cancel, id)
	a.syncPatch(map[string]any{
		"taskId": id, "kind": "send", "status": "sending", "name": filepath.Base(path), "path": path,
		"group": group, "port": port, "targets": targets, "bytes": int64(0), "total": st.Size(), "error": "", "at": common.Now(),
	})
	go func() {
		defer cancel()
		defer sender.Close()
		errc := make(chan error, 1)
		go func() { errc <- sender.SendFile(ctx, path, filepath.Base(path)) }()
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case err := <-errc:
				if err != nil {
					a.syncPatch(map[string]any{"status": "failed", "error": err.Error()})
					return
				}
				sent, total, _ := sender.Stats()
				a.syncPatch(map[string]any{"status": "sent", "bytes": sent, "total": total})
				return
			case <-t.C:
				sent, total, _ := sender.Stats()
				a.syncPatch(map[string]any{"status": "sending", "bytes": sent, "total": total})
			}
		}
	}()
	return map[string]any{"success": true, "accepted": true, "taskId": id, "name": filepath.Base(path), "group": group, "port": port}, nil
}

// syncSeedStrategy stores/reports the seeding strategy (percent of peer seeds
// and whether this terminal seeds after receiving).
func (a *Agent) syncSeedStrategy(params map[string]any, confirm bool) map[string]any {
	st := map[string]any{}
	_ = a.readState("sync-strategy.json", &st)
	if !confirm {
		for _, k := range []string{"strategy", "percent", "seedCount", "order", "enable", "isSeed"} {
			if v, ok := params[k]; ok {
				st[k] = v
			}
		}
		if len(st) == 0 {
			st = map[string]any{"strategy": 0, "percent": 100, "seedCount": 1, "enable": true}
		}
		_ = a.writeState("sync-strategy.json", st)
		return map[string]any{"success": true, "strategy": st}
	}
	_ = a.writeState("sync-strategy.json", st)
	return map[string]any{"success": true, "confirmed": true, "strategy": st}
}

func (a *Agent) syncCelinkPause(paused bool) map[string]any {
	a.syncPatch(map[string]any{"paused": paused})
	return map[string]any{"success": true, "paused": paused}
}

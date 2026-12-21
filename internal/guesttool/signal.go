package guesttool

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/misakano7545/OpenTCI/internal/common"
)

// wsRequest accepts both the legacy {id,method,params} envelope and the local
// UI envelope {messageId,traceId,method,param,timestamp,sign}.
type wsRequest struct {
	ID        any            `json:"id"`
	MessageID any            `json:"messageId"`
	TraceID   any            `json:"traceId"`
	Method    string         `json:"method"`
	Params    map[string]any `json:"params"`
	Param     map[string]any `json:"param"`
	Timestamp int64          `json:"timestamp"`
	Sign      string         `json:"sign"`
}

func (r *wsRequest) id() any {
	if r.ID != nil {
		return r.ID
	}
	return r.MessageID
}

func (r *wsRequest) params() map[string]any {
	if r.Params != nil {
		return r.Params
	}
	if r.Param != nil {
		return r.Param
	}
	return map[string]any{}
}

// localWSHandler serves the local UI channel on 12376 (/signal). It accepts
// plain JSON envelopes and pushes method.imageImport.progress events after an
// import request.
func (a *Agent) localWSHandler(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Time{})
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var req wsRequest
		if err := json.Unmarshal(data, &req); err != nil || req.Method == "" {
			_ = conn.WriteJSON(map[string]any{"code": 400, "message": "invalid request"})
			continue
		}
		method := strings.TrimPrefix(req.Method, "/")
		res, derr := a.Dispatch(method, req.params())
		if derr != nil {
			_ = conn.WriteJSON(map[string]any{"messageId": req.id(), "traceId": req.TraceID, "code": "500001", "message": derr.Error()})
			continue
		}
		_ = conn.WriteJSON(map[string]any{"messageId": req.id(), "traceId": req.TraceID, "code": "000000", "message": "success", "data": res})
		if method == "method.imageImport.import" {
			id := common.FirstNonEmpty(common.Str(req.params(), "transferId"), common.Str(res, "taskId"))
			go a.pushImportProgress(conn, req.TraceID, id)
		}
	}
}

// pushImportProgress emits method.imageImport.progress events for one import
// by polling the transfer state file until it completes or fails.
func (a *Agent) pushImportProgress(conn *websocket.Conn, traceID any, transferID string) {
	for i := 0; i < 3600; i++ {
		var st map[string]any
		if !a.readState("download-"+filepath.Base(transferID)+".json", &st) {
			return
		}
		withProgress(st)
		status, _ := st["status"].(string)
		progress, _ := st["progress"].(int)
		done, _ := st["bytes"].(float64)
		code := 1
		if status == "completed" {
			code, progress = 2, 100
		}
		if status == "failed" {
			code = 3
		}
		payload := map[string]any{
			"transferId": transferID, "transferType": 4,
			"alreadyTransSize": int64(done), "progress": progress,
			"speed": 0, "state": code,
		}
		if msg, _ := st["error"].(string); msg != "" {
			payload["message"] = msg
		}
		if err := conn.WriteJSON(map[string]any{
			"method": "method.imageImport.progress", "traceId": traceID, "code": "000000",
			"param": map[string]any{"transfer": payload},
		}); err != nil {
			return
		}
		if status == "completed" || status == "failed" {
			return
		}
		time.Sleep(time.Second)
	}
}

// superConnectHandler is the encrypted /super_connect channel on 12377.
// Frames are AES-256-ECB base64 payloads wrapped as {"data":"..."} (plain JSON
// is accepted too for local debugging). Replies carry a request signature.
func (a *Agent) superConnectHandler(w http.ResponseWriter, r *http.Request) {
	key := common.Env("OTCI_GT_AES_KEY", common.SuperConnectKey)
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		plain := string(data)
		var wrap struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(data, &wrap) == nil && wrap.Data != "" {
			dec, derr := common.DecryptPayload(key, wrap.Data)
			if derr != nil {
				_ = conn.WriteJSON(map[string]any{"code": 400, "message": "decrypt failed"})
				continue
			}
			plain = dec
		}
		var req wsRequest
		if err := json.Unmarshal([]byte(plain), &req); err != nil || req.Method == "" {
			_ = conn.WriteJSON(map[string]any{"code": 400, "message": "invalid request"})
			continue
		}
		ts := req.Timestamp
		if ts == 0 {
			ts = time.Now().Unix()
		}
		var resp map[string]any
		if res, derr := a.Dispatch(req.Method, req.params()); derr != nil {
			resp = map[string]any{"messageId": req.id(), "method": req.Method, "code": 1, "message": derr.Error(), "timestamp": ts}
		} else {
			resp = map[string]any{"messageId": req.id(), "method": req.Method, "code": 0, "message": "ok", "data": res, "timestamp": ts}
		}
		resp["sign"] = common.Sign("", req.Method, req.params(), ts)
		b, _ := json.Marshal(resp)
		enc, eerr := common.EncryptPayload(key, string(b))
		if eerr != nil {
			return
		}
		if err := conn.WriteJSON(map[string]any{"data": enc}); err != nil {
			return
		}
	}
}

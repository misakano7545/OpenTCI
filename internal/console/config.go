package console

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
)

type ConfigRow struct {
	AllowWeb          bool   `json:"allowWeb"`
	Port              int    `json:"port"`
	ImageDataDir      string `json:"imageDataDir"`
	TransferType      string `json:"transferType"`
	PinNumber         string `json:"pinNumber"`
	AllowPIN          bool   `json:"allowPIN"`
	CloudClientID     string `json:"cloudClientId"`
	ImageTransferType string `json:"imageTransferType"`
}

func (s *Server) defaultConfigRow() ConfigRow {
	return ConfigRow{
		AllowWeb:          s.cfg.AllowWeb,
		Port:              s.cfg.Port,
		ImageDataDir:      filepathToSlash(s.imageRoot()),
		TransferType:      s.defaultTransfer(),
		PinNumber:         "",
		AllowPIN:          false,
		CloudClientID:     "",
		ImageTransferType: s.defaultTransfer(),
	}
}

func filepathToSlash(p string) string { return strings.ReplaceAll(p, "\\", "/") }

func (s *Server) ensureConfigRow() error {
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM server_configs WHERE config_key='default'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		d := s.defaultConfigRow()
		_, err := s.db.Exec(`INSERT INTO server_configs(create_time,update_time,is_deleted,config_key,allow_web,port,image_data_dir,transfer_type,pin_number,allow_pin,cloud_client_id,image_transfer_type)
			VALUES (?,?,0,'default',?,?,?,?,?,?,?,?)`, common.Now(), common.Now(), boolInt(d.AllowWeb), d.Port, d.ImageDataDir, d.TransferType, d.PinNumber, boolInt(d.AllowPIN), d.CloudClientID, d.ImageTransferType)
		return err
	}
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Server) loadConfigRow() ConfigRow {
	d := s.defaultConfigRow()
	var allowWeb, allowPIN int
	var row ConfigRow
	err := s.db.QueryRow(`SELECT COALESCE(allow_web,1),COALESCE(port,?),COALESCE(image_data_dir,''),COALESCE(transfer_type,''),COALESCE(pin_number,''),COALESCE(allow_pin,0),COALESCE(cloud_client_id,''),COALESCE(image_transfer_type,'') FROM server_configs WHERE config_key='default'`, d.Port).
		Scan(&allowWeb, &row.Port, &row.ImageDataDir, &row.TransferType, &row.PinNumber, &allowPIN, &row.CloudClientID, &row.ImageTransferType)
	if err != nil {
		return d
	}
	row.AllowWeb = allowWeb != 0
	row.AllowPIN = allowPIN != 0
	if row.ImageDataDir == "" {
		row.ImageDataDir = d.ImageDataDir
	}
	if row.TransferType == "" {
		row.TransferType = d.TransferType
	}
	if row.ImageTransferType == "" {
		row.ImageTransferType = d.ImageTransferType
	}
	if s.cfg.HostedMode {
		row.TransferType = "p2p"
		row.ImageTransferType = "p2p"
	}
	return row
}

func (s *Server) confStr(key, def string) string {
	r := s.loadConfigRow()
	switch key {
	case "transferType":
		if r.TransferType != "" {
			return r.TransferType
		}
	case "imageTransferType":
		if r.ImageTransferType != "" {
			return r.ImageTransferType
		}
	}
	return def
}

func (s *Server) registerConfigRoutes() {
	s.handle("GET", "/api/config", s.hConfigGet)
	s.handle("POST", "/api/config", s.hConfigSet)
	s.handle("POST", "/api/upgrader/token", s.hUpgraderToken)
	s.handle("GET", "/api/upgrader/version", s.hUpgraderVersion)
}

func (s *Server) hConfigGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	row := s.loadConfigRow()
	common.OK(w, map[string]any{
		"config": row, "allowWeb": row.AllowWeb, "port": row.Port, "imageDataDir": row.ImageDataDir,
		"transferType": row.TransferType, "imageTransferType": row.ImageTransferType, "pinNumber": row.PinNumber,
		"allowPIN": row.AllowPIN, "cloudClientId": row.CloudClientID, "hostedMode": s.cfg.HostedMode,
		"imageServiceUrl": s.cfg.ImageServiceURL, "upgraderUrl": s.cfg.UpgraderURL, "dataDir": s.cfg.DataDir,
	})
}

func (s *Server) hConfigSet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	row := s.loadConfigRow()
	row.AllowWeb = common.Bool(c.JSON, "allowWeb", row.AllowWeb)
	row.Port = common.Int(c.JSON, "port", row.Port)
	row.ImageDataDir = common.FirstNonEmpty(common.Str(c.JSON, "imageDataDir"), row.ImageDataDir)
	row.TransferType = common.FirstNonEmpty(common.Str(c.JSON, "transferType"), row.TransferType)
	row.ImageTransferType = common.FirstNonEmpty(common.Str(c.JSON, "imageTransferType"), row.ImageTransferType)
	if _, ok := c.JSON["pinNumber"]; ok {
		row.PinNumber = common.Str(c.JSON, "pinNumber")
	}
	row.AllowPIN = common.Bool(c.JSON, "allowPIN", row.AllowPIN)
	if _, ok := c.JSON["cloudClientId"]; ok {
		row.CloudClientID = common.Str(c.JSON, "cloudClientId")
	}
	if s.cfg.HostedMode {
		row.TransferType = "p2p"
		row.ImageTransferType = "p2p"
		row.AllowPIN = false
	}
	_, err := s.db.Exec(`UPDATE server_configs SET update_time=?,allow_web=?,port=?,image_data_dir=?,transfer_type=?,pin_number=?,allow_pin=?,cloud_client_id=?,image_transfer_type=? WHERE config_key='default'`,
		common.Now(), boolInt(row.AllowWeb), row.Port, row.ImageDataDir, row.TransferType, row.PinNumber, boolInt(row.AllowPIN), row.CloudClientID, row.ImageTransferType)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	s.writeAudit(c, "settings", "update", "更新服务端配置", "success")
	common.OK(w, map[string]any{"success": true, "config": row})
}

func (s *Server) issueUpgraderToken() (string, error) {
	token := common.RandomID(32)
	if err := os.MkdirAll(filepathDir(s.cfg.UpgraderTokenFile), 0o700); err != nil {
		return "", err
	}
	if err := common.AtomicWriteFile(s.cfg.UpgraderTokenFile, []byte(token), 0o600); err != nil {
		return "", err
	}
	return token, nil
}

func filepathDir(p string) string {
	i := strings.LastIndexAny(p, `/\`)
	if i <= 0 {
		return "."
	}
	return p[:i]
}

func (s *Server) readUpgraderToken() (string, error) {
	b, err := os.ReadFile(s.cfg.UpgraderTokenFile)
	if err != nil {
		return s.issueUpgraderToken()
	}
	return strings.TrimSpace(string(b)), nil
}

func (s *Server) hUpgraderToken(w http.ResponseWriter, r *http.Request, c *Ctx) {
	token, err := s.issueUpgraderToken()
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	s.writeAudit(c, "settings", "upgrader-token", "签发升级服务令牌", "success")
	common.OK(w, map[string]any{"token": token, "tokenFile": s.cfg.UpgraderTokenFile})
}

func (s *Server) hUpgraderVersion(w http.ResponseWriter, r *http.Request, c *Ctx) {
	token, _ := s.readUpgraderToken()
	get := func(tok string) (int, map[string]any, error) {
		req, err := http.NewRequest(http.MethodGet, s.cfg.UpgraderURL+"/upgrade/version", nil)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("token", tok)
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return resp.StatusCode, m, nil
	}
	status, m, err := get(token)
	if err != nil {
		common.Fail(w, http.StatusBadGateway, "502000", fmt.Errorf("升级服务不可达: %w", err))
		return
	}
	if status == http.StatusUnauthorized || (m != nil && fmt.Sprintf("%v", m["code"]) == "401") {
		if tok2, err := s.issueUpgraderToken(); err == nil {
			status, m, err = get(tok2)
			if err != nil {
				common.Fail(w, http.StatusBadGateway, "502000", err)
				return
			}
		}
	}
	if m == nil {
		common.Fail(w, http.StatusBadGateway, "502001", errors.New("升级服务响应无效"))
		return
	}
	common.OK(w, map[string]any{"version": m["data"], "raw": m, "status": status})
}

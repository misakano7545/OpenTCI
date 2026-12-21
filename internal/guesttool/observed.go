package guesttool

import (
	"fmt"
	"net"

	"github.com/misakano7545/OpenTCI/internal/common"
)

// sysInfo mirrors the read-only method.sysInfo response shape observed on the
// desktop local WebSocket (12376).
func (a *Agent) sysInfo() map[string]any {
	info := a.deviceInfo()
	r := a.restoreMode()
	bm := a.bootModeConfig()
	ips := common.LocalIPs()
	lanIP := ""
	if len(ips) > 0 {
		lanIP = ips[0]
	}
	macs := common.LocalMACs()
	lanMac := ""
	if len(macs) > 0 {
		lanMac = macs[0]
	}
	diskCap := diskTotal(a.cfg.DiskDir)
	return map[string]any{
		"boardVendor":        readTrim("/sys/class/dmi/id/board_vendor"),
		"bootMode":           bm["bootMode"],
		"cpu":                cpuModel(),
		"cpuSn":              "",
		"dataDiskRestore":    r["dataRestoreMode"],
		"delayTime":          bm["delayTime"],
		"deviceCode":         "",
		"deviceId":           info["deviceId"],
		"deviceModel":        info["model"],
		"deviceName":         info["name"],
		"diskCapacity":       diskCap,
		"diskUsed":           diskCap - diskFree(a.cfg.DiskDir),
		"edgeUnitCode":       "",
		"edgeUnitName":       "",
		"lanIP":              lanIP,
		"lanLinkSpeed":       0,
		"lanMac":             lanMac,
		"memoryCapacity":     memoryBytes(),
		"productName":        readTrim("/sys/class/dmi/id/product_name"),
		"restoreDriveLetter": r["restoreDriveLetter"],
		"restorePeriod":      r["restorePeriod"],
		"serialNumber":       info["sn"],
		"systemDiskRestore":  r["guestRestoreMode"],
		"userName":           "",
		"versionInfo":        a.cfg.Version,
		"wirelessIP":         "",
	}
}

// restoreMode reads the last method.device.set.restore.mode parameters.
func (a *Agent) restoreMode() map[string]any {
	var m map[string]any
	if !a.readState("restore-mode.json", &m) || m == nil {
		m = map[string]any{}
	}
	return map[string]any{
		"dataRestoreMode":    common.Int(m, "dataRestoreMode", 0),
		"guestRestoreMode":   common.Int(m, "guestRestoreMode", 0),
		"restoreDriveLetter": common.Str(m, "restoreDriveLetter"),
		"restorePeriod":      common.Int(m, "restorePeriod", 0),
	}
}

// bootModeConfig reports UEFI (1) vs legacy (0) and boot delays.
func (a *Agent) bootModeConfig() map[string]any {
	bm := 0
	if common.PathExists("/sys/firmware/efi") {
		bm = 1
	}
	return map[string]any{"bootMode": bm, "delayTime": 0, "uefiDelayTime": 0}
}

// nics mirrors the nics[] entries of method.system.getNetworkConfig.
func (a *Agent) nics() []map[string]any {
	ifaces, _ := net.Interfaces()
	out := []map[string]any{}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		ip, mask := "", ""
		if addrs, err := ifc.Addrs(); err == nil {
			for _, ad := range addrs {
				if ipn, ipnet, err := net.ParseCIDR(ad.String()); err == nil && ipn.To4() != nil {
					ip, mask = ipn.String(), net.IP(ipnet.Mask).String()
				}
			}
		}
		state := 0
		if ifc.Flags&net.FlagUp != 0 {
			state = 1
		}
		out = append(out, map[string]any{
			"dnsmode": 0,
			"manual": map[string]any{
				"dns1": "", "dns2": "", "gateway": "", "ip": ip,
				"isInsertCable": state == 1, "linkSpeed": 0,
				"mac": ifc.HardwareAddr.String(), "netmask": mask, "ssid": "", "state": state, "type": "ethernet",
			},
			"mode":    0,
			"netcard": ifc.Name,
		})
	}
	return out
}

func (a *Agent) networkState() map[string]any {
	ips := common.LocalIPs()
	localIP := ""
	if len(ips) > 0 {
		localIP = ips[0]
	}
	localIPState := 0
	if localIP != "" {
		localIPState = 1
	}
	serverState := 0
	if a.cfg.ConsoleURL != "" {
		serverState = 1
	}
	return map[string]any{
		"localIp": localIP, "localIpState": localIPState, "nicSnapshot": a.nics(),
		"qualityLevel": 0, "serverState": serverState, "wanState": 0, "wanType": "ethernet",
	}
}

// propertyConfig returns one stored property as {key,status,type,value}.
func (a *Agent) propertyConfig(key, typ string) map[string]any {
	var m map[string]any
	if !a.readState("property.json", &m) || m == nil {
		m = map[string]any{}
	}
	v, ok := m[key]
	value := ""
	if ok {
		value = fmt.Sprint(v)
	}
	// shortcut: status enum not pinned by RE; always 0 (ok), revisit if a capture shows otherwise
	return map[string]any{"key": key, "status": 0, "type": typ, "value": value}
}

// setPropertyConfig stores key/value or the whole property map.
func (a *Agent) setPropertyConfig(params map[string]any) map[string]any {
	key := common.Str(params, "key")
	typ := common.Str(params, "type")
	if key == "schoolLogo" {
		value := common.Str(params, "value")
		n, err := a.saveSchoolLogo(value)
		out := map[string]any{"key": key, "status": 0, "type": typ, "value": value, "bytes": n}
		if err != nil {
			out["status"], out["error"] = 1, err.Error()
		}
		return out
	}
	var m map[string]any
	if !a.readState("property.json", &m) || m == nil {
		m = map[string]any{}
	}
	if key != "" {
		if v, ok := params["value"]; ok {
			m[key] = v
		}
	}
	if props, ok := params["property"].(map[string]any); ok {
		for k, v := range props {
			m[k] = v
		}
	}
	_ = a.writeState("property.json", m)
	return map[string]any{"success": true, "count": len(m)}
}

package jobs

import (
	"net"
	"strconv"
	"strings"

	"github.com/sinaspooler/check-host/internal/proto"
	"github.com/sinaspooler/check-host/internal/server/store"
	"github.com/sinaspooler/check-host/internal/xray"
)

// Only endpoint fields belong in a public check. Remarks and all other
// share-link fields are user-controlled and can themselves contain secrets.
func sanitizeXrayCheck(check store.Check) store.Check {
	meta := check.Xray
	if meta == nil {
		if cfg, err := xray.ParseShareLink(check.Target); err == nil {
			meta = &store.XrayServer{Protocol: cfg.Protocol, Host: cfg.Host, Port: cfg.Port}
		}
	}
	if safeXrayEndpoint(meta) {
		copy := *meta
		copy.Remark = ""
		if net.ParseIP(copy.IP) == nil {
			copy.IP = ""
		}
		check.Xray = &copy
	} else {
		check.Xray = nil
	}
	check.Target = safeXrayDisplay(check.Xray, "")
	return check
}

func safeXrayEndpoint(meta *store.XrayServer) bool {
	if meta == nil || meta.Port < 1 || meta.Port > 65535 {
		return false
	}
	switch meta.Protocol {
	case "vless", "vmess", "trojan", "shadowsocks":
	default:
		return false
	}
	if net.ParseIP(meta.Host) != nil {
		return true
	}
	if meta.Host == "" || len(meta.Host) > 253 {
		return false
	}
	for _, c := range meta.Host {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.-", c) {
			return false
		}
	}
	return true
}

func safeXrayDisplay(meta *store.XrayServer, fallback string) string {
	if !safeXrayEndpoint(meta) {
		if cfg, err := xray.ParseShareLink(fallback); err == nil {
			meta = &store.XrayServer{Protocol: cfg.Protocol, Host: cfg.Host, Port: cfg.Port}
		}
	}
	if !safeXrayEndpoint(meta) {
		return "xray://redacted"
	}
	return meta.Protocol + "://" + net.JoinHostPort(meta.Host, strconv.Itoa(meta.Port))
}

// Nodes can echo a full config, credentials, or core output in any string
// field. Retain measurement values and validated IPs only, even for old rows.
func sanitizeXrayResult(res proto.TaskResult) proto.TaskResult {
	if res.Error != "" {
		res.Error = "Xray check failed"
	}
	res.Data.Method = "xray"
	res.Data.Records = nil
	if net.ParseIP(res.Data.IP) == nil {
		res.Data.IP = ""
	}
	return res
}

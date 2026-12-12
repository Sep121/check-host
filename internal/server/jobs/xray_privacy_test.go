package jobs

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/sinaspooler/check-host/internal/proto"
	"github.com/sinaspooler/check-host/internal/server/store"
)

func TestXrayPrivacyTargets(t *testing.T) {
	vmess := base64.RawStdEncoding.EncodeToString([]byte(`{"add":"example.org","port":"443","id":"secret","ps":"secret"}`))
	for _, target := range []string{
		"vless://secret@example.org:443?sid=secret#secret",
		"trojan://secret@example.org:443#secret",
		"ss://" + base64.RawStdEncoding.EncodeToString([]byte("aes-256-gcm:secret")) + "@example.org:443#secret",
		"vmess://" + vmess,
		"vless://secret@%invalid",
	} {
		check := sanitizeXrayCheck(store.Check{Probe: proto.ProbeXray, Target: target})
		b, _ := json.Marshal(check)
		if strings.Contains(string(b), "secret") || strings.Contains(string(b), vmess) {
			t.Fatalf("credential in sanitized check: %s", b)
		}
		if got := DisplayTarget(store.Check{Probe: proto.ProbeXray, Target: target}); strings.Contains(got, "secret") {
			t.Fatalf("credential in fallback display: %s", got)
		}
	}
}

func TestXrayPrivacyMetadataAndResults(t *testing.T) {
	check := sanitizeXrayCheck(store.Check{Probe: proto.ProbeXray, Xray: &store.XrayServer{Protocol: "vless", Host: "example.org", Port: 443, Remark: "secret"}})
	if check.Target != "vless://example.org:443" || check.Xray.Remark != "" {
		t.Fatalf("unsafe metadata: %+v", check)
	}
	res := sanitizeXrayResult(proto.TaskResult{Error: "secret", Data: proto.ProbeData{Method: "secret", IP: "secret", Records: []string{"secret"}, TimeMS: 42}})
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), "secret") || res.Data.TimeMS != 42 {
		t.Fatalf("unsafe or lost measurement: %s", b)
	}
}

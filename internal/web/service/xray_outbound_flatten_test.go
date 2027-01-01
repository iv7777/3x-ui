package service

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// xray-core 26.12.22 (#7505) refuses a whole config over one nested outbound, and a pasted template
// or a subscription cached by an older panel can still bring one in after the seeder ran.
func TestGetXrayConfig_FlattensNestedProxyOutbounds(t *testing.T) {
	setupConflictDB(t)
	template := `{"outbounds":[{"protocol":"freedom","tag":"direct","settings":{}},{"protocol":"shadowsocks","tag":"jp_proxy_outbound",
		"settings":{"servers":[{"address":"jp.example.com","port":8388,"method":"aes-256-gcm","password":"pw"}]}}]}`
	if err := (&SettingService{}).saveSetting("xrayTemplateConfig", template); err != nil {
		t.Fatalf("seed template: %v", err)
	}
	sub := &model.OutboundSubscription{
		Remark: "donor", Url: "https://donor.example.com/sub", Enabled: true,
		LastFetchedOutbounds: `[{"protocol":"trojan","tag":"sub-1","settings":{"servers":[{"address":"t.example.com","port":443,"password":"pw"}]},
			"streamSettings":{"network":"tcp","security":"tls","tlsSettings":{"serverName":"t.example.com"}}}]`,
	}
	if err := database.GetDB().Create(sub).Error; err != nil {
		t.Fatalf("seed subscription: %v", err)
	}

	cfg, err := (&XrayService{}).GetXrayConfig()
	if err != nil {
		t.Fatalf("GetXrayConfig: %v", err)
	}
	var outbounds []struct {
		Tag      string         `json:"tag"`
		Settings map[string]any `json:"settings"`
	}
	if err := json.Unmarshal(cfg.OutboundConfigs, &outbounds); err != nil {
		t.Fatalf("decode emitted outbounds: %v", err)
	}
	got := map[string]map[string]any{}
	for _, outbound := range outbounds {
		got[outbound.Tag] = outbound.Settings
	}
	want := map[string]map[string]any{
		"direct":            {},
		"jp_proxy_outbound": {"address": "jp.example.com", "port": 8388.0, "method": "aes-256-gcm", "password": "pw"},
		"sub-1":             {"address": "t.example.com", "port": 443.0, "password": "pw"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("emitted outbound settings = %v, want %v", got, want)
	}
}

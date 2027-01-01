package database

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// xray-core 26.12.22 (#7505) refuses nested vnext/servers settings, so a stored outbound that
// keeps them stops the core from being upgraded.
func TestOutboundFlattenSeederRewritesStoredOutbounds(t *testing.T) {
	initMigrateDB(t)
	seedTemplate(t, `{"dns":{"servers":["1.1.1.1"]},"outbounds":[{"protocol":"vmess","tag":"out",
		"settings":{"vnext":[{"address":"a.example.com","port":443,"users":[{"id":"uuid","security":"auto"}]}]}}]}`)
	sub := &model.OutboundSubscription{
		Remark: "donor", Url: "https://donor.example.com/sub",
		LastFetchedOutbounds: `[{"protocol":"socks","tag":"sub-1","settings":{"servers":[{"address":"b.example.com","port":1080,"users":[{"user":"u","pass":"p"}]}]}}]`,
	}
	if err := GetDB().Create(sub).Error; err != nil {
		t.Fatalf("create outbound subscription: %v", err)
	}
	if err := GetDB().Where("seeder_name = ?", "OutboundProxySettingsFlatten").Delete(&model.HistoryOfSeeders{}).Error; err != nil {
		t.Fatalf("clear seeder history: %v", err)
	}

	if err := runSeeders(false); err != nil {
		t.Fatalf("runSeeders: %v", err)
	}

	var storedSub model.OutboundSubscription
	if err := GetDB().First(&storedSub, sub.Id).Error; err != nil {
		t.Fatalf("reload outbound subscription: %v", err)
	}
	for _, tc := range []struct{ where, got, want string }{
		{"template", storedTemplate(t), `{"dns":{"servers":["1.1.1.1"]},"outbounds":[{"protocol":"vmess","tag":"out",
			"settings":{"address":"a.example.com","port":443,"id":"uuid","security":"auto"}}]}`},
		{"cached subscription", storedSub.LastFetchedOutbounds, `[{"protocol":"socks","tag":"sub-1",
			"settings":{"address":"b.example.com","port":1080,"user":"u","pass":"p"}}]`},
	} {
		var got, want any
		if err := json.Unmarshal([]byte(tc.got), &got); err != nil {
			t.Fatalf("%s: %v", tc.where, err)
		}
		if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %v, want %v", tc.where, got, want)
		}
	}
}

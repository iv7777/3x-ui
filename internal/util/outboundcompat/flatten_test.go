package outboundcompat

import (
	"encoding/json"
	"reflect"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/xtls/xray-core/infra/conf"
)

func decode(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return out
}

func buildOutbound(t *testing.T, outbound map[string]any) proto.Message {
	t.Helper()
	raw, err := json.Marshal(outbound)
	if err != nil {
		t.Fatal(err)
	}
	var detour conf.OutboundDetourConfig
	if err := json.Unmarshal(raw, &detour); err != nil {
		t.Fatalf("parse %s: %v", raw, err)
	}
	built, err := detour.Build()
	if err != nil {
		t.Fatalf("build %s: %v", raw, err)
	}
	return built
}

// The vendored core reads both forms, so it proves the flat one dials the same server as the
// same user, where a dropped field would otherwise only show up as a failed login.
func TestFlattenProxySettingsKeepsWhatTheCoreBuilds(t *testing.T) {
	tests := []struct{ name, outbound, want string }{
		{
			"shadowsocks",
			`{"protocol":"shadowsocks","settings":{"servers":[{"address":"1.2.3.4","port":8388,"method":"aes-256-gcm","password":"pw","level":3,"email":"e"}]}}`,
			`{"address":"1.2.3.4","port":8388,"method":"aes-256-gcm","password":"pw","level":3,"email":"e"}`,
		},
		{
			"trojan",
			`{"protocol":"trojan","settings":{"servers":[{"address":"10.0.0.1","port":443,"password":"pw"}]}}`,
			`{"address":"10.0.0.1","port":443,"password":"pw"}`,
		},
		{
			"vmess",
			`{"protocol":"VMess","settings":{"vnext":[{"address":"a.example","port":443,"users":[{"id":"11111111-2222-4333-8444-555555555555","security":"aes-128-gcm","level":2}]}]}}`,
			`{"address":"a.example","port":443,"id":"11111111-2222-4333-8444-555555555555","security":"aes-128-gcm","level":2}`,
		},
		{
			"vless",
			`{"protocol":"vless","settings":{"vnext":[{"address":"10.0.0.1","port":443,"users":[{"id":"11111111-2222-4333-8444-555555555555","encryption":"none","flow":"xtls-rprx-vision"}]}]}}`,
			`{"address":"10.0.0.1","port":443,"id":"11111111-2222-4333-8444-555555555555","encryption":"none","flow":"xtls-rprx-vision"}`,
		},
		{
			"socks without a user",
			`{"protocol":"socks","settings":{"servers":[{"address":"127.0.0.1","port":1080,"users":[]}]}}`,
			`{"address":"127.0.0.1","port":1080}`,
		},
		{
			"http keeps the settings headers, not the ignored per-server ones",
			`{"protocol":"http","settings":{"headers":{"X-A":"1"},"servers":[{"address":"127.0.0.1","port":8080,"headers":{"X-B":"2"},"users":[{"user":"u","pass":"p"}]}]}}`,
			`{"address":"127.0.0.1","port":8080,"user":"u","pass":"p","headers":{"X-A":"1"}}`,
		},
		{
			"a flat address already won over the nested list",
			`{"protocol":"trojan","settings":{"address":"10.0.0.1","port":443,"password":"pw","servers":[{"address":"10.0.0.2","port":1,"password":"other"}]}}`,
			`{"address":"10.0.0.1","port":443,"password":"pw"}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := buildOutbound(t, decode(t, tc.outbound))
			outbound := decode(t, tc.outbound)
			if !FlattenProxySettings(outbound) {
				t.Fatal("nested settings reported as unchanged")
			}
			if want := decode(t, tc.want); !reflect.DeepEqual(outbound["settings"], want) {
				t.Fatalf("settings = %v, want %v", outbound["settings"], want)
			}
			if after := buildOutbound(t, outbound); !proto.Equal(before, after) {
				t.Fatalf("the core builds\n%v\nfrom the flat form, want\n%v", after, before)
			}
		})
	}
}

func TestFlattenProxySettingsLeavesTheRestAlone(t *testing.T) {
	tests := []struct{ name, outbound string }{
		{"already flat", `{"protocol":"trojan","settings":{"address":"a","port":443,"password":"pw"}}`},
		{"two servers", `{"protocol":"socks","settings":{"servers":[{"address":"a","port":1},{"address":"b","port":2}]}}`},
		{"two users", `{"protocol":"http","settings":{"servers":[{"address":"a","port":1,"users":[{"user":"u"},{"user":"v"}]}]}}`},
		{"vmess without a user", `{"protocol":"vmess","settings":{"vnext":[{"address":"a","port":1}]}}`},
		{"servers of another protocol", `{"protocol":"dns","settings":{"servers":[{"address":"1.1.1.1"}]}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			outbound := decode(t, tc.outbound)
			if FlattenProxySettings(outbound) {
				t.Fatal("reported a change")
			}
			if want := decode(t, tc.outbound); !reflect.DeepEqual(outbound, want) {
				t.Fatalf("outbound = %v, want %v", outbound, want)
			}
		})
	}
}

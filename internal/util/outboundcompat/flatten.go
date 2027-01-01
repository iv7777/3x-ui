// Package outboundcompat rewrites outbound shapes xray-core has removed into the ones it reads.
package outboundcompat

import (
	"maps"
	"strings"
)

// nestedServerKeys names the settings list each proxy protocol kept its server in.
var nestedServerKeys = map[string]string{
	"vmess":       "vnext",
	"vless":       "vnext",
	"trojan":      "servers",
	"shadowsocks": "servers",
	"socks":       "servers",
	"http":        "servers",
}

// FlattenProxySettings lifts settings.vnext[0]/servers[0] and its user into settings, the only
// form xray-core 26.12.22 (#7505) reads. A list no core ever accepted is left for it to report.
func FlattenProxySettings(outbound map[string]any) bool {
	protocol, _ := outbound["protocol"].(string)
	key, ok := nestedServerKeys[strings.ToLower(protocol)]
	if !ok {
		return false
	}
	settings, _ := outbound["settings"].(map[string]any)
	nested, has := settings[key]
	if !has {
		return false
	}
	// Cores that read both forms ignored the nested one once a flat address was set.
	if settings["address"] != nil {
		delete(settings, key)
		return true
	}
	servers, _ := nested.([]any)
	if len(servers) != 1 {
		return false
	}
	server, _ := servers[0].(map[string]any)
	if server == nil {
		return false
	}
	users, _ := server["users"].([]any)
	if len(users) > 1 || (key == "vnext" && len(users) != 1) {
		return false
	}
	lifted := maps.Clone(server)
	delete(lifted, "users")
	// The core never read per-server headers; flat they would become the live CONNECT headers.
	delete(lifted, "headers")
	if len(users) == 1 {
		user, _ := users[0].(map[string]any)
		if user == nil {
			return false
		}
		maps.Copy(lifted, user)
	}
	delete(settings, key)
	maps.Copy(settings, lifted)
	return true
}

// FlattenProxyList applies FlattenProxySettings to every outbound of a decoded JSON list.
func FlattenProxyList(outbounds []any) bool {
	changed := false
	for _, entry := range outbounds {
		if outbound, ok := entry.(map[string]any); ok && FlattenProxySettings(outbound) {
			changed = true
		}
	}
	return changed
}

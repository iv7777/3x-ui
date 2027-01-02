package nodee2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

// fallbackRules renders the rules in the panel's own list as "path>dest", with "#port" for a linked inbound.
func fallbackRules(p *panel, port int) []string {
	p.t.Helper()
	host, ok := p.inboundOnPort(port)
	if !ok {
		return nil
	}
	var rows []struct {
		ChildID int `json:"childId"`
		Path    string
		Dest    string
	}
	if err := json.Unmarshal(p.call(http.MethodGet, fmt.Sprintf("/panel/api/inbounds/%d/fallbacks", host.Id), nil), &rows); err != nil {
		p.t.Fatal(err)
	}
	rules := []string{}
	for _, row := range rows {
		to := row.Dest
		for _, ib := range p.inbounds() {
			if ib.Id == row.ChildID {
				to = fmt.Sprintf("#%d", ib.Port)
			}
		}
		rules = append(rules, row.Path+">"+to)
	}
	return rules
}

func setFallbackRules(p *panel, port int, rules ...map[string]any) {
	p.t.Helper()
	host, _ := p.inboundOnPort(port)
	p.call(http.MethodPost, fmt.Sprintf("/panel/api/inbounds/%d/fallbacks", host.Id), map[string]any{"fallbacks": append([]map[string]any{}, rules...)})
}

// An inbound has one list of fallbacks, whichever of the two panels it is edited on.
func TestFallbackRulesSyncBothWays(t *testing.T) {
	bin := panelBinary(t)
	master, node := newPanel(t, bin, "rules-master"), newPanel(t, bin, "rules-node")
	master.start()
	node.start()
	nodeID := enrollRoutingNode(t, master, node, "node-sync")
	hostPort, sitePort := freePort(t), freePort(t)
	host := vlessInbound("host", hostPort, &nodeID, vlessClient("rules-client"))
	host["streamSettings"] = selfSignedTLSStream(t)
	master.call(http.MethodPost, "/panel/api/inbounds/add", host)
	master.call(http.MethodPost, "/panel/api/inbounds/add", vlessInbound("site", sitePort, &nodeID))
	eventually(t, settleTimeout, "the node has both inbounds", func() (bool, string) {
		_, a := node.inboundOnPort(hostPort)
		_, b := node.inboundOnPort(sitePort)
		return a && b, ""
	})
	waitNothingPending(t, master)

	toSite := func(p *panel, path string) map[string]any {
		site, _ := p.inboundOnPort(sitePort)
		return map[string]any{"childId": site.Id, "path": path}
	}
	site := fmt.Sprintf("#%d", sitePort)
	both := func(what string, want ...string) {
		t.Helper()
		eventually(t, 2*settleTimeout, what, func() (bool, string) {
			here, there := fallbackRules(master, hostPort), fallbackRules(node, hostPort)
			return slices.Equal(here, want) && slices.Equal(there, want), fmt.Sprintf("master=%v node=%v want=%v", here, there, want)
		})
		waitNothingPending(t, master)
	}

	setFallbackRules(master, hostPort, toSite(master, "/here"))
	both("a rule of the master in both lists", "/here>"+site)

	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	t.Cleanup(web.Close)
	own := web.Listener.Addr().String()
	setFallbackRules(node, hostPort, toSite(node, "/there"), map[string]any{"dest": own})
	both("the rules edited on the node in both lists", "/there>"+site, ">"+own)

	// The master could not have made the rule to the node's web server, but may keep and reorder it.
	setFallbackRules(master, hostPort, map[string]any{"dest": own}, toSite(master, "/again"))
	both("the rules edited on the master in both lists", ">"+own, "/again>"+site)
	eventually(t, settleTimeout, "the node's web server behind the host", func() (bool, string) {
		status, err := httpStatus(hostPort, "/")
		return status == http.StatusTeapot, fmt.Sprintf("status=%d err=%v", status, err)
	})

	setFallbackRules(node, hostPort)
	both("no rules once the node has none")

	setFallbackRules(node, hostPort, toSite(node, "/last"))
	both("a rule made on the node", "/last>"+site)
	setFallbackRules(master, hostPort)
	both("no rules once the master has none")
}

// An edit of both while they are apart is settled for the master; one of the node alone is kept.
func TestFallbackRulesEditedWhileApart(t *testing.T) {
	bin := panelBinary(t)
	master, node := newPanel(t, bin, "apart-master"), newPanel(t, bin, "apart-node")
	master.start()
	node.start()
	nodeID := enrollRoutingNode(t, master, node, "node-sync")
	ports := map[string]int{"clash": freePort(t), "theirs": freePort(t)}
	for name, port := range ports {
		host := vlessInbound(name, port, &nodeID)
		host["streamSettings"] = selfSignedTLSStream(t)
		master.call(http.MethodPost, "/panel/api/inbounds/add", host)
	}
	public := func(path string) map[string]any { return map[string]any{"dest": "1.1.1.1:80", "path": path} }
	both := func(what, name string, want ...string) {
		t.Helper()
		eventually(t, 3*settleTimeout, what, func() (bool, string) {
			here, there := fallbackRules(master, ports[name]), fallbackRules(node, ports[name])
			return slices.Equal(here, want) && slices.Equal(there, want), fmt.Sprintf("master=%v node=%v want=%v", here, there, want)
		})
	}
	eventually(t, settleTimeout, "the node has both inbounds", func() (bool, string) { return len(node.inbounds()) == 2, "" })
	for name := range ports {
		setFallbackRules(master, ports[name], public("/start"))
		both("the first rule", name, "/start>1.1.1.1:80")
	}
	waitNothingPending(t, master)

	master.stop()
	setFallbackRules(node, ports["clash"], public("/node"))
	setFallbackRules(node, ports["theirs"], public("/node"))
	node.stop()
	master.start()
	setFallbackRules(master, ports["clash"], public("/master"))
	node.start()
	both("the edit of the master in a clash", "clash", "/master>1.1.1.1:80")
	both("the edit that only the node has", "theirs", "/node>1.1.1.1:80")
}

// An older node may keep pushed rules in the settings of the inbound alone, where its list does not show them, or
// take in no rule of a newer master. Either way both lists are the same once it is updated.
func TestFallbackRulesAfterAnUpgrade(t *testing.T) {
	bin, old := panelBinary(t), os.Getenv("XUI_NODE_E2E_OLD_BINARY")
	if old == "" {
		t.Skip("requires a baseline panel")
	}
	master, node := newPanel(t, old, "upgrade-master"), newPanel(t, old, "upgrade-node")
	master.start()
	node.start()
	nodeID := enrollRoutingNode(t, master, node, "node-sync")
	ports := []int{freePort(t), freePort(t)}
	rule := func(path string) map[string]any { return map[string]any{"dest": "1.1.1.1:80", "path": path} }
	both := func(what string, port int, want ...string) {
		t.Helper()
		eventually(t, 2*settleTimeout, what, func() (bool, string) {
			here, there := fallbackRules(master, port), fallbackRules(node, port)
			return slices.Equal(here, want) && slices.Equal(there, want), fmt.Sprintf("master=%v node=%v want=%v", here, there, want)
		})
	}
	var hosts []map[string]any
	for i, port := range ports {
		host := vlessInbound(fmt.Sprintf("host-%d", i), port, &nodeID)
		host["streamSettings"] = selfSignedTLSStream(t)
		master.call(http.MethodPost, "/panel/api/inbounds/add", host)
		hosts = append(hosts, host)
	}
	for i, port := range ports {
		setFallbackRules(master, port, rule("/old"))
		// Some versions send the rules only along with an edit of the inbound.
		hosts[i]["remark"] = fmt.Sprintf("renamed-%d", i)
		there, _ := master.inboundOnPort(port)
		master.call(http.MethodPost, fmt.Sprintf("/panel/api/inbounds/update/%d", there.Id), hosts[i])
		eventually(t, 2*settleTimeout, "the rule on the old node", func() (bool, string) {
			rules := fallbackRules(node, port)
			served, _ := node.inboundOnPort(port)
			return len(rules) == 1 || strings.Contains(string(served.Settings), "/old"), fmt.Sprint(rules)
		})
	}
	waitNothingPending(t, master)

	master.stop()
	master.upgrade(bin)
	master.start()
	setFallbackRules(master, ports[0], rule("/new"))
	waitNothingPending(t, master)
	node.stop()
	node.upgrade(bin)
	node.start()
	both("the rule the old node did not take in", ports[0], "/new>1.1.1.1:80")
	both("the rule nobody touched", ports[1], "/old>1.1.1.1:80")
	waitNothingPending(t, master)
	// An edit on the node counts from the first sync on; before it, the list of the master wins.
	marker := freePort(t)
	node.call(http.MethodPost, "/panel/api/inbounds/add", vlessInbound("marker", marker, nil))
	adoptedOnPort(t, master, marker)
	for _, port := range ports {
		setFallbackRules(node, port, rule("/there"))
		both("an edit on the updated node", port, "/there>1.1.1.1:80")
	}
}

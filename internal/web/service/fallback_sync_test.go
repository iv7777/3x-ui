package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
)

const (
	hostInbound = iota + 1
	childInbound
)

// storedRules renders the rules of an inbound as "path>dest xver", with the remark of an inbound a rule names.
func storedRules(t *testing.T, hostID int) string {
	t.Helper()
	rows, err := (&FallbackService{}).GetByMaster(hostID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, row := range rows {
		to := row.Dest
		if row.ChildId > 0 {
			var child model.Inbound
			if err := database.GetDB().First(&child, row.ChildId).Error; err != nil {
				t.Fatal(err)
			}
			to = "#" + child.Remark
		}
		if row.Xver > 0 {
			to += fmt.Sprintf(" %d", row.Xver)
		}
		out = append(out, row.Path+">"+to)
	}
	return strings.Join(out, "|")
}

// newSharingNode is a node with a host and a child behind it, whose own fallbacks the master can see.
func newSharingNode(t *testing.T) *syncedNode {
	t.Helper()
	host := identityInbound("in-443-tcp", 443, "host", oursUUID, 700)
	host.StreamSettings = fallbackHostStream
	n := newSyncedNode(t, "all", nil, host, identityInbound("in-444-tcp", 444, "child", heldUUID, 5))
	n.remote.sharesFallbacks = true
	n.sync()
	return n
}

// setThere is the admin of the node saving the whole list of an inbound.
func (n *syncedNode) setThere(id int, rules string) {
	n.remote.change(id, func(ib *model.Inbound) {
		bare := model.SettingsWithoutFallbacks(ib.Settings)
		ib.Settings = bare
		if rules != "" {
			ib.Settings = bare[:len(bare)-1] + `,"fallbacks":[` + rules + `]}`
		}
	})
}

func (n *syncedNode) setHere(rules ...FallbackInput) {
	n.t.Helper()
	if err := (&FallbackService{}).SetByMaster(n.row("host").Id, rules); err != nil {
		n.t.Fatal(err)
	}
}

func TestMasterTakesOverTheFallbacksSetOnTheNode(t *testing.T) {
	child := func(n *syncedNode) FallbackInput { return FallbackInput{ChildId: n.row("child").Id, Path: "/a"} }
	for _, tc := range []struct {
		name   string
		here   func(n *syncedNode) []FallbackInput
		change func(n *syncedNode)
		want   string
	}{
		{"first rules", nil, func(n *syncedNode) {
			n.setThere(hostInbound, `{"dest":"127.0.0.1:444","path":"/a"},{"dest":"127.0.0.1:8080","xver":1}`)
		}, "/a>#child|>127.0.0.1:8080 1"},
		{"another order, and one changed", func(n *syncedNode) []FallbackInput { return []FallbackInput{child(n), {Dest: "1.1.1.1:80"}} }, func(n *syncedNode) {
			n.setThere(hostInbound, `{"dest":"1.1.1.1:80"},{"dest":"127.0.0.1:444","path":"/b"}`)
		}, ">1.1.1.1:80|/b>#child"},
		{"all removed", func(n *syncedNode) []FallbackInput { return []FallbackInput{child(n)} }, func(n *syncedNode) {
			n.setThere(hostInbound, "")
		}, ""},
		{"the target on another port", func(n *syncedNode) []FallbackInput { return []FallbackInput{child(n)} }, func(n *syncedNode) {
			n.remote.change(childInbound, func(ib *model.Inbound) { ib.Port, ib.Tag = 555, "in-555-tcp" })
			n.setThere(hostInbound, `{"dest":"127.0.0.1:555","path":"/a"}`)
		}, "/a>#child"},
		{"removed along with a move of its target", func(n *syncedNode) []FallbackInput { return []FallbackInput{child(n)} }, func(n *syncedNode) {
			n.remote.change(childInbound, func(ib *model.Inbound) { ib.Port, ib.Tag = 555, "in-555-tcp" })
			n.setThere(hostInbound, "")
		}, ""},
		{"a rule without a field in the list", func(n *syncedNode) []FallbackInput { return []FallbackInput{child(n)} }, func(n *syncedNode) {
			n.setThere(hostInbound, `{"dest":8080}`)
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newSharingNode(t)
			if tc.here != nil {
				n.setHere(tc.here(n)...)
				n.sync()
				n.sync()
			}
			tc.change(n)
			there := n.remote.inbounds()[0].Settings
			n.remote.writes(true)
			for range 3 {
				n.sync()
			}
			if got := storedRules(t, n.row("host").Id); got != tc.want {
				t.Errorf("the master has %q, want %q", got, tc.want)
			}
			if writes := n.remote.writes(false); len(writes) != 0 || reloadNode(t, n.node.Id).ConfigDirty {
				t.Errorf("the master pushed %v back to the node, or is about to", writes)
			}
			// What the node gets with a later edit of something else is the list it has.
			n.edit("host", func(ib *model.Inbound) { ib.Total = 5 })
			n.sync()
			now := n.remote.inbounds()[0]
			if fmt.Sprint(settingsFallbacks(now.Settings)) != fmt.Sprint(settingsFallbacks(there)) || now.Total != 5 {
				t.Errorf("after an edit the node has %s and a total of %d, want the rules of %s and 5", now.Settings, now.Total, there)
			}
		})
	}
}

// The edit that has not reached the node yet wins over what its admin did meanwhile.
func TestUndeliveredFallbacksOfTheMasterWin(t *testing.T) {
	n := newSharingNode(t)
	n.setHere(FallbackInput{Dest: "1.1.1.1:80"})
	n.sync()
	n.setThere(hostInbound, `{"dest":"1.1.1.1:81"}`)
	n.setHere(FallbackInput{Dest: "1.1.1.1:82"})
	n.sync()
	n.sync()
	assertFallbackDests(t, "the node", n.remote.inbounds()[0].Settings, "1.1.1.1:82")
	if got := storedRules(t, n.row("host").Id); got != ">1.1.1.1:82" {
		t.Errorf("the master has %q", got)
	}
}

// A node of an older build comes up with rules of its own that its master never saw.
func TestFallbacksOfANodeThatWasUpdated(t *testing.T) {
	for _, tc := range []struct {
		name, here, there, want string
	}{
		{"the master has none", "", `{"dest":"1.1.1.1:81"}`, "1.1.1.1:81"},
		{"both have some", "1.1.1.1:80", `{"dest":"1.1.1.1:81"}`, "1.1.1.1:80"},
		{"the node has one more", "1.1.1.1:80", `{"dest":"1.1.1.1:80"},{"dest":"1.1.1.1:81"}`, "1.1.1.1:80"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := newSharingNode(t)
			n.remote.sharesFallbacks = false
			if tc.here != "" {
				n.setHere(FallbackInput{Dest: tc.here})
			}
			n.tick()
			if err := database.GetDB().Model(&model.NodeInboundBase{}).Where("1 = 1").Update("fallbacks", "").Error; err != nil {
				t.Fatal(err)
			}
			n.setThere(hostInbound, tc.there)
			n.remote.sharesFallbacks = true
			// Without a new runtime, which would forget what was pushed before the update.
			for range 3 {
				n.tick()
			}
			assertFallbackDests(t, "the node", n.remote.inbounds()[0].Settings, tc.want)
			if got := storedRules(t, n.row("host").Id); got != ">"+tc.want {
				t.Errorf("the master has %q, want %q", got, ">"+tc.want)
			}
			if reloadNode(t, n.node.Id).ConfigDirty {
				t.Error("the node stays pending")
			}
			// From here on an edit of the node counts.
			n.setThere(hostInbound, `{"dest":"1.1.1.1:90"}`)
			n.sync()
			if got := storedRules(t, n.row("host").Id); got != ">1.1.1.1:90" {
				t.Errorf("after an edit on the node the master has %q", got)
			}
		})
	}
}

// A rule to an inbound that is off waits on the master. Its absence on the node is not the node's doing.
func TestFallbackTheNodeWasNotSentStays(t *testing.T) {
	n := newSharingNode(t)
	n.remote.knowsServing = true
	if _, err := n.svc.SetInboundEnable(n.row("child").Id, false); err != nil {
		t.Fatal(err)
	}
	n.sync()
	n.setHere(FallbackInput{ChildId: n.row("child").Id}, FallbackInput{Dest: "1.1.1.1:80"})
	n.sync()
	n.sync()
	assertFallbackDests(t, "the node", n.remote.inbounds()[0].Settings, "1.1.1.1:80")
	n.setThere(hostInbound, `{"dest":"1.1.1.1:81"}`)
	n.sync()
	if got := storedRules(t, n.row("host").Id); got != ">1.1.1.1:81|>#child" {
		t.Fatalf("the master has %q, want the edited rule and the one that waits", got)
	}
	if _, err := n.svc.SetInboundEnable(n.row("child").Id, true); err != nil {
		t.Fatal(err)
	}
	n.sync()
	n.sync()
	assertFallbackDests(t, "the node", n.remote.inbounds()[0].Settings, "1.1.1.1:81", "127.0.0.1:444")
}

func tlsHostStream(t *testing.T) string {
	t.Helper()
	cert, key := writeTestCertificate(t)
	return fmt.Sprintf(`{"network":"tcp","security":"tls","tlsSettings":{"certificates":[{"certificateFile":%q,"keyFile":%q}]}}`, cert, key)
}

// nodePanel is this panel as a node: a host with TLS and a child, as its admin made them.
func nodePanel(t *testing.T) (host, child *model.Inbound) {
	t.Helper()
	setupBulkDB(t)
	useTestRuntimeManager(t).SetLocalRuntimeOverride(&fakeNodeRuntime{})
	const settings = `{"clients":[],"decryption":"none"}`
	host = mkInboundStream(t, 31201, model.VLESS, settings, tlsHostStream(t))
	child = mkInboundStream(t, 31202, model.VLESS, settings, `{"network":"tcp","security":"none"}`)
	if err := database.GetDB().Model(&model.Inbound{}).Where("1 = 1").Update("user_id", 1).Error; err != nil {
		t.Fatal(err)
	}
	host.UserId, child.UserId = 1, 1
	return host, child
}

func snapshotOf(t *testing.T, known string) *runtime.NodeTrafficSnapshotV1 {
	t.Helper()
	snap, err := nodeTrafficSnapshot(database.GetDB(), 1, known, "guid")
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// A poll that names the last revision gets nothing new, so each edit of the list has to change it.
func TestNodeReportsTheFallbacksItsAdminSets(t *testing.T) {
	host, child := nodePanel(t)
	rules := &FallbackService{}
	last := snapshotOf(t, "")
	for _, step := range []struct {
		name string
		edit func() error
		want []string
	}{
		{"set", func() error { return rules.SetByMaster(host.Id, []FallbackInput{{ChildId: child.Id}, {Dest: "8080"}}) }, []string{"127.0.0.1:31202", "8080"}},
		{"one changed", func() error { return rules.SetByMaster(host.Id, []FallbackInput{{ChildId: child.Id}, {Dest: "8081"}}) }, []string{"127.0.0.1:31202", "8081"}},
		{"the target moves", func() error {
			return database.GetDB().Model(child).Update("port", 31203).Error
		}, []string{"127.0.0.1:31203", "8081"}},
		{"removed", func() error { return rules.SetByMaster(host.Id, nil) }, nil},
	} {
		if same := snapshotOf(t, last.Revision); same.Structure != nil {
			t.Fatalf("before %q the node reports its inbounds again", step.name)
		}
		if err := step.edit(); err != nil {
			t.Fatal(err)
		}
		next := snapshotOf(t, last.Revision)
		if next.Structure == nil {
			t.Fatalf("after %q the node reports no change", step.name)
		}
		assertFallbackDests(t, "the report after "+step.name, next.Structure.Inbounds[0].Settings, step.want...)
		parts, err := nodeTrafficSnapshot(database.GetDB(), 1, last.Revision, "guid", nodeSnapshotOptions{structureMode: runtime.SnapshotStructureModePartsV1})
		if err != nil {
			t.Fatal(err)
		}
		ref := parts.Structure.InboundRefs[0]
		part, err := nodeTrafficSnapshotPart(database.GetDB(), database.ConnectionGeneration(), "guid", 1, ref.ID, ref.Token)
		if err != nil {
			t.Fatal(err)
		}
		assertFallbackDests(t, "the part after "+step.name, part.Settings, step.want...)
		last = next
	}
	var stored model.Inbound
	if err := database.GetDB().First(&stored, host.Id).Error; err != nil {
		t.Fatal(err)
	}
	assertFallbackDests(t, "the stored inbound", stored.Settings)
}

// pushToNode is the master sending host with these settings, naming what it changed.
func pushToNode(t *testing.T, host *model.Inbound, settings string, changed ...string) error {
	t.Helper()
	sent := *host
	sent.Settings, sent.NamesChanges, sent.ChangedFields, sent.RosterScoped = settings, true, changed, true
	_, _, err := (&InboundService{FromNodeSync: true}).UpdateInbound(&sent)
	return err
}

func TestNodeKeepsPushedFallbacksInItsList(t *testing.T) {
	const bare = `{"clients":[],"decryption":"none"}`
	with := func(rules string) string { return bare[:len(bare)-1] + `,"fallbacks":[` + rules + `]}` }
	host, child := nodePanel(t)
	rules := &FallbackService{}
	// Only the admin of the node may lead to a service of the node, and a master keeps such a rule.
	if err := rules.SetByMaster(host.Id, []FallbackInput{{Dest: "127.0.0.1:8080"}}); err != nil {
		t.Fatal(err)
	}
	if err := pushToNode(t, host, with(`{"dest":"127.0.0.1:8081"}`), runtime.InboundPartProtocol); err == nil {
		t.Fatal("the master could lead to a service of the node")
	}
	check := func(what, want string) {
		t.Helper()
		if got := storedRules(t, host.Id); got != want {
			t.Errorf("%s: the node has %q, want %q", what, got, want)
		}
		var stored model.Inbound
		if err := database.GetDB().First(&stored, host.Id).Error; err != nil {
			t.Fatal(err)
		}
		assertFallbackDests(t, what+": the settings beside the list", stored.Settings)
	}
	push := func(what, settings, want string, changed ...string) {
		t.Helper()
		if err := pushToNode(t, host, settings, changed...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		check(what, want)
	}
	push("another part is pushed", bare, ">127.0.0.1:8080", runtime.InboundPartRemark)
	kept := with(`{"dest":"1.1.1.1:80","path":"/x"},{"dest":"127.0.0.1:8080"}`)
	push("a rule is added", kept, "/x>1.1.1.1:80|>127.0.0.1:8080", runtime.InboundPartProtocol)
	if err := rules.SetByMaster(host.Id, []FallbackInput{{Dest: "127.0.0.1:8080"}, {ChildId: child.Id}}); err != nil {
		t.Fatal(err)
	}
	push("the same push after an edit here", kept, "/x>1.1.1.1:80|>127.0.0.1:8080", runtime.InboundPartProtocol)
	push("all are removed", bare, "", runtime.InboundPartProtocol)
	if err := rules.SetByMaster(host.Id, []FallbackInput{{Dest: "1.1.1.1:80"}}); err != nil {
		t.Fatal(err)
	}
	push("decryption is turned on", strings.Replace(bare, `"none"`, `"mlkem768x25519plus.native.600s.MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY"`, 1), "", runtime.InboundPartProtocol)
}

// A new inbound comes with its rules, before the node has an id for it.
func TestNodeTakesANewInboundWithItsFallbacks(t *testing.T) {
	nodePanel(t)
	now := identityInbound("in-31204-tcp", 31204, "new", oursUUID, 0)
	now.StreamSettings, now.UserId = tlsHostStream(t), 1
	now.Settings = now.Settings[:len(now.Settings)-1] + `,"fallbacks":[{"dest":"1.1.1.1:80","path":"/x"}]}`
	made, _, err := (&InboundService{FromNodeSync: true}).AddInbound(&now)
	if err != nil {
		t.Fatal(err)
	}
	if got := storedRules(t, made.Id); got != "/x>1.1.1.1:80" {
		t.Errorf("the node has %q", got)
	}
	assertFallbackDests(t, "the stored inbound", made.Settings)
}

// Nodes of v3.11.0 and v3.13.5 kept pushed rules in the settings alone, where the admin did not see them.
func TestRulesKeptInTheSettingsAreListed(t *testing.T) {
	for _, tc := range []struct{ name, raw, listed string }{
		{"rules the list can hold", `{"dest":"127.0.0.1:31202","path":"/a"},{"dest":"1.1.1.1:80"}`, "/a>#child|>1.1.1.1:80"},
		{"a rule it has no field for", `{"dest":8080}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, child := nodePanel(t)
			settings := `{"clients":[],"decryption":"none","fallbacks":[` + tc.raw + `]}`
			if err := database.GetDB().Model(host).Update("settings", settings).Error; err != nil {
				t.Fatal(err)
			}
			if err := database.GetDB().Model(child).Update("remark", "child").Error; err != nil {
				t.Fatal(err)
			}
			if got := storedRules(t, host.Id); got != tc.listed {
				t.Errorf("the list shows %q, want %q", got, tc.listed)
			}
			// Saving an empty list removes what it showed, and nothing it did not show.
			if err := (&FallbackService{}).SetByMaster(host.Id, nil); err != nil {
				t.Fatal(err)
			}
			var stored model.Inbound
			if err := database.GetDB().First(&stored, host.Id).Error; err != nil {
				t.Fatal(err)
			}
			if removed := len(settingsFallbacks(stored.Settings)) == 0; removed != (tc.listed != "") {
				t.Errorf("after an empty list was saved the settings are %s", stored.Settings)
			}
		})
	}
}

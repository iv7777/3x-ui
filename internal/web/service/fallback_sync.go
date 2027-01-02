package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"

	"gorm.io/gorm"
)

// Panels exchange the fallbacks of an inbound in its settings, where each rule leads to an address. Both keep them
// in rows, which can name an inbound instead.

// fallbackRule is a row with the entry the core gets for it; idle is one to an inbound that is off.
type fallbackRule struct {
	row   model.InboundFallback
	entry map[string]any
	idle  bool
}

// resolveFallbacks builds the rules of each host in order. reported are children that differ from their stored row.
func resolveFallbacks(tx *gorm.DB, hosts []int, reported map[int]*model.Inbound) (map[int][]fallbackRule, error) {
	var rows []model.InboundFallback
	for _, batch := range chunkInts(hosts, sqlInChunk) {
		var some []model.InboundFallback
		if err := tx.Where("master_id IN ?", batch).Order("sort_order ASC, id ASC").Find(&some).Error; err != nil {
			return nil, err
		}
		rows = append(rows, some...)
	}
	var ids []int
	for i := range rows {
		if rows[i].ChildId > 0 && reported[rows[i].ChildId] == nil {
			ids = append(ids, rows[i].ChildId)
		}
	}
	children := make(map[int]*model.Inbound, len(ids)+len(reported))
	for _, batch := range chunkInts(ids, sqlInChunk) {
		var some []model.Inbound
		if err := tx.Select("id", "listen", "port", "enable", "stream_settings").Where("id IN ?", batch).Find(&some).Error; err != nil {
			return nil, err
		}
		for i := range some {
			children[some[i].Id] = &some[i]
		}
	}
	for id, child := range reported {
		children[id] = child
	}
	rules := make(map[int][]fallbackRule, len(hosts))
	for _, row := range rows {
		child := children[row.ChildId]
		if entry := fallbackEntry(row, child); entry != nil {
			idle := strings.TrimSpace(row.Dest) == "" && !child.Enable
			rules[row.MasterId] = append(rules[row.MasterId], fallbackRule{row: row, entry: entry, idle: idle})
		}
	}
	return rules, nil
}

// fallbackEntry is row as the core reads it, or nil if it leads nowhere.
func fallbackEntry(row model.InboundFallback, child *model.Inbound) map[string]any {
	dest, xver := strings.TrimSpace(row.Dest), row.Xver
	if dest == "" {
		if child == nil {
			return nil
		}
		dest = fallbackDest(child)
		// A child that accepts PROXY protocol rejects a fallback without the header (#6835);
		// deriving it here keeps the row right through either order of toggling.
		if xver == 0 && acceptsProxyProtocol(child.StreamSettings) {
			xver = 1
		}
	}
	entry := map[string]any{"dest": dest}
	for key, value := range map[string]string{"name": row.Name, "alpn": row.Alpn, "path": row.Path} {
		if value != "" {
			entry[key] = value
		}
	}
	if xver > 0 {
		entry["xver"] = xver
	}
	return entry
}

// ruleKey is the same for two entries that say the same, whether read from JSON or built here.
func ruleKey(entry map[string]any) string {
	raw, _ := json.Marshal(entry)
	return string(raw)
}

func ruleKeys(rules []fallbackRule) []string {
	keys := make([]string, 0, len(rules))
	for _, rule := range rules {
		keys = append(keys, ruleKey(rule.entry))
	}
	return keys
}

func replaceFallbacks(tx *gorm.DB, hostID int, rows []model.InboundFallback) error {
	if err := tx.Where("master_id = ?", hostID).Delete(&model.InboundFallback{}).Error; err != nil {
		return err
	}
	for i := range rows {
		rows[i].Id, rows[i].MasterId = 0, hostID
		if err := tx.Create(&rows[i]).Error; err != nil {
			return err
		}
	}
	return nil
}

// fallbackRowOf is entry as a row, if a row says all of it: raw settings can hold what the list has no field for.
func fallbackRowOf(entry map[string]any) (row model.InboundFallback, ok bool) {
	raw, err := json.Marshal(entry)
	if err != nil || json.Unmarshal(raw, &row) != nil {
		return row, false
	}
	row.Id, row.MasterId, row.ChildId, row.SortOrder = 0, 0, 0, 0
	built := fallbackEntry(row, nil)
	return row, built != nil && ruleKey(built) == string(raw)
}

// linkFallback points row at the one inbound beside its host that gives exactly the same entry, so that the rule
// follows that inbound from now on.
func linkFallback(row model.InboundFallback, siblings []model.Inbound) model.InboundFallback {
	want := ruleKey(fallbackEntry(row, nil))
	linked, found := row, 0
	for i := range siblings {
		for _, xver := range slices.Compact([]int{0, row.Xver}) {
			to := row
			to.ChildId, to.Dest, to.Xver = siblings[i].Id, "", xver
			if ruleKey(fallbackEntry(to, &siblings[i])) == want {
				linked, found = to, found+1
				break
			}
		}
	}
	if found != 1 {
		return row
	}
	return linked
}

// fallbackSiblings are the inbounds a rule of host can name.
func fallbackSiblings(tx *gorm.DB, host *model.Inbound, reported map[int]*model.Inbound) ([]model.Inbound, error) {
	near, err := inboundsOnServer(tx, host.NodeID, host.Id)
	if err != nil {
		return nil, err
	}
	query := tx.Select("id", "listen", "port", "enable", "protocol", "stream_settings", "settings", "node_id", "origin_node_guid").Where("id <> ?", host.Id)
	if host.NodeID == nil {
		query = query.Where("node_id IS NULL")
	} else {
		query = query.Where("node_id = ?", *host.NodeID)
	}
	var siblings []model.Inbound
	if err := query.Order("id").Find(&siblings).Error; err != nil {
		return nil, err
	}
	for i := range siblings {
		if now := reported[siblings[i].Id]; now != nil {
			siblings[i] = *now
		}
	}
	return slices.DeleteFunc(siblings, func(ib model.Inbound) bool {
		return !near(&ib) || inboundTransports(ib.Protocol, ib.StreamSettings, ib.Settings)&transportTCP == 0
	}), nil
}

// settingsRules are the rules in the settings of host as rows, or none if rows cannot hold them all.
func settingsRules(tx *gorm.DB, host *model.Inbound) ([]model.InboundFallback, error) {
	list := settingsFallbacks(host.Settings)
	if len(list) == 0 || !inboundCanHostFallbacks(host) {
		return nil, nil
	}
	siblings, err := fallbackSiblings(tx, host, nil)
	if err != nil {
		return nil, err
	}
	rows := make([]model.InboundFallback, 0, len(list))
	for i, entry := range list {
		row, ok := fallbackRowOf(entry)
		if !ok {
			return nil, nil
		}
		row = linkFallback(row, siblings)
		row.MasterId, row.SortOrder = host.Id, i
		rows = append(rows, row)
	}
	return rows, nil
}

// takeFallbacks makes list the rules of host, with the rows in keep behind them. A list that rows cannot hold stays
// in the settings: inRows is false then, as for an empty one.
func takeFallbacks(tx *gorm.DB, host *model.Inbound, list []map[string]any, keep []fallbackRule, reported map[int]*model.Inbound) (changed, inRows bool, err error) {
	resolved, err := resolveFallbacks(tx, []int{host.Id}, reported)
	if err != nil {
		return false, false, err
	}
	current := resolved[host.Id]
	wanted := make([]string, 0, len(list)+len(keep))
	rows := make([]model.InboundFallback, 0, len(list)+len(keep))
	for _, entry := range list {
		row, ok := fallbackRowOf(entry)
		if !ok {
			return len(current) > 0, false, replaceFallbacks(tx, host.Id, nil)
		}
		wanted, rows = append(wanted, ruleKey(entry)), append(rows, row)
	}
	for _, rule := range keep {
		wanted, rows = append(wanted, ruleKey(rule.entry)), append(rows, rule.row)
	}
	if slices.Equal(wanted, ruleKeys(current)) {
		return false, len(current) > 0, nil
	}
	var siblings []model.Inbound
	if len(list) > 0 {
		if siblings, err = fallbackSiblings(tx, host, reported); err != nil {
			return false, false, err
		}
	}
	for i := range rows {
		if i < len(list) {
			// A row that says the same already may name its inbound, or an address on purpose.
			at := slices.IndexFunc(current, func(rule fallbackRule) bool { return ruleKey(rule.entry) == wanted[i] })
			if at >= 0 {
				rows[i] = current[at].row
				current = slices.Delete(current, at, at+1)
			} else {
				rows[i] = linkFallback(rows[i], siblings)
			}
		}
		rows[i].SortOrder = i
	}
	return true, len(rows) > 0, replaceFallbacks(tx, host.Id, rows)
}

// tellsFallbacks reports whether the settings of ib say which rules it has. On a transport without fallbacks both
// panels keep theirs for later; decryption rules them out, so there are none.
func tellsFallbacks(ib *model.Inbound) bool {
	return inboundCanHostFallbacks(ib) || ib.Protocol == model.VLESS && vlessDecryptionEnabled(ib.Settings)
}

// takePushedFallbacks moves the rules a master pushed with inbound into rows, where the admin of this node edits them.
func takePushedFallbacks(tx *gorm.DB, inbound *model.Inbound) (changed bool, err error) {
	if inbound.NodeID != nil || !tellsFallbacks(inbound) {
		return false, nil
	}
	var list []map[string]any
	if inboundCanHostFallbacks(inbound) {
		list = settingsFallbacks(inbound.Settings)
	}
	changed, inRows, err := takeFallbacks(tx, inbound, list, nil, nil)
	if err == nil && inRows {
		inbound.Settings = model.SettingsWithoutFallbacks(inbound.Settings)
	}
	return changed, err
}

// reportFallbacks puts the rules this panel has in rows into the settings of its own inbounds, for a master to read.
func reportFallbacks(tx *gorm.DB, inbounds ...*model.Inbound) error {
	hosts := make([]int, 0, len(inbounds))
	for _, ib := range inbounds {
		if ib.NodeID == nil && inboundCanHostFallbacks(ib) {
			hosts = append(hosts, ib.Id)
		}
	}
	rules, err := resolveFallbacks(tx, hosts, nil)
	if err != nil {
		return err
	}
	for _, ib := range inbounds {
		if len(rules[ib.Id]) == 0 {
			continue
		}
		shown, err := withFallbacks(ib, ruleEntries(rules[ib.Id]))
		if err != nil {
			return err
		}
		ib.Settings = shown.Settings
	}
	return nil
}

// ReportFallbacks shows a master the inbounds with the rules set on this panel.
func ReportFallbacks(inbounds []*model.Inbound) error {
	return reportFallbacks(database.GetDB(), inbounds...)
}

// fallbackRevisions gives the revision of each inbound that has rules, so that an edit of them or of an inbound they
// lead to shows as one of their host: the rows have no revision of their own.
func fallbackRevisions(tx *gorm.DB, revisions map[int]string) error {
	hosts := make([]int, 0, len(revisions))
	for id := range revisions {
		hosts = append(hosts, id)
	}
	slices.Sort(hosts)
	rules, err := resolveFallbacks(tx, hosts, nil)
	if err != nil {
		return err
	}
	for id, own := range rules {
		if validInboundSnapshotRevision(revisions[id]) {
			sum := sha256.Sum256([]byte(revisions[id] + strings.Join(ruleKeys(own), "")))
			revisions[id] = hex.EncodeToString(sum[:16])
		}
	}
	return nil
}

// agreedFallbacks is list as a base keeps it. An empty base is one from before the node shared its rules.
func agreedFallbacks(list []map[string]any) string {
	keys := make([]string, 0, len(list))
	for _, entry := range list {
		keys = append(keys, ruleKey(entry))
	}
	raw, _ := json.Marshal(keys)
	return string(raw)
}

// adoptFallbacks takes over what the admin of the node changed in the rules of c since both panels last agreed on
// them. Without such a base the rules of this panel win, and owed says that the node has to get them.
func adoptFallbacks(tx *gorm.DB, c, snapIb *model.Inbound, agreed string, reported map[int]*model.Inbound) (changed, inRows, owed bool, err error) {
	list := settingsFallbacks(snapIb.Settings)
	now, err := resolveFallbacks(tx, []int{c.Id}, reported)
	if err != nil {
		return false, false, false, err
	}
	rules := now[c.Id]
	if agreed == agreedFallbacks(list) {
		return false, len(rules) > 0, false, nil
	}
	if agreed == "" && len(rules) > 0 {
		there := agreedFallbacks(list)
		sent := slices.DeleteFunc(slices.Clone(rules), func(rule fallbackRule) bool { return rule.idle })
		return false, true, there != agreedFallbacks(ruleEntries(rules)) && there != agreedFallbacks(ruleEntries(sent)), nil
	}
	var known []string
	if agreed != "" {
		if err := json.Unmarshal([]byte(agreed), &known); err != nil {
			return false, false, false, err
		}
	}
	before, err := resolveFallbacks(tx, []int{c.Id}, nil)
	if err != nil {
		return false, false, false, err
	}
	for _, entry := range list {
		known = append(known, ruleKey(entry))
	}
	// A rule the node never had, as its target is off, is not one that was removed there.
	keep := slices.DeleteFunc(slices.Clone(rules), func(rule fallbackRule) bool {
		return slices.Contains(known, ruleKey(rule.entry)) || slices.ContainsFunc(before[c.Id], func(old fallbackRule) bool {
			return old.row.Id == rule.row.Id && slices.Contains(known, ruleKey(old.entry))
		})
	})
	host := *c
	host.Protocol, host.StreamSettings = snapIb.Protocol, snapIb.StreamSettings
	changed, inRows, err = takeFallbacks(tx, &host, list, keep, reported)
	return changed, inRows, false, err
}

func ruleEntries(rules []fallbackRule) []map[string]any {
	entries := make([]map[string]any, 0, len(rules))
	for _, rule := range rules {
		entries = append(entries, rule.entry)
	}
	return entries
}

// reportedInbound is c with the listener the node has for it now.
func reportedInbound(c, snapIb *model.Inbound) *model.Inbound {
	now := *c
	now.Listen, now.Port, now.Enable, now.Protocol = snapIb.Listen, snapIb.Port, snapIb.Enable, snapIb.Protocol
	now.StreamSettings, now.Settings = snapIb.StreamSettings, snapIb.Settings
	return &now
}

// sharesFallbacks reports whether snapIb comes with the rules its node has for it; those of a server below it are not its own.
func sharesFallbacks(node *model.Node, snap *runtime.TrafficSnapshot, snapIb *model.Inbound) bool {
	return snap.SharesFallbacks && node.ServerBelow(snapIb.OriginNodeGuid) == "" && tellsFallbacks(snapIb)
}

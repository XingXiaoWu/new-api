package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

// Only the sync transaction can create these bindings. Unlike plugin::model
// prices, they confer no price on another channel using the same plugin.
// Alias ownership is exclusive because metadata is global by model name.
type ChannelModelBinding struct {
	Alias             string `gorm:"size:128;primaryKey"`
	ChannelID         int    `gorm:"not null;index"`
	PluginKey         string `gorm:"size:128;not null"`
	UpstreamID        string `gorm:"size:255;not null"`
	BillingExpr       string `gorm:"type:text;not null"`
	MetaID            int    `gorm:"not null"`
	UsageHash         string `gorm:"size:64;not null"`
	DescriptionHash   string `gorm:"size:64;not null"`
	GenerationOptions string `gorm:"type:text"`
}

type ModelSyncItem struct {
	Alias             string             `json:"alias"`
	UpstreamID        string             `json:"upstream_id"`
	BillingExpr       string             `json:"billing_expr"`
	Description       string             `json:"description"`
	GenerationOptions *GenerationOptions `json:"generation_options,omitempty"`
}

type ModelSyncPreview struct {
	Removed   []string        `json:"removed,omitempty"`
	Repaired  []string        `json:"repaired,omitempty"`
	Version   string          `json:"version"`
	Items     []ModelSyncItem `json:"items"`
	Conflicts []string        `json:"conflicts"`
}

type ChannelModelSync struct {
	MirrorCatalog bool
	channel       *Channel
	plugin        *jsplugin.LoadedPlugin
	generation    uint64
	bindings      []ChannelModelBinding
	Items         []ModelSyncItem
}

// ChannelCatalogOverrides limits replacement and channel-first pricing to the
// plugin whose entire channel is managed by its upstream catalog. Other mirror
// plugins still own only their confirmed bindings.
func ChannelCatalogOverrides(pluginKey string) bool {
	return pluginKey == "xiaolongbao"
}

func SupportsModelSync(ctx context.Context, p *jsplugin.LoadedPlugin) bool {
	if p == nil || !p.Meta.HasTaskPart() || p.Engine == nil || !p.Engine.HasExport("modelSync") {
		return false
	}
	ok, err := p.Engine.HasCallablePath(ctx, "modelSync")
	return ok && err == nil
}

// Include units and field types, not localized labels. A hot reload must not
// silently reinterpret a previously confirmed price.
func usageHash(plugin *jsplugin.LoadedPlugin, upstream, alias string) string {
	schema, _ := plugin.Meta.UsageForModels(upstream, alias)
	fields := make(map[string]jsplugin.UsageFieldSchema, len(schema))
	for k, v := range schema {
		fields[k] = jsplugin.UsageFieldSchema{Type: v.Type, Unit: v.Unit, Enum: v.Enum}
	}
	raw, _ := common.Marshal(fields)
	return descriptionHash(string(raw))
}

func (b ChannelModelBinding) matches(plugin *jsplugin.LoadedPlugin, upstream string) bool {
	if b.PluginKey != plugin.Meta.Key || b.UpstreamID != upstream || b.UsageHash != usageHash(plugin, upstream, b.Alias) {
		return false
	}
	schema, _ := plugin.Meta.UsageForModels(upstream, b.Alias)
	return billing_setting.TaskExprCompatible(b.BillingExpr, schema)
}

// ResolveChannelModelExpr checks the actual route on each attempt, never the
// alias-only display cache. A changed mapping cannot inherit the old price.
func ResolveChannelModelExpr(ctx context.Context, channelID int, plugin *jsplugin.LoadedPlugin, alias, upstream string) (string, error) {
	if plugin == nil || plugin.Engine == nil || !plugin.Engine.HasExport("modelSync") {
		return "", nil
	}
	var b ChannelModelBinding
	result := DB.WithContext(ctx).Where("channel_id = ? AND alias = ?", channelID, alias).Limit(1).Find(&b)
	if result.Error != nil || result.RowsAffected == 0 {
		return "", result.Error
	}
	if b.Alias != alias || !SupportsModelSync(ctx, plugin) || !b.matches(plugin, upstream) {
		return "", errors.New("channel model binding changed")
	}
	return b.BillingExpr, nil
}

func NewChannelModelSync(ctx context.Context, ch *Channel, p *jsplugin.LoadedPlugin) (*ChannelModelSync, error) {
	plan := &ChannelModelSync{channel: ch, plugin: p, generation: jsplugin.DefaultRegistry.Generation().Number}
	err := DB.WithContext(ctx).Where("channel_id = ?", ch.Id).Order("alias").Find(&plan.bindings).Error
	return plan, err
}

// Never infer ownership from a manually entered mapping, even an exact match.
func (p *ChannelModelSync) Previous() map[string]string {
	previous := make(map[string]string)
	for _, b := range p.bindings {
		if b.PluginKey == p.plugin.Meta.Key {
			previous[b.UpstreamID] = b.Alias
		}
	}
	return previous
}

func (p *ChannelModelSync) version(ch *Channel, bindings []ChannelModelBinding) (string, error) {
	data, err := common.Marshal([]any{ch.Id, ch.Type, ch.Status, ch.Setting, ch.BaseURL, ch.Key, ch.Models, ch.ModelMapping, ch.Group, ch.ChannelInfo.IsMultiKey, ch.ChannelInfo.MultiKeyStatusList, p.plugin.Meta.Key, p.plugin.Meta.Version, p.generation, bindings, p.Items, p.MirrorCatalog})
	if err != nil {
		return "", err
	}
	return common.GenerateHMACWithKey([]byte(common.SessionSecret), string(data)), nil
}

func (p *ChannelModelSync) current() bool {
	g := jsplugin.DefaultRegistry.Generation()
	plugin, ok := g.Get(p.plugin.Meta.Key)
	return ok && g.Number == p.generation && plugin == p.plugin
}

// Reconcile rechecks the exact inputs used before the network reads. An empty
// version is strictly read-only; apply recompiles rather than accepting a draft.
func (p *ChannelModelSync) Reconcile(ctx context.Context, version string) (*ModelSyncPreview, error) {
	return p.reconcile(ctx, version, nil)
}

// ApplyScheduled uses the collected catalog once. The same transaction checks
// the channel snapshot, plugin generation, conflicts and the claimed schedule.
func (p *ChannelModelSync) ApplyScheduled(ctx context.Context, schedule ChannelModelSyncSchedule) error {
	_, err := p.reconcile(ctx, "", &schedule)
	return err
}

func (p *ChannelModelSync) reconcile(ctx context.Context, version string, schedule *ChannelModelSyncSchedule) (*ModelSyncPreview, error) {
	slices.SortFunc(p.Items, func(a, b ModelSyncItem) int { return strings.Compare(a.UpstreamID, b.UpstreamID) })
	expected, err := p.version(p.channel, p.bindings)
	apply := version != "" || schedule != nil
	if err != nil || len(p.Items) == 0 || !p.current() || version != "" && version != expected {
		return nil, ErrMetadataSyncConflict
	}
	preview := &ModelSyncPreview{Version: expected, Items: p.Items, Conflicts: []string{}}
	changed := false
	if apply {
		metadataMutationMu.Lock()
		defer metadataMutationMu.Unlock()
		modelPricingMutationMu.Lock()
		defer modelPricingMutationMu.Unlock()
	}
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		read := func() *gorm.DB { return tx }
		if apply {
			if err := lockMetadataMutation(tx); err != nil {
				return err
			}
			read = func() *gorm.DB { return lockForUpdate(tx) }
		}
		var channels []Channel
		if err := read().Select("id", "models", "model_mapping").Order("id").Find(&channels).Error; err != nil {
			return err
		}
		var ch Channel
		if err := read().First(&ch, p.channel.Id).Error; err != nil {
			return err
		}
		if schedule != nil {
			var current ChannelModelSyncSchedule
			if err := read().First(&current, ch.Id).Error; err != nil {
				return err
			}
			if current != *schedule || !current.Enabled || !current.matches(&ch, p.plugin.Meta.Key) || ch.Status != common.ChannelStatusEnabled {
				return ErrMetadataSyncConflict
			}
		}
		var bindings []ChannelModelBinding
		if err := read().Order("alias").Find(&bindings).Error; err != nil {
			return err
		}
		local := make([]ChannelModelBinding, 0)
		for _, b := range bindings {
			if b.ChannelID == ch.Id {
				local = append(local, b)
			}
		}
		if actual, err := p.version(&ch, local); err != nil || actual != expected {
			return ErrMetadataSyncConflict
		}
		var metadata []Model
		if err := read().Select("id", "model_name", "name_rule", "description", "sync_official", "remark", "icon", "tags", "vendor_id", "endpoints", "status").Find(&metadata).Error; err != nil {
			return err
		}
		prices, _, duplicates, err := readModelPricingMaps(read())
		if err != nil {
			return err
		}
		if len(duplicates) > 0 {
			preview.Conflicts = append(preview.Conflicts, "Duplicate pricing settings")
		}
		mapping, owned, obsolete := p.checkConflicts(preview, channels, bindings, metadata, prices)
		if !p.current() {
			return ErrMetadataSyncConflict
		}
		if !apply {
			return nil
		}
		if len(preview.Conflicts) > 0 {
			return ErrMetadataSyncConflict
		}
		changed, err = p.write(tx, &ch, mapping, owned, preview, obsolete, metadata)
		if err != nil {
			return err
		}
		if !p.current() {
			return ErrMetadataSyncConflict
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if changed {
		InitChannelCache()
	}
	return preview, nil
}

func descriptionHash(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

func (p *ChannelModelSync) checkConflicts(preview *ModelSyncPreview, channels []Channel, bindings []ChannelModelBinding, metadata []Model, prices map[string]map[string]any) (map[string]string, map[string]ChannelModelBinding, []int) {
	conflict := func(alias, reason string) { preview.Conflicts = append(preview.Conflicts, alias+": "+reason) }
	owned := make(map[string]ChannelModelBinding)
	reserved := make(map[string]bool)
	for _, b := range bindings {
		if b.ChannelID == p.channel.Id && b.PluginKey == p.plugin.Meta.Key {
			owned[b.Alias] = b
			continue
		}
		if b.ChannelID == p.channel.Id {
			conflict(b.Alias, "Plugin binding changed")
		}
		reserved[strings.ToLower(b.Alias)] = true
	}
	replace := p.MirrorCatalog && ChannelCatalogOverrides(p.plugin.Meta.Key)
	var mapping map[string]string
	for _, ch := range channels {
		local := ch.Id == p.channel.Id
		entries := make(map[string]string)
		if raw := ch.GetModelMapping(); raw != "" && (common.UnmarshalJsonStr(raw, &entries) != nil || entries == nil) {
			conflict(fmt.Sprint(ch.Id), "Invalid channel mapping")
			continue
		}
		if local {
			mapping = entries
			if replace {
				// Do not reserve this channel's old aliases or targets against
				// its own replacement. Other channels still reserve both.
				continue
			}
		}
		for _, name := range ch.GetModels() {
			if _, confirmed := owned[name]; !local || !confirmed {
				reserved[strings.ToLower(strings.TrimSpace(name))] = true
			}
		}
		for alias, target := range entries {
			if b, ok := owned[alias]; local && ok && b.UpstreamID == target {
				continue
			}
			reserved[strings.ToLower(alias)] = true
			reserved[strings.ToLower(target)] = true
		}
	}
	candidates := make(map[string]string)
	ids := make(map[string]bool)
	models := p.channel.GetModels()
	for _, item := range p.Items {
		name := item.Alias
		candidates[name] = item.UpstreamID
		ids[item.UpstreamID] = true
		b, confirmed := owned[name]
		if _, chain := mapping[item.UpstreamID]; reserved[strings.ToLower(name)] || (!replace && chain) {
			conflict(name, "Channel model or mapping already in use")
		}
		if replace {
			listed := slices.Contains(models, name)
			_, mapped := mapping[name]
			correct := confirmed && listed && mapping[name] == item.UpstreamID && b.matches(p.plugin, item.UpstreamID)
			if !correct && (confirmed || listed || mapped) {
				preview.Repaired = append(preview.Repaired, name)
			}
			for _, meta := range metadata {
				if meta.ModelName == name && meta.NameRule == NameRuleExact {
					continue
				}
				if meta.MatchesName(name) || strings.EqualFold(meta.ModelName, name) {
					conflict(name, "Existing or modified metadata")
				}
			}
			continue
		}
		for alias, id := range mapping {
			if id == item.UpstreamID && alias != name {
				conflict(name, "Upstream already mapped")
				break
			}
		}
		if confirmed && !b.matches(p.plugin, item.UpstreamID) {
			conflict(name, "Confirmed upstream or usage schema changed")
		}
		if target, exists := mapping[name]; confirmed && (target != b.UpstreamID || !slices.Contains(models, name)) {
			if !p.MirrorCatalog || (exists && target != b.UpstreamID) {
				conflict(name, "Confirmed channel mapping changed")
			} else {
				preview.Repaired = append(preview.Repaired, name)
			}
		}
		match := false
		for _, meta := range metadata {
			if !meta.MatchesName(name) && !strings.EqualFold(meta.ModelName, name) {
				continue
			}
			if !confirmed || meta.Id != b.MetaID || meta.ModelName != name || meta.NameRule != NameRuleExact || meta.SyncOfficial != 0 || descriptionHash(meta.Description) != b.DescriptionHash {
				conflict(name, "Existing or modified metadata")
				continue
			}
			match = true
		}
		if confirmed && !match {
			conflict(name, "Confirmed metadata missing or changed")
		}
		_, _, expr := billing_setting.ResolveTaskBillingExpr(p.plugin.Meta.Key, name, item.UpstreamID)
		_, price := ratio_setting.GetModelPrice(name, false)
		if expr || price || ratio_setting.HasConfiguredModelRatio(name) || len(modelPricingValues(prices, name)) != 0 || len(modelPricingValues(prices, ratio_setting.RoutingMatchModelName(name))) != 0 {
			conflict(name, "Existing price configuration")
		}
	}
	// Only a complete catalog can retire bindings. A renamed ID is not a deletion.
	var obsolete []int
	for _, b := range p.bindings {
		if candidates[b.Alias] == b.UpstreamID || replace && candidates[b.Alias] != "" {
			continue
		}
		if !p.MirrorCatalog || b.PluginKey != p.plugin.Meta.Key || !replace && (candidates[b.Alias] != "" || ids[b.UpstreamID]) {
			conflict(b.Alias, "Confirmed model missing or renamed")
			continue
		}
		if target, ok := mapping[b.Alias]; !replace && ok && target != b.UpstreamID {
			conflict(b.Alias, "Confirmed channel mapping changed")
			continue
		}
		preview.Removed = append(preview.Removed, b.Alias)
		// Metadata is global. Keep records referenced elsewhere or edited by an admin.
		if reserved[strings.ToLower(b.Alias)] {
			continue
		}
		for _, m := range metadata {
			if m.Id == b.MetaID && m.ModelName == b.Alias && m.NameRule == NameRuleExact && m.SyncOfficial == 0 && m.Status == 1 &&
				(m.Remark == nil || *m.Remark == "") && m.Icon == "" && m.Tags == "" && m.VendorID == 0 && m.Endpoints == "" && descriptionHash(m.Description) == b.DescriptionHash {
				obsolete = append(obsolete, m.Id)
			}
		}
	}
	if replace {
		// The preview covers manual routes as well as confirmed bindings.
		for _, name := range models {
			if candidates[name] == "" {
				preview.Removed = append(preview.Removed, name)
			}
		}
		for name := range mapping {
			if candidates[name] == "" {
				preview.Removed = append(preview.Removed, name)
			}
		}
		slices.Sort(preview.Removed)
		preview.Removed = slices.Compact(preview.Removed)
	}
	return mapping, owned, obsolete
}

func (p *ChannelModelSync) write(tx *gorm.DB, ch *Channel, mapping map[string]string, owned map[string]ChannelModelBinding, preview *ModelSyncPreview, obsolete []int, metadata []Model) (bool, error) {
	now := common.GetTimestamp()
	replace := p.MirrorCatalog && ChannelCatalogOverrides(p.plugin.Meta.Key)
	routesChanged := len(preview.Removed) > 0 || len(preview.Repaired) > 0
	changed := routesChanged
	models := ch.GetModels()
	if len(preview.Removed) > 0 {
		removed := make(map[string]bool, len(preview.Removed))
		var retired []string
		for _, alias := range preview.Removed {
			if _, ok := owned[alias]; ok {
				retired = append(retired, alias)
			}
			removed[alias] = true
			delete(mapping, alias)
		}
		models = slices.DeleteFunc(models, func(name string) bool { return removed[name] })
		if len(retired) > 0 {
			result := tx.Where("channel_id = ? AND plugin_key = ? AND alias IN ?", ch.Id, p.plugin.Meta.Key, retired).Delete(&ChannelModelBinding{})
			if result.Error != nil {
				return false, result.Error
			}
			if result.RowsAffected != int64(len(retired)) {
				return false, ErrMetadataSyncConflict
			}
		}
		if len(obsolete) > 0 {
			if err := tx.Delete(&Model{}, obsolete).Error; err != nil {
				return false, err
			}
		}
	}
	existing := make(map[string]Model)
	if replace {
		for _, meta := range metadata {
			if meta.NameRule == NameRuleExact {
				existing[meta.ModelName] = meta
			}
		}
		models = make([]string, 0, len(p.Items))
		mapping = make(map[string]string, len(p.Items))
	}
	for _, item := range p.Items {
		old, bound := owned[item.Alias]
		mapping[item.Alias] = item.UpstreamID
		if replace || !slices.Contains(models, item.Alias) {
			models = append(models, item.Alias)
		}
		routesChanged = routesChanged || !bound
		hash := descriptionHash(item.Description)
		meta, found := existing[item.Alias]
		if !replace && bound {
			// Strict mode has verified the exact metadata row and its hash.
			meta.Id, found = old.MetaID, true
		}
		if !found {
			meta = Model{ModelName: item.Alias, Description: item.Description, CreatedTime: now, UpdatedTime: now, Status: 1}
			if err := tx.Create(&meta).Error; err != nil {
				return false, err
			}
			if err := tx.Model(&meta).Update("sync_official", 0).Error; err != nil {
				return false, err
			}
			changed = true
		} else if replace && (meta.Description != item.Description || meta.SyncOfficial != 0) || !replace && old.DescriptionHash != hash {
			if err := tx.Model(&meta).Updates(map[string]any{"description": item.Description, "sync_official": 0, "updated_time": now}).Error; err != nil {
				return false, err
			}
			changed = true
		}
		binding := ChannelModelBinding{ChannelID: ch.Id, PluginKey: p.plugin.Meta.Key, Alias: item.Alias, UpstreamID: item.UpstreamID, BillingExpr: item.BillingExpr, MetaID: meta.Id, DescriptionHash: hash, UsageHash: usageHash(p.plugin, item.UpstreamID, item.Alias)}
		if item.GenerationOptions != nil {
			raw, err := common.Marshal(item.GenerationOptions)
			if err != nil || len(raw) > 65535 {
				return false, ErrMetadataSyncConflict
			}
			binding.GenerationOptions = string(raw)
		}
		if bound && binding == old {
			continue
		}
		if bound {
			// Select zero values too: a later sync may withdraw the options.
			if err := tx.Model(&old).Select("*").Omit("alias").Updates(binding).Error; err != nil {
				return false, err
			}
		} else if err := tx.Create(&binding).Error; err != nil {
			return false, err
		}
		changed = true
	}
	if replace && strings.Join(models, ",") != ch.Models {
		routesChanged = true
	}
	changed = changed || routesChanged
	if routesChanged {
		ch.Models = strings.Join(models, ",")
		raw, err := common.Marshal(mapping)
		if err != nil || len(raw) > 65535 || len(ch.Models) > 65535 {
			return false, ErrMetadataSyncConflict
		}
		if err := tx.Model(ch).Updates(map[string]any{"models": ch.Models, "model_mapping": string(raw)}).Error; err != nil {
			return false, err
		}
		if err := ch.UpdateAbilities(tx); err != nil {
			return false, err
		}
	}
	if changed {
		for _, topic := range []string{SyncTopicChannels, SyncTopicModels} {
			if err := bumpSyncTopic(tx, topic); err != nil {
				return false, err
			}
		}
	}
	return changed, nil
}

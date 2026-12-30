package model

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
)

// TaskAliasTarget is one mapping-derived alias after cross-channel aggregation.
// Declared is empty when the same plugin resolves the alias to more than one
// declared tail (display-only; pin is disabled).
type TaskAliasTarget struct {
	Alias     string
	Declared  string
	PluginKey string
}

type taskAliasView struct {
	generation        uint64
	expiresAt         time.Time
	byFold            map[string]TaskAliasTarget
	channelModels     map[string]struct{}
	pricingBindings   map[string][]string
	channelPrices     map[string]ChannelModelBinding
	generationOptions map[string]boundGenerationOptions
}

const taskAliasViewTTL = 60 * time.Second

var (
	taskAliasViewPtr   atomic.Pointer[taskAliasView]
	taskAliasRebuildMu sync.Mutex
)

// HasTaskChannelModel is a cheap prefilter, not an ownership check. The
// selected channel must still bind the driver and serve the exact model.
func HasTaskChannelModel(g *jsplugin.RoutingGeneration, name string) bool {
	if g == nil || name == "" {
		return false
	}
	_, ok := loadFreshTaskAliasView(g).channelModels[name]
	return ok
}

// ResolveTaskModelAlias returns the mapping-derived alias target for name
// (exact or ASCII-folded). g is the caller's routing generation: a Number
// mismatch or TTL expiry rebuilds the view against that generation.
func ResolveTaskModelAlias(g *jsplugin.RoutingGeneration, name string) (TaskAliasTarget, bool) {
	if g == nil || name == "" {
		return TaskAliasTarget{}, false
	}
	view := loadFreshTaskAliasView(g)
	if view == nil {
		return TaskAliasTarget{}, false
	}
	target, ok := view.byFold[jsplugin.ASCIIFold(name)]
	return target, ok
}

// ResolveTaskPluginModel matches a client model name against a plugin's
// declared models as the host protocols do: a case variant is served under
// the declared spelling, a channel alias under the alias. declared is the
// model of models the name stands for. A nil g matches exact names only.
func ResolveTaskPluginModel(g *jsplugin.RoutingGeneration, name string, models []string) (served, declared string, ok bool) {
	if slices.Contains(models, name) {
		return name, name, true
	}
	if canonical, found := g.CanonicalModel(name); found {
		if !slices.Contains(models, canonical) {
			return "", "", false
		}
		return canonical, canonical, true
	}
	target, found := ResolveTaskModelAlias(g, name)
	if !found || target.Declared == "" || !slices.Contains(models, target.Declared) {
		return "", "", false
	}
	return target.Alias, target.Declared, true
}

func taskPricingPlugins(generation *jsplugin.RoutingGeneration, name string) []*jsplugin.LoadedPlugin {
	plugins := generation.PluginsByModel(name)
	if generation == nil || name == "" {
		return plugins
	}
	keys := loadFreshTaskAliasView(generation).pricingBindings[name]
	if len(keys) == 0 {
		return plugins
	}
	for _, key := range keys {
		if plugin, ok := generation.Get(key); ok {
			plugins = append(plugins, plugin)
		}
	}
	slices.SortFunc(plugins, func(left, right *jsplugin.LoadedPlugin) int {
		return strings.Compare(left.Meta.Key, right.Meta.Key)
	})
	return plugins
}

func loadFreshTaskAliasView(g *jsplugin.RoutingGeneration) *taskAliasView {
	view := taskAliasViewPtr.Load()
	if taskAliasViewFresh(view, g.Number) {
		return view
	}
	taskAliasRebuildMu.Lock()
	defer taskAliasRebuildMu.Unlock()
	view = taskAliasViewPtr.Load()
	if taskAliasViewFresh(view, g.Number) {
		return view
	}
	rebuilt := buildTaskAliasView(g)
	taskAliasViewPtr.Store(rebuilt)
	return rebuilt
}

func taskAliasViewFresh(view *taskAliasView, generation uint64) bool {
	return view != nil && view.generation == generation && time.Now().Before(view.expiresAt)
}

func rebuildTaskAliasView() {
	taskAliasRebuildMu.Lock()
	defer taskAliasRebuildMu.Unlock()
	taskAliasViewPtr.Store(buildTaskAliasView(jsplugin.DefaultRegistry.Generation()))
}

type taskAliasDraft struct {
	spellings []string
	byPlugin  map[string]map[string]struct{}
}

// HasChannelModelPrice is only for lists already scoped to enabled groups.
func HasChannelModelPrice(name string) bool {
	_, ok := loadFreshTaskAliasView(jsplugin.DefaultRegistry.Generation()).channelPrices[name]
	return ok
}

func buildTaskAliasView(generation *jsplugin.RoutingGeneration) *taskAliasView {
	genNum := uint64(0)
	if generation != nil {
		genNum = generation.Number
	}
	view := &taskAliasView{
		generation:      genNum,
		expiresAt:       time.Now().Add(taskAliasViewTTL),
		byFold:          make(map[string]TaskAliasTarget),
		channelModels:   make(map[string]struct{}),
		pricingBindings: make(map[string][]string),
	}
	if DB == nil {
		return view
	}

	var channels []Channel
	err := DB.Select("id", "type", "models", "model_mapping", "setting").
		Where("status = ?", common.ChannelStatusEnabled).
		Find(&channels).Error
	if err != nil {
		common.SysError(common.LogText("rebuild task alias view: %s", err.Error()))
		return view
	}

	// The catalog is keyed by name, so never publish a single channel's
	// expression for a name that has become shared.
	owners := make(map[string]int)
	routes := make(map[int]*jsplugin.LoadedPlugin)
	mappings := make(map[int]map[string]string)
	exposedModels := make(map[int]map[string]struct{})
	drafts := make(map[string]*taskAliasDraft)
	for i := range channels {
		channel := &channels[i]
		for _, name := range channel.GetModels() {
			if owner, seen := owners[name]; seen && owner != channel.Id {
				owners[name] = 0
			} else {
				owners[name] = channel.Id
			}
		}
		if channel.Type == constant.ChannelTypeTaskPlugin {
			var binding struct {
				Key string `json:"task_plugin_key"`
			}
			if channel.Setting != nil && common.UnmarshalJsonStr(*channel.Setting, &binding) != nil {
				binding.Key = ""
			}
			plugin, active := generation.Get(binding.Key)
			if active && SupportsModelSync(context.Background(), plugin) {
				routes[channel.Id] = plugin
			}
			dynamic := active && plugin.Meta.HasTaskPart() && len(plugin.Meta.Models) == 0 && len(plugin.Meta.Protocols) > 0
			for _, name := range channel.GetModels() {
				view.channelModels[name] = struct{}{}
				if dynamic && name != "" && !slices.Contains(view.pricingBindings[name], binding.Key) {
					view.pricingBindings[name] = append(view.pricingBindings[name], binding.Key)
				}
			}
		}
		mappingJSON := channel.GetModelMapping()
		if mappingJSON == "" || mappingJSON == "{}" {
			continue
		}
		modelMap := make(map[string]string)
		if err := common.UnmarshalJsonStr(mappingJSON, &modelMap); err != nil {
			common.SysError(common.LogText("task alias view: channel %d model_mapping: %s", channel.Id, err.Error()))
			continue
		}
		if routes[channel.Id] != nil {
			mappings[channel.Id] = modelMap
		}
		inModels := make(map[string]struct{})
		for _, modelName := range channel.GetModels() {
			inModels[modelName] = struct{}{}
		}
		if routes[channel.Id] != nil {
			exposedModels[channel.Id] = inModels
		}
		for alias, mapped := range modelMap {
			if mapped == "" {
				continue
			}
			if _, exposed := inModels[alias]; !exposed {
				continue
			}
			if _, declared := generation.CanonicalModel(alias); declared {
				continue
			}
			tail, cyclic := followChannelModelMapping(modelMap, alias)
			if cyclic {
				common.SysError(common.LogText("task alias mapping cycle dropped: channel=%d key=%q", channel.Id, alias))
				continue
			}
			declared, ok := generation.CanonicalModel(tail)
			if !ok {
				continue
			}
			plugin, ok := generation.GetByModel(declared)
			if !ok {
				continue
			}
			fold := jsplugin.ASCIIFold(alias)
			draft := drafts[fold]
			if draft == nil {
				draft = &taskAliasDraft{byPlugin: make(map[string]map[string]struct{})}
				drafts[fold] = draft
			}
			draft.spellings = append(draft.spellings, alias)
			declareds := draft.byPlugin[plugin.Meta.Key]
			if declareds == nil {
				declareds = make(map[string]struct{})
				draft.byPlugin[plugin.Meta.Key] = declareds
			}
			declareds[declared] = struct{}{}
		}
	}

	for _, draft := range drafts {
		alias := draft.spellings[0]
		for _, spelling := range draft.spellings[1:] {
			if spelling < alias {
				alias = spelling
			}
		}
		if len(draft.byPlugin) != 1 {
			pluginKeys := make([]string, 0, len(draft.byPlugin))
			for key := range draft.byPlugin {
				pluginKeys = append(pluginKeys, key)
			}
			common.SysLog(common.LogText("task model alias %q dropped: maps to multiple plugins %v", alias, pluginKeys))
			continue
		}
		var pluginKey, declared string
		for key, declareds := range draft.byPlugin {
			pluginKey = key
			if len(declareds) == 1 {
				for name := range declareds {
					declared = name
				}
			}
		}
		view.byFold[jsplugin.ASCIIFold(alias)] = TaskAliasTarget{
			Alias:     alias,
			Declared:  declared,
			PluginKey: pluginKey,
		}
	}
	if len(routes) > 0 {
		var rows []ChannelModelBinding
		if err := DB.Find(&rows).Error; err != nil {
			common.SysError("cannot load channel model prices")
			return view
		}
		view.channelPrices = make(map[string]ChannelModelBinding)
		view.generationOptions = make(map[string]boundGenerationOptions)
		for _, b := range rows {
			plugin := routes[b.ChannelID]
			mapping := mappings[b.ChannelID]
			if plugin == nil || mapping[b.UpstreamID] != "" || !b.matches(plugin, mapping[b.Alias]) {
				continue
			}
			if owners[b.Alias] == b.ChannelID {
				view.channelPrices[b.Alias] = b
			}
			if _, listed := exposedModels[b.ChannelID][b.Alias]; listed && b.GenerationOptions != "" {
				var options GenerationOptions
				if common.UnmarshalJsonStr(b.GenerationOptions, &options) == nil && options.Valid(nil) {
					view.generationOptions[b.Alias] = boundGenerationOptions{channelID: b.ChannelID, options: &options}
				}
			}
		}
	}
	return view
}

// followChannelModelMapping walks one channel's mapping the same way
// ModelMappedHelper does: visited-set cycle detection, self-map stops at
// the current hop, a non-self cycle is reported to the caller.
func followChannelModelMapping(modelMap map[string]string, start string) (string, bool) {
	current := start
	visited := map[string]bool{current: true}
	for {
		mapped, exists := modelMap[current]
		if !exists || mapped == "" {
			return current, false
		}
		if visited[mapped] {
			if mapped == current {
				return current, false
			}
			return "", true
		}
		visited[mapped] = true
		current = mapped
	}
}

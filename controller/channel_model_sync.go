package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pluginkit"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

func PreviewChannelModelSync(c *gin.Context) { channelModelSync(c, "") }

func ApplyChannelModelSync(c *gin.Context) {
	var input map[string]string
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	if err != nil || common.Unmarshal(body, &input) != nil || len(input) != 1 || len(input["version"]) != 64 {
		common.ApiErrorT(c, "Invalid request")
		return
	}
	channelModelSync(c, input["version"])
}

func channelModelSync(c *gin.Context, version string) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Minute)
	defer cancel()
	plan, err := collectChannelModels(ctx, id)
	if err != nil {
		common.ApiErrorT(c, "Failed to fetch models")
		return
	}
	preview, err := plan.Reconcile(ctx, version)
	if err != nil {
		common.ApiErrorT(c, "Failed to update channel")
		return
	}
	common.ApiSuccess(c, preview)
}

var errModelSync = errors.New("invalid model sync response or channel configuration")

// Take a read-only credential snapshot. The normal multi-key selector advances
// the channel's polling cursor; a preview must not consume that state.
func modelSyncKey(channel *model.Channel) string {
	if !channel.ChannelInfo.IsMultiKey {
		return channel.Key
	}
	for i, key := range channel.GetKeys() {
		if status, ok := channel.ChannelInfo.MultiKeyStatusList[i]; !ok || status == common.ChannelStatusEnabled {
			return key
		}
	}
	return ""
}

func collectChannelModels(ctx context.Context, id int) (*model.ChannelModelSync, error) {
	channel, settings, err := modelSyncChannel(id)
	if err != nil {
		return nil, err
	}
	return collectModelCatalog(ctx, channel, settings)
}

func modelSyncChannel(id int) (*model.Channel, dto.ChannelSettings, error) {
	channel, err := model.GetChannelById(id, true)
	var settings dto.ChannelSettings
	if err != nil || channel.Type != constant.ChannelTypeTaskPlugin || channel.Setting == nil || common.UnmarshalJsonStr(*channel.Setting, &settings) != nil || settings.TaskPluginKey == "" {
		return nil, settings, errModelSync
	}
	return channel, settings, nil
}

func collectModelCatalog(ctx context.Context, channel *model.Channel, settings dto.ChannelSettings) (*model.ChannelModelSync, error) {
	plugin, ok := jsplugin.DefaultRegistry.Generation().Get(settings.TaskPluginKey)
	if !ok || !model.SupportsModelSync(ctx, plugin) {
		return nil, errModelSync
	}
	plan, err := model.NewChannelModelSync(ctx, channel, plugin)
	if err != nil {
		return nil, err
	}
	key := modelSyncKey(channel)
	if strings.TrimSpace(key) == "" {
		return nil, errModelSync
	}
	base := channel.GetBaseURL()
	if base == "" {
		base = plugin.Meta.BaseURL
	}
	fetch := service.PluginFetcher(plugin, base, settings.Proxy, settings)
	// Sequential, bounded reads across BOTH stages. No JS-supplied headers,
	// credentials, methods, absolute URLs or redirects enter this transport.
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	budget := 16 << 20
	seen := make(map[string]bool)
	expectedItems := 0
	read := func(input map[string]any, limit int) ([]map[string]any, error) {
		var stage struct {
			ItemCount *int `json:"item_count"`
			Requests  []struct {
				Path string `json:"path"`
			} `json:"requests"`
		}
		if plugin.Engine.CallInto(ctx, &stage, "modelSync", input) != nil || stage.Requests == nil || len(stage.Requests) > limit {
			return nil, errModelSync
		}
		// Complete catalogs can supply some or all items without detail GETs.
		// Legacy hooks still require exactly one detail request per item.
		if input["stage"] == "details" {
			expectedItems = len(stage.Requests)
			if stage.ItemCount != nil {
				expectedItems = *stage.ItemCount
			}
			if expectedItems < 1 || expectedItems > limit || expectedItems < len(stage.Requests) {
				return nil, errModelSync
			}
		} else if len(stage.Requests) == 0 {
			return nil, errModelSync
		}
		results := make([]map[string]any, 0, len(stage.Requests))
		for _, r := range stage.Requests {
			endpoint, err := pluginkit.ChannelEndpoint(base, r.Path)
			if err != nil || len(r.Path) > 2048 || seen[endpoint] {
				return nil, errModelSync
			}
			seen[endpoint] = true
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-tick.C:
			}
			req := jsplugin.FetchRequest{Hook: "modelSync", URL: endpoint, Method: http.MethodGet, Headers: map[string]string{"Authorization": "Bearer " + key, "Accept": "application/json"}}
			res, err := fetch(ctx, req)
			budget -= len(res.Body)
			var body map[string]any
			if err != nil || res.Status != http.StatusOK || budget < 0 || int64(len(res.Body)) > req.ResponseBodyLimit() || !utf8.Valid(res.Body) || common.Unmarshal(res.Body, &body) != nil || len(body) == 0 || body["error"] != nil {
				return nil, errModelSync
			}
			results = append(results, map[string]any{"status": res.Status, "body": body})
		}
		return results, nil
	}
	lists, err := read(map[string]any{"stage": "list"}, 16)
	if err != nil {
		return nil, err
	}
	details, err := read(map[string]any{"stage": "details", "lists": lists}, 512)
	if err != nil {
		return nil, err
	}
	previous := plan.Previous()
	input := map[string]any{"stage": "compile", "lists": lists, "details": details, "previous": previous}
	var compiled struct {
		MirrorCatalog      bool                  `json:"mirror_catalog"`
		Items              []model.ModelSyncItem `json:"items"`
		AvoidPricedAliases bool                  `json:"avoid_priced_aliases"`
	}
	// Only share collisions on proposed names, never pricing values or the
	// complete site catalog. Recompile locally, without repeating any GETs.
	for attempt := 0; ; attempt++ {
		compiled.MirrorCatalog = false
		compiled.Items = nil
		compiled.AvoidPricedAliases = false
		if plugin.Engine.CallInto(ctx, &compiled, "modelSync", input) != nil || len(compiled.Items) != expectedItems {
			return nil, errModelSync
		}
		if !compiled.AvoidPricedAliases || attempt == 2 || compiled.MirrorCatalog && model.ChannelCatalogOverrides(plugin.Meta.Key) {
			break
		}
		reserved, _ := input["reserved"].([]string)
		before := len(reserved)
		for _, item := range compiled.Items {
			if previous[item.UpstreamID] != "" || !validSyncName(item.Alias) || len(item.Alias) > 512 {
				continue
			}
			if _, _, ok := billing_setting.ResolveTaskBillingExpr(plugin.Meta.Key, item.Alias, ""); ok {
				reserved = append(reserved, item.Alias)
			}
		}
		if len(reserved) == before {
			break
		}
		input["reserved"] = reserved
	}
	names := make(map[string]bool)
	ids := make(map[string]bool)
	for _, item := range compiled.Items {
		name := strings.ToLower(item.Alias)
		if names[name] || ids[item.UpstreamID] || !validSyncName(item.Alias) || !validSyncName(item.UpstreamID) || utf8.RuneCountInString(item.Alias) > 128 || len(item.UpstreamID) > 255 || len(item.Description) > 60000 || len(item.BillingExpr) > 4096 {
			return nil, errModelSync
		}
		for _, value := range []string{item.Alias, item.UpstreamID, item.BillingExpr, item.Description} {
			if strings.TrimSpace(value) == "" || strings.Contains(value, key) || strings.ContainsRune(value, 0) {
				return nil, errModelSync
			}
		}
		schema, _ := plugin.Meta.UsageForModels(item.UpstreamID, item.Alias)
		if !billing_setting.TaskExprCompatible(item.BillingExpr, schema) || billing_setting.SmokeTestTaskExpr(item.BillingExpr, schema) != nil {
			return nil, errModelSync
		}
		names[name], ids[item.UpstreamID] = true, true
	}
	for id := range ids {
		if names[strings.ToLower(id)] {
			return nil, errModelSync
		}
	}
	// Check decoded choices, not escaped JSON. None may identify a private
	// mapping, including another model from this catalog.
	publicChoice := func(s string) bool { return !ids[s] && !strings.Contains(s, key) }
	for i, item := range compiled.Items {
		if options := item.GenerationOptions; options != nil {
			raw, err := common.Marshal(options)
			if err != nil || len(raw) > 65535 || !options.Valid(publicChoice) {
				compiled.Items[i].GenerationOptions = nil
			}
		}
	}
	plan.MirrorCatalog = compiled.MirrorCatalog
	plan.Items = compiled.Items
	return plan, nil
}

func validSyncName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && !strings.ContainsAny(name, ",|*@") && !strings.Contains(name, "::") && strings.IndexFunc(name, unicode.IsControl) < 0
}

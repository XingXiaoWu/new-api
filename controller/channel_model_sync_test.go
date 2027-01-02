package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const syncProbe = `
export function modelSync(ctx) {
 if (ctx.stage === 'list') return {requests:[{path:'/list'}]};
 if (ctx.stage === 'details') return {requests:ctx.lists[0].body.ids.map(id=>({path:'/detail/'+id}))};
 if (!ctx.previous || ctx.previous.manualID || ctx.previous.a && ctx.previous.a !== 'probe-a') throw Error('unexpected history');
 return {items:ctx.details.map((r,i)=> {
  if(r.status!==200 || r.body.id!==ctx.lists[0].body.ids[i]) throw Error('order');
  const id=r.body.id;
  return {alias:ctx.previous[id] || r.body.alias,upstream_id:id,description:r.body.text,generation_options:r.body.generation_options,billing_expr:'tier("request", u("quote_credits") * 0.12 / 7.3)'};
 })};
}`

func TestChannelModelSync(t *testing.T) {
	originalDB := model.DB
	initModelListColumnNames(t)
	model.DB = originalDB
	withSelfUseModeDisabled(t)
	setupTaskPluginControllerTest(t)
	db := model.DB
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.ChannelModelBinding{}, &model.SystemTask{}))
	source := strings.Replace(taskPluginControllerTestSource("sync-probe", "1.0.0"), `fetchMode:`, `usageSchema:{quote_credits:{type:"number",unit:"credit"}}, fetchMode:`, 1) + syncProbe
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { jsplugin.DefaultRegistry.Unregister("sync-probe"); model.InitChannelCache(); conn.Close() })
	var mode atomic.Value
	mode.Store("")
	const key = "test-sync-private-key"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+key, r.Header.Get("Authorization"))
		assert.Equal(t, "GET", r.Method)
		state := mode.Load().(string)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/list" {
			switch state {
			case "reverse":
				fmt.Fprint(w, `{"ids":["b","a"]}`)
			case "missing":
				fmt.Fprint(w, `{"ids":["a"]}`)
			case "unsafe":
				fmt.Fprint(w, `{"ids":["../other"]}`)
			default:
				fmt.Fprint(w, `{"ids":["a","b"]}`)
			}
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/detail/")
		assert.Contains(t, []string{"a", "b"}, id)
		alias, text := "probe-"+id, "generated"
		if state == "reverse" {
			alias = "changed-" + id
		}
		if state == "update" {
			text = "revised"
		}
		if state == "duplicate" {
			alias = "probe-a"
		}
		if state == "error" && id == "b" {
			http.Error(w, key, 503)
			return
		}
		options := `null`
		if state != "legacy" {
			seconds := 6
			if state == "new-options" {
				seconds = 9
			}
			options = fmt.Sprintf(`{"type":"video","private":%q,"modes":[{"id":"text","resolutions":["720p"],"durations":{"720p":[%d]}}]}`, key, seconds)
		}
		if state == "private-options" {
			// Credentials and another binding's ID must not become public choices.
			value := key
			if id == "b" {
				value = "a"
			}
			options = fmt.Sprintf(`{"type":"image","modes":[{"id":"text","resolutions":[%q]}]}`, value)
		}
		fmt.Fprintf(w, `{"id":%q,"alias":%q,"text":%q,"generation_options":%s}`, id, alias, text, options)
	}))
	defer server.Close()
	setting, mapping := `{"task_plugin_key":"sync-probe"}`, `{"manual":"manualID"}`
	ch := model.Channel{Type: constant.ChannelTypeTaskPlugin, Status: common.ChannelStatusEnabled, Key: key, Name: "probe", Group: "default", Models: "manual", ModelMapping: &mapping, BaseURL: &server.URL, Setting: &setting}
	require.NoError(t, db.Create(&ch).Error)
	ctx := t.Context()
	collect := func() *model.ChannelModelSync {
		t.Helper()
		p, e := collectChannelModels(ctx, ch.Id)
		require.NoError(t, e)
		return p
	}
	preview := func() *model.ModelSyncPreview {
		t.Helper()
		v, e := collect().Reconcile(ctx, "")
		require.NoError(t, e)
		return v
	}
	count := func(table any, n int64) {
		t.Helper()
		var got int64
		require.NoError(t, db.Model(table).Count(&got).Error)
		require.Equal(t, n, got)
	}
	for _, state := range []string{"duplicate", "unsafe", "error"} {
		mode.Store(state)
		_, err = collectChannelModels(ctx, ch.Id)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), key)
	}
	mode.Store("")
	other := model.Channel{Type: constant.ChannelTypeNewAPI, Models: "probe-a", Name: "existing"}
	require.NoError(t, db.Create(&other).Error)
	conflict := preview()
	require.NotEmpty(t, conflict.Conflicts)
	require.NotEmpty(t, conflict.Version)
	require.Equal(t, "probe-a", conflict.Items[0].Alias)
	require.NoError(t, db.Model(&other).Update("models", "unrelated").Error)
	v := preview()
	require.Empty(t, v.Conflicts)
	require.Len(t, v.Version, 64)
	count(&model.ChannelModelBinding{}, 0)
	count(&model.Model{}, 0)
	mode.Store("update")
	_, err = collect().Reconcile(ctx, v.Version)
	require.Error(t, err)
	mode.Store("")
	require.NoError(t, db.Migrator().DropTable(&model.SystemTask{}))
	_, err = collect().Reconcile(ctx, v.Version)
	require.Error(t, err)
	count(&model.Model{}, 0)
	count(&model.ChannelModelBinding{}, 0)
	count(&model.Ability{}, 0)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	_, err = collect().Reconcile(ctx, v.Version)
	require.NoError(t, err)
	require.True(t, model.HasChannelModelPrice("probe-a"))
	require.NoError(t, db.AutoMigrate(&model.ChannelModelBinding{}))
	mode.Store("reverse")
	p := collect()
	require.Equal(t, map[string]string{"a": "probe-a", "b": "probe-b"}, p.Previous())
	repeat, err := p.Reconcile(ctx, "")
	require.NoError(t, err)
	require.Empty(t, repeat.Conflicts)
	require.Equal(t, v.Items, repeat.Items)
	_, err = collect().Reconcile(ctx, repeat.Version)
	require.NoError(t, err)
	count(&model.Model{}, 2)
	count(&model.ChannelModelBinding{}, 2)
	count(&model.Ability{}, 3)
	count(&model.SystemTask{}, 2)
	got, err := model.GetChannelById(ch.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "manual,probe-a,probe-b", got.Models)
	assert.JSONEq(t, `{"manual":"manualID","probe-a":"a","probe-b":"b"}`, got.GetModelMapping())
	expr, err := model.ResolveChannelModelExpr(ctx, ch.Id, plugin, "probe-a", "a")
	require.NoError(t, err)
	require.Equal(t, v.Items[0].BillingExpr, expr)
	cost, _, err := billingexpr.RunExprWithRequest(expr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: map[string]any{"quote_credits": 52}})
	require.NoError(t, err)
	assert.InDelta(t, 6.24/7.3, cost, 1e-10)
	_, _, global := billing_setting.ResolveTaskBillingExpr(plugin.Meta.Key, "probe-a", "a")
	require.False(t, global)
	otherPrice, err := model.ResolveChannelModelExpr(ctx, other.Id, plugin, "probe-a", "a")
	require.NoError(t, err)
	require.Empty(t, otherPrice)
	_, err = model.ResolveChannelModelExpr(ctx, ch.Id, plugin, "probe-a", "b")
	require.Error(t, err)

	list := func(t *testing.T, group string, limit map[string]bool) map[string]*model.GenerationOptions {
		t.Helper()
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, group)
		if limit != nil {
			common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
			common.SetContextKey(c, constant.ContextKeyTokenModelLimit, limit)
		}
		ListModels(c, constant.ChannelTypeOpenAI)
		require.Equal(t, http.StatusOK, recorder.Code)
		for _, private := range []string{key, "private", "upstream_id", "billing_expr", "channel_id", "quote_credits", "manualID"} {
			assert.NotContains(t, recorder.Body.String(), private)
		}
		var response struct {
			Data []struct {
				ID      string                   `json:"id"`
				Options *model.GenerationOptions `json:"generation_options"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		result := make(map[string]*model.GenerationOptions)
		for _, item := range response.Data {
			result[item.ID] = item.Options
		}
		assert.NotContains(t, recorder.Body.String(), `"generation_options":null`)
		return result
	}
	limited := list(t, "default", map[string]bool{"probe-a": true, "manual": true})
	require.Len(t, limited, 1) // manual lacks billing; probe-b is outside the token limit.
	require.NotNil(t, limited["probe-a"])
	require.Len(t, limited["probe-a"].Modes, 1)
	require.Equal(t, []int{6}, limited["probe-a"].Modes[0].Durations["720p"])
	// Only options changed: stale confirmations fail, previews don't publish,
	// and a later catalog without options clears the already warm cache.
	before := preview()
	mode.Store("new-options")
	refresh := preview()
	require.NotEqual(t, before.Version, refresh.Version)
	_, err = collect().Reconcile(ctx, before.Version)
	require.Error(t, err)
	require.Equal(t, limited["probe-a"], list(t, "default", nil)["probe-a"])
	_, err = collect().Reconcile(ctx, refresh.Version)
	require.NoError(t, err)
	updated := list(t, "default", nil)["probe-a"]
	require.NotNil(t, updated)
	require.Len(t, updated.Modes, 1)
	require.Equal(t, []int{9}, updated.Modes[0].Durations["720p"])
	mode.Store("private-options")
	for _, item := range preview().Items {
		require.Nil(t, item.GenerationOptions)
	}
	mode.Store("legacy")
	_, err = collect().Reconcile(ctx, preview().Version)
	require.NoError(t, err)
	require.Equal(t, map[string]*model.GenerationOptions{"probe-a": nil, "probe-b": nil}, list(t, "default", nil))
	mode.Store("")
	_, err = collect().Reconcile(ctx, preview().Version)
	require.NoError(t, err)
	t.Run("same alias in other groups and fallback routes", func(t *testing.T) {
		withSelfUseModeEnabled(t)
		other.Models, other.Group, other.Status = "probe-a", "vip", common.ChannelStatusEnabled
		require.NoError(t, db.Save(&other).Error)
		require.NoError(t, other.UpdateAbilities(nil))
		model.InitChannelCache()
		require.Equal(t, limited["probe-a"], list(t, "default", nil)["probe-a"])
		require.Equal(t, map[string]*model.GenerationOptions{"probe-a": nil}, list(t, "vip", nil))
		require.Nil(t, model.ModelGenerationOptions([]string{"probe-a"}, []string{"default", "vip"})["probe-a"])
		other.Group = "default"
		require.NoError(t, db.Save(&other).Error)
		require.NoError(t, other.UpdateAbilities(nil))
		model.InitChannelCache()
		shared := list(t, "default", nil)
		require.Contains(t, shared, "probe-a")
		require.Nil(t, shared["probe-a"])
		require.NotNil(t, shared["probe-b"])
		require.NoError(t, db.Where("channel_id = ?", other.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, db.Model(&other).Update("models", "unrelated").Error)
		model.InitChannelCache()
	})
	mode.Store("missing")
	require.NotEmpty(t, preview().Conflicts)
	mode.Store("update")
	next := preview()
	require.Empty(t, next.Conflicts)
	_, err = collect().Reconcile(ctx, next.Version)
	require.NoError(t, err)
	var meta model.Model
	require.NoError(t, db.Where("model_name = ?", "probe-a").First(&meta).Error)
	assert.Equal(t, "revised", meta.Description)
	assert.Zero(t, meta.SyncOfficial)
	require.NoError(t, db.Model(&meta).Update("description", "manual").Error)
	require.NotEmpty(t, preview().Conflicts)
	count(&model.ChannelModelBinding{}, 2)
	// Restore missing routes even if the metadata and price are unchanged.
	require.NoError(t, db.Model(&meta).Update("description", "revised").Error)
	require.NoError(t, db.Model(&ch).Updates(map[string]any{"models": "manual,probe-b", "model_mapping": `{"manual":"manualID","probe-b":"b"}`}).Error)
	model.InitChannelCache()
	require.NotContains(t, list(t, "default", nil), "probe-a")
	require.Nil(t, model.ModelGenerationOptions([]string{"probe-a"}, []string{"default"})["probe-a"])
	mode.Store("missing")
	mirror := func() *model.ChannelModelSync { plan := collect(); plan.MirrorCatalog = true; return plan }
	snapshot, err := mirror().Reconcile(ctx, "")
	require.NoError(t, err)
	require.Empty(t, snapshot.Conflicts)
	require.Equal(t, []string{"probe-b"}, snapshot.Removed)
	require.Equal(t, []string{"probe-a"}, snapshot.Repaired)
	count(&model.ChannelModelBinding{}, 2)
	_, err = collect().Reconcile(ctx, snapshot.Version)
	require.Error(t, err)
	require.NoError(t, db.Model(&ch).Update("model_mapping", `{"manual":"manualID","probe-b":"manualID"}`).Error)
	blocked, err := mirror().Reconcile(ctx, "")
	require.NoError(t, err)
	require.NotEmpty(t, blocked.Conflicts)
	_, err = mirror().Reconcile(ctx, blocked.Version)
	require.Error(t, err)
	require.NoError(t, db.Model(&ch).Update("model_mapping", `{"manual":"manualID","probe-b":"b"}`).Error)
	_, err = mirror().Reconcile(ctx, snapshot.Version)
	require.NoError(t, err)
	got, err = model.GetChannelById(ch.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "manual,probe-a", got.Models)
	assert.JSONEq(t, `{"manual":"manualID","probe-a":"a"}`, got.GetModelMapping())
	count(&model.ChannelModelBinding{}, 1)
	count(&model.Ability{}, 2)
	count(&model.Model{}, 1)
	require.Equal(t, limited, list(t, "default", nil))
	again, err := mirror().Reconcile(ctx, "")
	require.NoError(t, err)
	require.Empty(t, again.Removed)
	require.Empty(t, again.Repaired)
	require.Empty(t, again.Conflicts)

}

func TestChannelModelSyncXiaolongbaoReplacement(t *testing.T) {
	setupTaskPluginControllerTest(t)
	db := model.DB
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { model.InitChannelCache(); conn.Close() })
	var version string
	require.NoError(t, db.Raw("SELECT sqlite_version()").Scan(&version).Error)
	t.Log("SQLite", version)
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.ChannelModelBinding{}, &model.SystemTask{}))
	const pluginKey = "xiaolongbao"
	source := strings.Replace(taskPluginControllerTestSource(pluginKey, "1.8.4"), `fetchMode:`, `usageSchema:{quote_credits:{type:"number",unit:"credit"}}, fetchMode:`, 1) + strings.Replace(syncProbe, "return {items:", "return {mirror_catalog:true,avoid_priced_aliases:true,items:", 1)
	plugin, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { jsplugin.DefaultRegistry.Unregister(pluginKey) })
	previous, err := common.Marshal(billing_setting.GetPluginBillingExprCopy())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.PluginBillingExprOption: string(previous)}))
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.PluginBillingExprOption: `{"xiaolongbao::probe-a":"123"}`}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/list" {
			fmt.Fprint(w, `{"ids":["a"]}`)
			return
		}
		fmt.Fprint(w, `{"id":"a","alias":"probe-a","text":"new description"}`)
	}))
	defer server.Close()
	setting, mapping := `{"task_plugin_key":"xiaolongbao"}`, `{"old":"a","probe-a":"retired","extra":"a"}`
	ch := model.Channel{Type: constant.ChannelTypeTaskPlugin, Status: common.ChannelStatusEnabled, Key: "test-sync-private-key", Name: "sync-replace", Group: "default", Models: "old,probe-a,extra", ModelMapping: &mapping, BaseURL: &server.URL, Setting: &setting}
	require.NoError(t, db.Create(&ch).Error)
	meta := model.Model{ModelName: "probe-a", Description: "legacy", Icon: "user-icon", Status: 1}
	require.NoError(t, db.Create(&meta).Error)
	ctx := t.Context()
	reconcile := func(token string) *model.ModelSyncPreview {
		t.Helper()
		p, err := collectChannelModels(ctx, ch.Id)
		require.NoError(t, err)
		v, err := p.Reconcile(ctx, token)
		require.NoError(t, err)
		return v
	}
	preview := reconcile("")
	require.Empty(t, preview.Conflicts)
	require.Equal(t, []string{"extra", "old"}, preview.Removed)
	require.Equal(t, []string{"probe-a"}, preview.Repaired)
	before, err := model.GetChannelById(ch.Id, true)
	require.NoError(t, err)
	require.Equal(t, "old,probe-a,extra", before.Models)
	reconcile(preview.Version)
	got, err := model.GetChannelById(ch.Id, true)
	require.NoError(t, err)
	require.Equal(t, "probe-a", got.Models)
	require.JSONEq(t, `{"probe-a":"a"}`, got.GetModelMapping())
	var after model.Model
	require.NoError(t, db.First(&after, meta.Id).Error)
	require.Equal(t, "new description", after.Description)
	require.Equal(t, "user-icon", after.Icon)
	require.Zero(t, after.SyncOfficial)
	expr, err := model.ResolveChannelModelExpr(ctx, ch.Id, plugin, "probe-a", "a")
	require.NoError(t, err)
	require.Equal(t, preview.Items[0].BillingExpr, expr)
	saved, ok := billing_setting.GetPluginBillingExpr(pluginKey, "probe-a")
	require.True(t, ok)
	require.Equal(t, "123", saved)
	for _, names := range [][]string{nil, {"probe-a"}} {
		snapshot, err := model.GetModelPricingSnapshot(names)
		require.NoError(t, err)
		var variants []model.ModelPricingPluginVariant
		for _, entry := range snapshot.Entries {
			if entry.ModelName == "probe-a" {
				variants = entry.PluginVariants
			}
		}
		require.Len(t, variants, 1)
		assert.Equal(t, pluginKey, variants[0].PluginKey)
		assert.Equal(t, ch.Id, variants[0].SyncedChannelID)
		assert.Equal(t, expr, variants[0].Effective)
		assert.True(t, variants[0].Compatible)
		assert.NotContains(t, snapshot.Options[billing_setting.PluginBillingExprOption], expr)
	}
	require.NoError(t, db.Model(&ch).Update("model_mapping", `{"probe-a":"wrong"}`).Error)
	model.InitChannelCache()
	invalid, err := model.GetModelPricingSnapshot([]string{"probe-a"})
	require.NoError(t, err)
	require.Len(t, invalid.Entries, 1)
	for _, variant := range invalid.Entries[0].PluginVariants {
		assert.Zero(t, variant.SyncedChannelID)
		assert.NotEqual(t, expr, variant.Effective)
	}
	repair := reconcile("")
	require.Empty(t, repair.Conflicts)
	require.Equal(t, []string{"probe-a"}, repair.Repaired)
	reconcile(repair.Version)
	repeat := reconcile("")
	require.Empty(t, repeat.Conflicts)
	require.Empty(t, repeat.Removed)
	require.Empty(t, repeat.Repaired)
	reconcile(repeat.Version)
	for _, table := range []any{&model.Model{}, &model.ChannelModelBinding{}, &model.Ability{}} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		require.Equal(t, int64(1), count)
	}
	other := model.Channel{Type: constant.ChannelTypeNewAPI, Models: "probe-a", Name: "unrelated"}
	require.NoError(t, db.Create(&other).Error)
	require.NotEmpty(t, reconcile("").Conflicts)
}

func TestChannelModelSyncSchedule(t *testing.T) {
	setupTaskPluginControllerTest(t)
	db := model.DB
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { model.InitChannelCache(); conn.Close() })
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.ChannelModelBinding{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	const key = "scheduled-probe"
	source := strings.Replace(taskPluginControllerTestSource(key, "1.0.0"), `fetchMode:`, `usageSchema:{quote_credits:{type:"number",unit:"credit"}}, fetchMode:`, 1) + syncProbe
	_, err = jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { jsplugin.DefaultRegistry.Unregister(key) })
	var empty atomic.Bool
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/list" {
			calls.Add(1)
			if empty.Load() {
				fmt.Fprint(w, `{"ids":[]}`)
				return
			}
			fmt.Fprint(w, `{"ids":["a"]}`)
			return
		}
		fmt.Fprint(w, `{"id":"a","alias":"probe-a","text":"scheduled model"}`)
	}))
	defer server.Close()
	setting := `{"task_plugin_key":"scheduled-probe"}`
	ch := model.Channel{Type: constant.ChannelTypeTaskPlugin, Status: common.ChannelStatusEnabled, CreatedTime: 123, Key: "scheduled-test-secret", Name: "scheduled", Group: "default", BaseURL: &server.URL, Setting: &setting}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, db.AutoMigrate(&model.ChannelModelSyncSchedule{}))
	ctx := t.Context()
	request := func(body string, success bool) model.ChannelModelSyncSchedule {
		t.Helper()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(ch.Id)}}
		if body == "" {
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			GetChannelModelSyncSchedule(c)
		} else {
			c.Request = httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body))
			SetChannelModelSyncSchedule(c)
		}
		var res struct {
			Success bool                           `json:"success"`
			Data    model.ChannelModelSyncSchedule `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &res))
		require.Equal(t, success, res.Success, rec.Body.String())
		require.NotContains(t, rec.Body.String(), ch.Key)
		return res.Data
	}
	require.Equal(t, model.ChannelModelSyncSchedule{IntervalMinutes: 60}, request("", true))
	for _, bad := range []string{`{"interval_minutes":1}`, `{"enabled":true,"interval_minutes":0}`, `{"enabled":true,"interval_minutes":1.5}`, `{"enabled":true,"interval_minutes":525601}`} {
		request(bad, false)
	}
	const enable = `{"enabled":true,"interval_minutes":9}`
	const disable = `{"enabled":false,"interval_minutes":9}`
	request(enable, true)
	require.NoError(t, db.AutoMigrate(&model.ChannelModelSyncSchedule{}))
	require.True(t, db.Migrator().HasIndex(&model.ChannelModelSyncSchedule{}, "NextRunAt"))
	require.Equal(t, model.ChannelModelSyncSchedule{Enabled: true, IntervalMinutes: 9}, request("", true))
	handler := channelModelSyncHandler{}
	require.False(t, handler.Enabled())
	require.Zero(t, calls.Load())
	due := func() model.ChannelModelSyncSchedule {
		t.Helper()
		require.NoError(t, db.Model(&model.ChannelModelSyncSchedule{}).Where("channel_id = ?", ch.Id).Update("next_run_at", 1).Error)
		rows, err := model.DueChannelModelSyncs(ctx, 10)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}
	stale := due()
	require.NoError(t, db.Model(&ch).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.False(t, handler.Enabled())
	require.NoError(t, db.Model(&ch).Update("status", common.ChannelStatusEnabled).Error)
	require.True(t, handler.Enabled())
	task, err := model.CreateSystemTask(handler.Type(), nil, nil)
	require.NoError(t, err)
	task, ok, err := model.ClaimSystemTask(task.ID, handler.Type(), "test", common.GetTimestamp()+120)
	require.NoError(t, err)
	require.True(t, ok)
	handler.Run(ctx, task, "test")
	task, err = model.GetLatestSystemTask(handler.Type())
	require.NoError(t, err)
	require.Equal(t, model.SystemTaskStatusSucceeded, task.Status, task.Result)
	require.False(t, handler.Enabled())
	require.NoError(t, runScheduledModelSync(ctx, stale))
	require.Equal(t, int32(1), calls.Load())
	got, err := model.GetChannelById(ch.Id, true)
	require.NoError(t, err)
	require.Equal(t, "probe-a", got.Models)
	empty.Store(true)
	require.Error(t, runScheduledModelSync(ctx, due()))
	require.False(t, handler.Enabled())
	got, err = model.GetChannelById(ch.Id, true)
	require.NoError(t, err)
	require.Equal(t, "probe-a", got.Models)
	empty.Store(false)
	claimed := due()
	ok, err = claimed.Claim(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	plan, err := collectChannelModels(ctx, ch.Id)
	require.NoError(t, err)
	request(disable, true)
	require.ErrorIs(t, plan.ApplyScheduled(ctx, claimed), model.ErrMetadataSyncConflict)
	require.False(t, handler.Enabled())
	require.Equal(t, model.ChannelModelSyncSchedule{IntervalMinutes: 9}, request("", true))
}

func TestChannelModelSyncLegacyBindingMigration(t *testing.T) {
	setupTaskPluginControllerTest(t)
	db := model.DB
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	type legacyBinding struct {
		Alias           string `gorm:"size:128;primaryKey"`
		ChannelID       int    `gorm:"not null;index"`
		PluginKey       string `gorm:"size:128;not null"`
		UpstreamID      string `gorm:"size:255;not null"`
		BillingExpr     string `gorm:"type:text;not null"`
		MetaID          int    `gorm:"not null"`
		UsageHash       string `gorm:"size:64;not null"`
		DescriptionHash string `gorm:"size:64;not null"`
	}
	const table = "channel_model_bindings"
	require.NoError(t, db.Table(table).AutoMigrate(&legacyBinding{}))
	old := legacyBinding{"public", 7, "probe", "private", "expr", 9, "usage", "description"}
	require.NoError(t, db.Table(table).Create(&old).Error)
	for range 2 {
		require.NoError(t, db.AutoMigrate(&model.ChannelModelBinding{}))
		var row model.ChannelModelBinding
		require.NoError(t, db.First(&row).Error)
		require.Empty(t, row.GenerationOptions)
		require.Equal(t, old, legacyBinding{row.Alias, row.ChannelID, row.PluginKey, row.UpstreamID, row.BillingExpr, row.MetaID, row.UsageHash, row.DescriptionHash})
		require.True(t, db.Migrator().HasIndex(&row, "ChannelID"))
		require.Error(t, db.Create(&row).Error)
	}
}

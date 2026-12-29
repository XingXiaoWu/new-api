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
  return {alias:ctx.previous[id] || r.body.alias,upstream_id:id,description:r.body.text,billing_expr:'tier("request", u("quote_credits") * 0.12 / 7.3)'};
 })};
}`

func TestChannelModelSync(t *testing.T) {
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
		fmt.Fprintf(w, `{"id":%q,"alias":%q,"text":%q}`, id, alias, text)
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
	again, err := mirror().Reconcile(ctx, "")
	require.NoError(t, err)
	require.Empty(t, again.Removed)
	require.Empty(t, again.Repaired)
	require.Empty(t, again.Conflicts)

}

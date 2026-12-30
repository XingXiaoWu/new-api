package plugins_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel/providerplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	builtinplugins "github.com/QuantumNous/new-api/plugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newXiaolongbaoPlugin(t *testing.T) *jsplugin.LoadedPlugin {
	t.Helper()
	source, err := builtinplugins.Source("xiaolongbao")
	require.NoError(t, err)
	plugin, err := jsplugin.NewRegistry().RegisterFactory(source, jsplugin.Options{Key: "xiaolongbao"})
	require.NoError(t, err)
	return plugin
}

func decodeXiaolongbaoValue(t *testing.T, value any) map[string]any {
	t.Helper()
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, common.Unmarshal(encoded, &decoded))
	return decoded
}

func mockXiaolongbao(_ context.Context, req jsplugin.FetchRequest) (jsplugin.FetchResponse, error) {
	var body string
	switch {
	case strings.Contains(req.URL, "/quote?"):
		body = `{"credits_per_request":10,"bills_reference_seconds":true,"charged":false}`
	case strings.HasSuffix(req.URL, "/balance"):
		body = `{"available_credits":50}`
	default:
		id := req.URL[strings.LastIndex(req.URL, "/")+1:]
		if id == "bd71a54c-f055-4713-ab29-79b5bedffea3" {
			body = `{"id":"` + id + `","type":"image","modes":["text","reference"],"sizes":["1024x1024"],"max_reference_images":2}`
		} else {
			body = `{"id":"` + id + `","type":"video","modes":[{"id":"text","resolutions":["720p"],"durations":{"720p":[5]},"aspect_ratios":["16:9"]},{"id":"reference","assets":{"images":{"formats":["JPG"]},"videos":{"max_seconds":10}},"resolutions":["720p"],"durations":{"720p":[5]},"aspect_ratios":["16:9"]},{"id":"first_last_frame","resolutions":["720p"],"durations":{"720p":[5]},"aspect_ratios":["16:9"]}]}`
		}
	}
	return jsplugin.FetchResponse{Status: 200, Body: []byte(body)}, nil
}

func callXiaolongbao(t *testing.T, plugin *jsplugin.LoadedPlugin, path []string, args ...any) map[string]any {
	t.Helper()
	value, err := plugin.Engine.CallPath(jsplugin.WithFetcher(t.Context(), mockXiaolongbao), path[0], path[1:], args...)
	require.NoError(t, err)
	return decodeXiaolongbaoValue(t, value)
}

func TestXiaolongbaoManifestAndProtocolIsolation(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	assert.Equal(t, "xiaolongbao", plugin.Meta.Key)
	assert.Empty(t, plugin.Meta.Models)
	assert.Empty(t, plugin.Meta.ChannelConfig)
	_, lists := plugin.Meta.ModelListRoute()
	require.True(t, lists)
	assert.Equal(t, "https://api.xiaolongbao.ltd/developer", plugin.Meta.BaseURL)
	assert.Equal(t, []string{"openai_image", "openai_video"}, []string{plugin.Meta.Protocols[0].Name, plugin.Meta.Protocols[1].Name})
}

func TestXiaolongbaoFetchModels(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, RequestURLPath: dto.AdvancedCustomModelListPath, ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType: constant.ChannelTypeTaskPlugin, ChannelBaseUrl: plugin.Meta.BaseURL, ApiKey: "key",
		ChannelOtherSettings: dto.ChannelOtherSettings{AdvancedCustom: plugin.Meta.ChannelRelayConfig(nil, nil)},
	}}
	for _, tc := range []struct {
		name, video string
		status      int
		fail        bool
	}{
		{"merge and deduplicate", `{"data":[{"id":"real-video-id","name":"Muse 视频"},{"id":"real-image-id"},{"id":"no-name"},{"id":"v2","name":"Muse 视频"}]}`, 200, false},
		{"empty video list", `{"data":[]}`, 200, false},
		{"upstream failure", `{"error":"unavailable"}`, 503, true},
		{"malformed page", `{"models":[]}`, 200, true},
		{"missing id", `{"data":[{}]}`, 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen []string
			body, err := providerplugin.FetchModelList(t.Context(), plugin, info, providerplugin.ManagementClient{
				Override: func(http.Header, string) error { return nil },
				Send: func(r *http.Request) (*http.Response, error) {
					seen = append(seen, r.Method+" "+r.URL.String())
					assert.Equal(t, "Bearer key", r.Header.Get("Authorization"))
					raw, status := `{"data":[{"id":"real-image-id","name":" 画图模型 "}]}`, 200
					if len(seen) > 1 {
						raw, status = tc.video, tc.status
					}
					return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(raw))}, nil
				},
			})
			assert.Equal(t, []string{"GET https://api.xiaolongbao.ltd/developer/v1/models?type=image", "GET https://api.xiaolongbao.ltd/developer/v1/models?type=video"}, seen)
			if tc.fail {
				require.Error(t, err)
				assert.Empty(t, body)
				return
			}
			require.NoError(t, err)
			if tc.name == "empty video list" {
				assert.JSONEq(t, `{"object":"list","data":[{"object":"model","id":"real-image-id"}]}`, string(body))
				return
			}
			assert.JSONEq(t, `{"object":"list","data":[{"object":"model","id":"real-image-id"},{"object":"model","id":"real-video-id"},{"object":"model","id":"no-name"},{"object":"model","id":"v2"}]}`, string(body))
		})
	}

	t.Run("typed catalog returns original IDs for channel mapping", func(t *testing.T) {
		const video = `{"data":[
  {"id":"v","type":"video","name":"Muse,极速","group":{"id":"series-id","name":"Muse","variant_name":"快速方案"},"modes":[{"id":"first_last_frame"}]},
  {"id":"v2","type":"video","name":"快速方案","group":null,"modes":["text"]},
  {"id":"i","type":"image","name":"不应出现"}
 ]}`
		body, err := providerplugin.FetchModelList(t.Context(), plugin, info, providerplugin.ManagementClient{
			Override: func(http.Header, string) error { return nil },
			Send: func(r *http.Request) (*http.Response, error) {
				raw := video
				if r.URL.Query().Get("type") == "image" {
					raw = `{"data":[{"id":"v","type":"video","name":"错误名称"},{"id":"image-id","type":"image","group":{"name":"Sketch"}}]}`
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(raw))}, nil
			},
		})
		require.NoError(t, err)
		assert.JSONEq(t, `{"object":"list","data":[
            {"object":"model","id":"image-id","metadata":{"group_name":"Sketch"}},
            {"object":"model","id":"v","metadata":{"group_id":"series-id","group_name":"Muse","variant_name":"快速方案"}},
            {"object":"model","id":"v2"}
        ]}`, string(body))
		ctx := jsplugin.WithFetcher(t.Context(), func(_ context.Context, req jsplugin.FetchRequest) (jsplugin.FetchResponse, error) {
			if !strings.Contains(req.URL, "/models?type=video") {
				return mockXiaolongbao(t.Context(), req)
			}
			return jsplugin.FetchResponse{Status: http.StatusOK, Body: []byte(video)}, nil
		})
		for _, tc := range []struct{ model, mode, wantID, wantErr string }{
			{"v", "first_last_frame", "v", ""},
			{"v2", "text", "v2", ""},
			{"v", "text", "", "模型不支持当前 mode"},
			{"快速方案", "text", "", "同名模型"},
			{"Muse / 快速方案（Muse，极速）", "first_last_frame", "v", ""},
			{"Muse，极速 [v]", "first_last_frame", "v", ""},
		} {
			req := map[string]any{"prompt": "cat", "mode": tc.mode}
			if tc.mode == "first_last_frame" {
				req["asset_ids"] = []string{"first", "last"}
			}
			decoded := callXiaolongbao(t, plugin, []string{"protocols", "openai_video", "decodeRequest"}, map[string]any{
				"model": "my-alias", "body": map[string]any{"kind": "json", "value": req},
			})
			value, err := plugin.Engine.Call(ctx, "buildSubmitRequest", map[string]any{
				"baseUrl": plugin.Meta.BaseURL, "apiKey": "key", "model": "my-alias", "upstreamModel": tc.model,
				"action": decoded["action"], "requestBody": decoded["requestBody"],
			})
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				continue
			}
			require.NoError(t, err)
			got := decodeXiaolongbaoValue(t, value)
			assert.Equal(t, tc.wantID, got["rewriteModel"])
			payload := got["body"].(map[string]any)
			assert.Equal(t, tc.wantID, payload["model"])
			assert.Equal(t, tc.mode, payload["mode"])
		}
	})

	t.Run("invalid key stops before the second page", func(t *testing.T) {
		attempts := 0
		body, err := providerplugin.FetchModelList(t.Context(), plugin, info, providerplugin.ManagementClient{
			Override: func(http.Header, string) error { return nil },
			Send: func(r *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"X-Request-Id": []string{"req-401"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"INVALID_API_KEY","message":"do not echo"}}`)),
				}, nil
			},
		})
		assert.Equal(t, 1, attempts)
		assert.Empty(t, body)
		require.ErrorContains(t, err, "HTTP 401")
		assert.NotContains(t, err.Error(), "INVALID_API_KEY")
		assert.NotContains(t, err.Error(), plugin.Meta.BaseURL)
		assert.NotContains(t, err.Error(), "req-401")
		assert.NotContains(t, err.Error(), "do not echo")
	})
}

func TestXiaolongbaoResolveModel(t *testing.T) {
	const imageID = "bd71a54c-f055-4713-ab29-79b5bedffea3"
	const videoID = "07808a0f-c8ad-4e2e-8423-d7add3a9db2f"
	const image = `{"data":[{"id":"` + imageID + `","name":"画图模型"}]}`
	const video = `{"data":[{"id":"` + videoID + `","name":"Muse 视频","group":{"variant_name":"快速方案"}}]}`
	const duplicate = `{"data":[{"id":"` + videoID + `","name":"Muse 视频"},{"id":"other","name":"Muse 视频"}]}`
	for _, tc := range []struct {
		model, kind, page string
		status            int
		wantID, wantError string
	}{
		{"画图模型", "image", image, 200, imageID, ""},
		{"Muse 视频", "video", video, 200, videoID, ""},
		{"快速方案", "video", video, 200, videoID, ""},
		{"Muse 视频 [" + videoID + "]", "video", duplicate, 200, videoID, ""},
		{"Muse 视频", "video", duplicate, 200, "", "同名模型"},
		{"旧名称 [" + videoID + "]", "video", video, 200, "", "找不到对应的"},
		{"误返视频", "image", `{"data":[{"id":"v","type":"video","name":"误返视频"}]}`, 200, "", "没有可用的 image 模型"},
		{"画图模型", "image", `{"code":"INVALID_API_KEY"}`, 401, "", "HTTP 401"},
		{"未知", "image", image, 200, "", "找不到对应的"},
		{"画图模型", "image", `{"error":"unavailable"}`, 503, "", "HTTP 503"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			plugin := newXiaolongbaoPlugin(t)
			var requests []jsplugin.FetchRequest
			ctx := jsplugin.WithFetcher(t.Context(), func(_ context.Context, req jsplugin.FetchRequest) (jsplugin.FetchResponse, error) {
				requests = append(requests, req)
				if len(requests) > 1 {
					return mockXiaolongbao(t.Context(), req)
				}
				return jsplugin.FetchResponse{Status: tc.status, Body: []byte(tc.page)}, nil
			})
			value, err := plugin.Engine.Call(ctx, "buildSubmitRequest", map[string]any{
				"baseUrl": plugin.Meta.BaseURL, "apiKey": "key", "model": tc.model, "action": "text_to_" + tc.kind,
				"requestBody": map[string]any{"prompt": "cat"},
			})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				assert.ErrorContains(t, err, "模型列表")
				assert.NotContains(t, err.Error(), plugin.Meta.BaseURL)
			} else {
				require.NoError(t, err)
				got := decodeXiaolongbaoValue(t, value)
				assert.Equal(t, tc.wantID, got["rewriteModel"])
				assert.Equal(t, tc.wantID, got["body"].(map[string]any)["model"])
			}
			if tc.wantError == "" {
				require.Len(t, requests, 3)
				assert.Contains(t, requests[2].URL, "/quote?")
			} else {
				require.Len(t, requests, 1)
			}
			assert.Equal(t, "GET", requests[0].Method)
			assert.Equal(t, plugin.Meta.BaseURL+"/v1/models?type="+tc.kind, requests[0].URL)
			assert.Equal(t, "Bearer key", requests[0].Headers["Authorization"])
		})
	}
}

func TestXiaolongbaoPreflight(t *testing.T) {
	const id = "07808a0f-c8ad-4e2e-8423-d7add3a9db2f"
	const timeout = "net/http: TLS handshake timeout"
	for _, tc := range []struct {
		name, model string
		fail        map[int]string
		calls       int
		want        []string
	}{
		{"retry detail once", id, map[int]string{1: timeout}, 3, nil},
		{"persistent TLS failure", id, map[int]string{1: timeout, 2: timeout}, 2, []string{"模型详情", "TLS 握手超时", "已重试 1 次", "渠道代理"}},
		{"shared retry", id, map[int]string{1: timeout, 3: timeout}, 3, []string{"模型报价", "重试次数已用完"}},
		{"quote retry", id, map[int]string{2: "connection reset by peer"}, 3, nil},
		{"alias reserves no retry", "alias", map[int]string{1: timeout}, 1, []string{"模型列表", "未重试", "UUID"}},
		{"spent time budget", id, map[int]string{2: "utils.fetch to private.invalid ran past the 30s of requests per hook call"}, 2, []string{"模型报价", "累计超时"}},
		{"DNS failure", id, map[int]string{2: "lookup private.invalid: no such host"}, 2, []string{"模型报价", "DNS"}},
		{"invalid response", id, map[int]string{2: "html"}, 2, []string{"模型报价", "JSON"}},
		{"rate limited", id, map[int]string{2: "429"}, 2, []string{"模型报价", "HTTP 429", "限流"}},
		{"certificate failure", id, map[int]string{1: "x509: certificate has expired"}, 1, []string{"模型详情", "证书"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plugin := newXiaolongbaoPlugin(t)
			var calls []string
			ctx := jsplugin.WithFetcher(t.Context(), func(ctx context.Context, req jsplugin.FetchRequest) (jsplugin.FetchResponse, error) {
				assert.Equal(t, http.MethodGet, req.Method)
				calls = append(calls, req.URL)
				switch failure := tc.fail[len(calls)]; failure {
				case "":
					return mockXiaolongbao(ctx, req)
				case "429":
					return jsplugin.FetchResponse{Status: 429, Body: []byte(`{"error":"private.invalid"}`)}, nil
				case "html":
					return jsplugin.FetchResponse{Status: 200, Body: []byte(`<html>private.invalid</html>`)}, nil
				default:
					return jsplugin.FetchResponse{}, errors.New(failure)
				}
			})
			value, err := plugin.Engine.Call(ctx, "buildSubmitRequest", map[string]any{
				"baseUrl": "https://private.invalid", "apiKey": "secret-value", "model": tc.model, "action": "text_to_video", "requestBody": map[string]any{"prompt": "cat"},
			})
			require.Len(t, calls, tc.calls)
			if tc.want == nil {
				require.NoError(t, err)
				built := decodeXiaolongbaoValue(t, value)
				assert.Equal(t, "https://private.invalid/v1/videos", built["url"])
				assert.Equal(t, "POST", built["method"])
				assert.Equal(t, 10.0, built["usageData"].(map[string]any)["quote_credits"])
				for i := range tc.fail {
					assert.Equal(t, calls[i-1], calls[i])
				}
				return
			}
			require.ErrorContains(t, err, "未提交")
			for _, part := range tc.want {
				assert.ErrorContains(t, err, part)
			}
			assert.NotContains(t, err.Error(), "private.invalid")
			assert.NotContains(t, err.Error(), "secret-value")
		})
	}
}

func TestXiaolongbaoBuildSubmitRequest(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	base := map[string]any{
		"baseUrl":      "https://api.xiaolongbao.ltd/developer",
		"apiKey":       "key",
		"publicTaskId": "task-public",
	}

	t.Run("image preserves size and uses mapped model", func(t *testing.T) {
		ctx := map[string]any{}
		for key, value := range base {
			ctx[key] = value
		}
		ctx["model"] = "my-image-alias"
		ctx["upstreamModel"] = "bd71a54c-f055-4713-ab29-79b5bedffea3"
		ctx["action"] = "text_to_image"
		ctx["requestBody"] = map[string]any{"prompt": "a cat", "size": "1024x1024"}
		got := callXiaolongbao(t, plugin, []string{"buildSubmitRequest"}, ctx)
		assert.Equal(t, "https://api.xiaolongbao.ltd/developer/v1/images", got["url"])
		assert.Equal(t, "POST", got["method"])
		assert.Equal(t, "bd71a54c-f055-4713-ab29-79b5bedffea3", got["rewriteModel"])
		body := got["body"].(map[string]any)
		assert.Equal(t, "1024x1024", body["size"])
		assert.Equal(t, "bd71a54c-f055-4713-ab29-79b5bedffea3", body["model"])
		assert.Equal(t, "Bearer key", got["headers"].(map[string]any)["Authorization"])
		assert.NotEmpty(t, got["headers"].(map[string]any)["Idempotency-Key"])
	})

	t.Run("video rejects size", func(t *testing.T) {
		ctx := map[string]any{}
		for key, value := range base {
			ctx[key] = value
		}
		ctx["model"] = "07808a0f-c8ad-4e2e-8423-d7add3a9db2f"
		ctx["upstreamModel"] = "07808a0f-c8ad-4e2e-8423-d7add3a9db2f"
		ctx["action"] = "text_to_video"
		ctx["requestBody"] = map[string]any{"prompt": "a cat", "size": "1280x720"}
		_, err := plugin.Engine.Call(t.Context(), "buildSubmitRequest", ctx)
		require.ErrorContains(t, err, "size is not supported for video")
	})

	t.Run("asset ids infer reference mode", func(t *testing.T) {
		ctx := map[string]any{}
		for key, value := range base {
			ctx[key] = value
		}
		ctx["model"] = "07808a0f-c8ad-4e2e-8423-d7add3a9db2f"
		ctx["upstreamModel"] = "07808a0f-c8ad-4e2e-8423-d7add3a9db2f"
		ctx["action"] = "reference_to_video"
		ctx["requestBody"] = map[string]any{"prompt": "animate this", "asset_ids": []any{"asset-1"}}
		got := callXiaolongbao(t, plugin, []string{"buildSubmitRequest"}, ctx)
		body := got["body"].(map[string]any)
		assert.Equal(t, "reference", body["mode"])
		assert.Equal(t, []any{"asset-1"}, body["asset_ids"])
	})
}

func TestXiaolongbaoProtocolDecodingAndUsage(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	image := map[string]any{"model": "real-image-id", "upstreamModel": "real-image-id", "body": map[string]any{"kind": "json", "value": map[string]any{"prompt": "p", "n": 2}}}
	_, err := plugin.Engine.CallPath(t.Context(), "protocols", []string{"openai_image", "decodeRequest"}, image)
	require.ErrorContains(t, err, "n must be 1")

	video := callXiaolongbao(t, plugin, []string{"protocols", "openai_video", "decodeRequest"}, map[string]any{
		"model": "real-video-id", "upstreamModel": "real-video-id",
		"body": map[string]any{"kind": "json", "value": map[string]any{"prompt": "p", "asset_ids": []any{"asset-1"}}},
	})
	assert.Equal(t, "submit", video["kind"])
	assert.Equal(t, "reference_to_video", video["action"])
	assert.Equal(t, "reference", video["requestBody"].(map[string]any)["mode"])

	usage := callXiaolongbao(t, plugin, []string{"extractUsage"}, map[string]any{"action": "text_to_image", "requestBody": map[string]any{"prompt": "p"}})
	assert.Equal(t, float64(1), usage["image_count"])
	complete := callXiaolongbao(t, plugin, []string{"extractUsageOnComplete"}, map[string]any{}, map[string]any{}, map[string]any{
		"images": []any{
			map[string]any{"index": 4, "download_url": "https://cdn/4"},
			map[string]any{"index": 9, "b64_json": "abc"},
		},
	})
	assert.Equal(t, float64(2), complete["image_count"])
}

func TestXiaolongbaoTaskParsingRenderingAndContent(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	for _, tc := range []struct {
		status string
		want   string
	}{
		{"queued", "QUEUED"}, {"completed", "SUCCESS"},
		{"failed", "FAILURE"},
		{"cancelled", "FAILURE"},
	} {
		got := callXiaolongbao(t, plugin, []string{"parseTaskResult"}, map[string]any{}, map[string]any{"status": tc.status, "stage": "preparing_submission"})
		assert.Equal(t, tc.want, got["status"], tc.status)
	}

	image := callXiaolongbao(t, plugin, []string{"protocols", "openai_image", "render"},
		map[string]any{"artifacts": map[string]any{"image-4": map[string]any{"url": "https://gateway/task/image-4"}}},
		map[string]any{"created_at": 10, "data": map[string]any{"images": []any{map[string]any{"index": 4, "url": "https://vendor/image"}}}},
	)
	assert.Equal(t, "https://gateway/task/image-4", image["data"].([]any)[0].(map[string]any)["url"])

	content := callXiaolongbao(t, plugin, []string{"buildContentRequest"}, map[string]any{
		"baseUrl": "https://api.xiaolongbao.ltd/developer", "apiKey": "key", "upstreamTaskId": "upstream-task",
		"artifactKey": "video", "data": map[string]any{"download_url": "https://vendor/video"},
		"clientRequest": map[string]any{"method": "GET"},
	})
	assert.Equal(t, "https://api.xiaolongbao.ltd/developer/v1/videos/upstream-task/content", content["url"])
	assert.Equal(t, "Bearer key", content["headers"].(map[string]any)["Authorization"])
}

func TestXiaolongbaoRejectsInvalidSpecBeforeSubmission(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	const video = "07808a0f-c8ad-4e2e-8423-d7add3a9db2f"
	const image = "bd71a54c-f055-4713-ab29-79b5bedffea3"
	for _, tc := range []struct {
		id, action string
		body       map[string]any
		files      []map[string]any
		want       string
	}{
		{image, "text_to_video", nil, nil, "模型类型或 ID 不匹配"},
		{video, "text_to_video", map[string]any{"mode": "unknown"}, nil, "mode"},
		{video, "text_to_video", map[string]any{"aspect_ratio": "4:3"}, nil, "aspect_ratio"},
		{video, "text_to_video", map[string]any{"resolution": "4k"}, nil, "resolution"},
		{video, "text_to_video", map[string]any{"seconds": 6}, nil, "seconds"},
		{video, "text_to_video", map[string]any{"reference_seconds": 2}, nil, "reference_seconds"},
		{image, "text_to_image", map[string]any{"asset_ids": []string{"1", "2", "3"}}, nil, "Too many"},
		{video, "reference_to_video", map[string]any{"mode": "first_last_frame", "asset_ids": []string{"1"}}, nil, "two images"},
		{video, "reference_to_video", nil, []map[string]any{{"mimeType": "image/png", "size": 32}}, "model asset format"},
		{video, "reference_to_video", map[string]any{"reference_seconds": 11}, []map[string]any{{"mimeType": "video/mp4", "size": 32}}, "reference_seconds"},
		{video, "reference_to_video", nil, []map[string]any{{"mimeType": "application/pdf", "size": 6}}, "format"},
		{video, "reference_to_video", nil, []map[string]any{{"mimeType": "audio/wav", "size": (30 << 20) + 1}}, "file size"},
		{image, "text_to_image", nil, []map[string]any{{"mimeType": "video/mp4", "size": 30}}, "Image assets"},
	} {
		if tc.body == nil {
			tc.body = map[string]any{}
		}
		tc.body["prompt"] = "test"
		_, err := plugin.Engine.Call(jsplugin.WithFetcher(t.Context(), mockXiaolongbao), "buildSubmitRequest", map[string]any{"baseUrl": "https://api.xiaolongbao.ltd/developer", "action": tc.action, "model": tc.id, "requestBody": tc.body, "files": tc.files})
		require.ErrorContains(t, err, tc.want)
	}
}

func TestXiaolongbaoQuoteAndReferenceUsage(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	request := map[string]any{"baseUrl": "https://api.xiaolongbao.ltd/developer", "action": "reference_to_video", "model": "07808a0f-c8ad-4e2e-8423-d7add3a9db2f", "requestBody": map[string]any{"asset_ids": []string{"video"}, "reference_seconds": 3}}
	for _, tc := range []struct{ path, reply, want string }{
		{"/quote?", `{"credits_per_request":null}`, "上游报价无效"},
		{"/quote?", `{"credits_per_request":0}`, "上游报价无效"},
		{"/quote?", `{"credits_per_request":-1}`, "上游报价无效"},
		{"", "", ""},
	} {
		ctx := jsplugin.WithFetcher(t.Context(), func(ctx context.Context, req jsplugin.FetchRequest) (jsplugin.FetchResponse, error) {
			if strings.Contains(req.URL, "/quote?") {
				assert.Contains(t, req.URL, "reference_seconds=3")
			}
			assert.NotContains(t, req.URL, "/balance")
			if tc.path != "" && strings.Contains(req.URL, tc.path) {
				return jsplugin.FetchResponse{Status: 200, Body: []byte(tc.reply)}, nil
			}
			return mockXiaolongbao(ctx, req)
		})
		value, err := plugin.Engine.Call(ctx, "buildSubmitRequest", request)
		if tc.want != "" {
			require.ErrorContains(t, err, tc.want)
			continue
		}
		require.NoError(t, err)
		built := decodeXiaolongbaoValue(t, value)
		assert.NotContains(t, built["body"], "reference_seconds")
		usage := built["usageData"]
		facts := callXiaolongbao(t, plugin, []string{"extractUsage"}, map[string]any{"usagePurpose": "facts", "usageData": usage})
		assert.Equal(t, map[string]any{"seconds": 5.0, "reference_seconds": 3.0, "quote_credits": 10.0}, facts)
		ratios := callXiaolongbao(t, plugin, []string{"extractUsage"}, map[string]any{"usagePurpose": "billing_ratios", "usageData": usage})
		assert.Equal(t, map[string]any{"seconds": 5.0}, ratios)
		actual := callXiaolongbao(t, plugin, []string{"extractUsageOnComplete"}, map[string]any{"state": map[string]any{"usage": usage}}, map[string]any{}, map[string]any{"reference_seconds": 4})
		assert.Equal(t, map[string]any{"reference_seconds": 4.0}, actual)
	}
}

func TestXiaolongbaoFailureAndAuthenticatedArtifacts(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	for _, tc := range []struct {
		failure any
		reason  string
	}{
		{"bad file", "歪比巴卜参考素材无效或已过期，请检查后重新上传。"},
		{map[string]any{"message": "expired asset"}, "歪比巴卜参考素材无效或已过期，请检查后重新上传。"},
		{map[string]any{"code": "INSUFFICIENT_CREDITS", "message": "balance: 456"}, "歪比巴卜服务积分或报价异常，请联系管理员。"},
	} {
		got := callXiaolongbao(t, plugin, []string{"parseTaskResult"}, map[string]any{}, map[string]any{"status": "failed", "error": tc.failure})
		assert.Equal(t, "FAILURE", got["status"])
		assert.Equal(t, tc.reason, got["reason"])
		submitted := callXiaolongbao(t, plugin, []string{"parseSubmitResponse"}, map[string]any{"action": "text_to_video"}, map[string]any{"body": map[string]any{"id": "original", "status": "failed", "stage": "requires_review", "error": tc.failure}})
		assert.Equal(t, "original", submitted["taskId"])
		assert.Equal(t, map[string]any{"status": "FAILURE", "reason": tc.reason, "progress": "100%"}, submitted["immediate"])
	}
	for _, tc := range []struct {
		action, key, path string
		data              map[string]any
	}{
		{"text_to_image", "image-2", "/images/original/content/2", map[string]any{"images": []any{map[string]any{"index": 2}}}},
		{"text_to_video", "video", "/videos/original/content", map[string]any{}},
	} {
		ctx := map[string]any{"action": tc.action, "status": "SUCCESS", "data": tc.data}
		artifacts, err := plugin.Engine.Call(t.Context(), "listArtifacts", ctx)
		require.NoError(t, err)
		require.Len(t, artifacts, 1)
		ctx["baseUrl"] = "https://api.xiaolongbao.ltd/developer"
		ctx["artifactKey"] = tc.key
		ctx["upstreamTaskId"] = "original"
		ctx["clientRequest"] = map[string]any{"method": "GET"}
		ctx["apiKey"] = "test-key"
		content := callXiaolongbao(t, plugin, []string{"buildContentRequest"}, ctx)
		assert.Equal(t, "https://api.xiaolongbao.ltd/developer/v1"+tc.path, content["url"])
		assert.Equal(t, "Bearer test-key", content["headers"].(map[string]any)["Authorization"])
	}
}

func TestXiaolongbaoCanvasReferencePreflight(t *testing.T) {
	const alias = "次-sd2.6-满血-1"
	const id = "671e7cca-513f-4cd4-afe3-bec4c8821699"
	const base = "https://example.invalid/developer"
	const detail = `{"id":"` + id + `","type":"video","modes":[{"id":"references","resolutions":["720p"],"durations":{"720p":[4]},"aspect_ratios":["16:9"],
        "assets":{"image":{"min":0,"max":30,"accept":["image/jpeg","image/png","image/webp"]},"video":{"min":0,"max":10,"accept":[],"sourceDurationMin":2,"sourceDurationMax":30,"sourcePlusGenerationDurationMax":25}},
        "capabilities":{"material_min":0,"material_max":50}}]}`
	for _, tc := range []struct {
		name             string
		duration         float64
		claimed, wantErr string
	}{
		{"png", 0, "", ""}, {"mixed", 6.25, "", ""},
		{"mismatch", 6.25, "6", "Invalid reference_seconds"}, {"unknown", -1, "5", "missing measured"},
		{"short", 1.5, "", "Unsupported reference duration"}, {"combined", 21.1, "", "Unsupported reference duration"},
		{"gif", 0, "", "Unsupported model asset format"}, {"frame", 0, "", "不支持当前 mode=reference"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plugin := newXiaolongbaoPlugin(t)
			files := []map[string]any{{"field": "assets", "ref": "image", "mimeType": "image/png", "size": 128}}
			fields := map[string][]string{"model": {alias}, "prompt": {"landscape"}, "mode": {"reference"}, "seconds": {"4"}, "aspect_ratio": {"16:9"}, "resolution": {"720p"}, "asset_count": {"1"}}
			if tc.name == "gif" {
				files[0]["mimeType"] = "image/gif"
			}
			if tc.duration != 0 {
				clip := map[string]any{"field": "assets", "ref": "clip", "mimeType": "video/mp4", "size": 200}
				if tc.duration > 0 {
					clip["durationSeconds"] = tc.duration
				}
				files = append(files, clip)
				fields["asset_count"] = []string{"2"}
			}
			if tc.claimed != "" {
				fields["reference_seconds"] = []string{tc.claimed}
			}
			decoded := callXiaolongbao(t, plugin, []string{"protocols", "openai_video", "decodeRequest"}, map[string]any{
				"model": alias, "body": map[string]any{"kind": "multipart", "files": files, "fields": fields},
			})
			decoded["files"], decoded["upstreamModel"], decoded["publicTaskId"], decoded["baseUrl"] = files, id, "task-001", base
			path := base + "/v1/models/" + id
			quote := path + "/quote?mode=references&resolution=720p&seconds=4"
			if tc.duration != 0 {
				quote += "&reference_seconds=7"
			}
			var calls []string
			ctx := jsplugin.WithFetcher(t.Context(), func(_ context.Context, req jsplugin.FetchRequest) (jsplugin.FetchResponse, error) {
				calls = append(calls, req.URL)
				assert.Equal(t, http.MethodGet, req.Method)
				var response string
				switch req.URL {
				case path:
					response = detail
					if tc.name == "frame" {
						response = strings.Replace(detail, `"references"`, `"first_frame"`, 1)
					}
				case quote:
					response = `{"credits_per_request":52,"bills_reference_seconds":false,"charged":false}`
				default:
					return jsplugin.FetchResponse{}, errors.New("unexpected preflight URL")
				}
				return jsplugin.FetchResponse{Status: 200, Body: []byte(response)}, nil
			})
			value, err := plugin.Engine.Call(ctx, "buildSubmitRequest", decoded)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Equal(t, []string{path}, calls)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []string{path, quote}, calls)
			built := decodeXiaolongbaoValue(t, value)
			assert.Equal(t, base+"/v1/videos", built["url"])
			assert.Equal(t, map[string]any{"prompt": "landscape", "mode": "references", "model": id, "seconds": 4.0, "resolution": "720p", "aspect_ratio": "16:9"}, built["body"])
			assert.Equal(t, map[string]any{"seconds": 4.0, "quote_credits": 52.0, "billsReference": false}, built["usageData"])
			expected := []any{map[string]any{"fileRef": "image", "path": "/v1/assets?type=image%2Fpng"}}
			if tc.duration > 0 {
				expected = append(expected, map[string]any{"fileRef": "clip", "path": "/v1/assets?type=video%2Fmp4", "minDurationSeconds": 2.0, "maxDurationSeconds": 21.0})
			}
			assert.Equal(t, map[string]any{"idField": "asset_ids", "items": expected}, built["uploads"])
			key := built["headers"].(map[string]any)["Idempotency-Key"]
			require.NotEmpty(t, key)
			again, err := plugin.Engine.Call(ctx, "buildSubmitRequest", decoded)
			require.NoError(t, err)
			assert.Equal(t, key, decodeXiaolongbaoValue(t, again)["headers"].(map[string]any)["Idempotency-Key"])
		})
	}
}

// A local GET-only fixture. The two collections deliberately aren't in UUID order.
const xlbSyncFixture = `{
  "image": [
    {"id":"cd71f58a-b962-42ab-b06b-61af2c60a8fc","name":"Seedream 5.5","type":"image","description":"支持参考图",
     "modes":["text","reference"],"sizes":["1024x1024"],"max_reference_images":2,"credit_price":0.3},
    {"id":"bd71a54c-f055-4713-ab29-79b5bedffea3","name":"特惠·ＧＰＴ Image 2.6（一次生成4张）","type":"image",
     "modes":["text"],"credit_price":0,"resolutions":["hd","4k"],"resolution_prices":{"hd":0.1,"4k":0.5}}
  ],
  "video": [
    {"id":"671e7cca-513f-4cd4-afe3-bec4c8821699","name":"满血·按次","type":"video",
     "group":{"name":"Seedance 2.6","variant_name":"满血·按次·性价比"},"price_kind":"per_request","price_rules":{"720p":{"kind":"per_request"}},
     "modes":[{"id":"text","aspect_ratios":["16:9"],"resolutions":["720p"],"durations":{"720p":[5,10]},"prices":{"720p":{"5":52,"10":52}}}]},
    {"id":"37f0c686-57c6-4a92-969e-f6505627ef53","name":"Muse 视频","type":"video","group":{"name":"Muse","variant_name":"优选"},
     "price_kind":"resolution_matrix","price_rules":{"720p":{"kind":"base_plus_second","base_credits":5,"credits_per_second":0.5}},
     "modes":[{"id":"text","capabilities":{"aspect_ratios":["1:1"],"resolutions":["720p"],"durations":{"720p":[5]}},"prices":{"720p":{"5":7.5}}}]},
    {"id":"0cdd898e-ffde-4ffb-8e52-dc4a975e33f6","name":"完整版·按秒收费","type":"video","group":{"name":"可灵kling","variant_name":"完整版·按秒收费"},
     "includes_reference_video_duration":true,"price_kind":"per_second","price_rules":{"480p":{"kind":"per_second","base_credits":0,"credits_per_second":1.76}},
     "modes":[{"id":"references","assets":{"videos":{"max_seconds":10}},"aspect_ratios":["16:9"],"resolutions":["480p"],"durations":{"480p":[5]},"prices":{"480p":{"5":8.8}}}]}
  ]
}`

type xlbSyncCatalog map[string][]map[string]any

func xlbSyncInputs(t *testing.T, plugin *jsplugin.LoadedPlugin, catalog xlbSyncCatalog) map[string]any {
	t.Helper()
	call := func(ctx map[string]any) []any {
		t.Helper()
		result := callXiaolongbao(t, plugin, []string{"modelSync"}, ctx)
		return result["requests"].([]any)
	}
	lists := call(map[string]any{"stage": "list"})
	require.Equal(t, []any{map[string]any{"path": "/v1/models?type=image"}, map[string]any{"path": "/v1/models?type=video"}}, lists)
	byPath := map[string]any{}
	for i, kind := range []string{"image", "video"} {
		var rows []any
		for _, model := range catalog[kind] {
			rows = append(rows, map[string]any{"id": model["id"], "name": model["name"], "type": kind})
			byPath["/v1/models/"+model["id"].(string)] = model
		}
		lists[i] = map[string]any{"status": 200, "body": map[string]any{"data": rows}}
	}
	details := call(map[string]any{"stage": "details", "lists": lists})
	require.Len(t, details, len(byPath))
	last := ""
	for i, req := range details {
		path := req.(map[string]any)["path"].(string)
		require.Greater(t, path, last)
		require.Contains(t, byPath, path)
		require.Equal(t, map[string]any{"path": path}, req)
		details[i] = map[string]any{"status": 200, "body": byPath[path]}
		last = path
	}
	return map[string]any{"stage": "compile", "lists": lists, "details": details, "previous": map[string]any{}}
}

func TestXiaolongbaoModelSync(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	ok, err := plugin.Engine.HasCallablePath(t.Context(), "modelSync")
	require.NoError(t, err)
	require.True(t, ok)
	var catalog xlbSyncCatalog
	require.NoError(t, common.Unmarshal([]byte(xlbSyncFixture), &catalog))
	compile := func(inputs map[string]any) map[string]any {
		return callXiaolongbao(t, plugin, []string{"modelSync"}, inputs)
	}
	first := compile(xlbSyncInputs(t, plugin, catalog))
	items := first["items"].([]any)
	require.Len(t, items, 5)
	aliases := map[string]string{}
	descriptions := map[string]string{}
	for _, item := range items {
		row := item.(map[string]any)
		alias := row["alias"].(string)
		if alias == "次-seedream-5.5-图片-1" {
			// The only size here is a pixel pair, not a resolution tier.
			require.Len(t, row, 4)
			assert.NotContains(t, row, "generation_options")
		} else {
			require.Len(t, row, 5)
			require.Contains(t, row, "generation_options")
		}
		if alias == "秒-muse-标准-1" {
			raw, err := common.Marshal(row["generation_options"])
			require.NoError(t, err)
			assert.JSONEq(t, `{"type":"video","modes":[{"id":"text","resolutions":["720p"],"aspect_ratios":["1:1"],"durations":{"720p":[5]}}]}`, string(raw))
		}
		aliases[alias] = row["upstream_id"].(string)
		descriptions[alias] = row["description"].(string)
		assert.Equal(t, `tier("request", u("quote_credits") * 0.12 / 7.3)`, row["billing_expr"])
		assert.Contains(t, descriptions[alias], "**本站价格**\n\n")
		assert.Contains(t, descriptions[alias], "\n\n**生成参数**\n\n")
		for _, hidden := range []string{"上游", "成本", "加价", "积分", "满血·按次", "Seedream", "支持参考图", "优选", aliases[alias]} {
			assert.NotContains(t, descriptions[alias], hidden)
		}
	}
	assert.Equal(t, map[string]string{
		"次-sd2.6-满血-1":         "671e7cca-513f-4cd4-afe3-bec4c8821699",
		"次-seedream-5.5-图片-1":  "cd71f58a-b962-42ab-b06b-61af2c60a8fc",
		"秒-kling-标准-1":         "0cdd898e-ffde-4ffb-8e52-dc4a975e33f6",
		"秒-muse-标准-1":          "37f0c686-57c6-4a92-969e-f6505627ef53",
		"次-gpt-image-2.6-图片-1": "bd71a54c-f055-4713-ab29-79b5bedffea3",
	}, aliases)
	for alias, want := range map[string][]string{
		"次-sd2.6-满血-1":         {"画幅：16:9", "| 720p | 5、10 | 6.24 |"},
		"次-seedream-5.5-图片-1":  {"参考图生成", "1024x1024", "参考图上限：2", "0.036 元/次"},
		"次-gpt-image-2.6-图片-1": {"| 4k | 0.06 |", "| hd | 0.012 |"},
		"秒-kling-标准-1":         {"0.2112 元/秒", "视频时长另计", "最长10 秒", "| 480p | 5 | 1.056 |"},
		"秒-muse-标准-1":          {"0.60 元/次 + 0.06 元/秒", "| 720p | 5 | 0.90 |"},
	} {
		for _, s := range want {
			assert.Contains(t, descriptions[alias], s)
		}
	}

	images := catalog["image"]
	images[0], images[1] = images[1], images[0]
	reordered := xlbSyncInputs(t, plugin, catalog)
	assert.Equal(t, first, compile(reordered))
	previous := map[string]any{}
	for alias, id := range aliases {
		previous[id] = alias
	}
	reordered["previous"] = previous
	assert.Equal(t, first, compile(reordered))

	// A new lower UUID must not displace existing aliases or reuse a retired number.
	previous["11223344-1111-2222-3333-444455556666"] = "次-seedream-5.5-图片-4"
	catalog["image"] = append(images, map[string]any{"id": "00000000-1111-2222-3333-444455556666", "name": "Seedream 5.5", "type": "image", "modes": []any{"text"}, "credit_price": 1})
	added := xlbSyncInputs(t, plugin, catalog)
	added["previous"] = previous
	updated := compile(added)["items"].([]any)
	require.Len(t, updated, 6)
	assert.Equal(t, "次-seedream-5.5-图片-5", updated[0].(map[string]any)["alias"])
	assert.Equal(t, items, updated[1:])
}

func TestXiaolongbaoModelSyncLargeCatalog(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	var catalog xlbSyncCatalog
	require.NoError(t, common.Unmarshal([]byte(xlbSyncFixture), &catalog))
	// More details than one normal relay request chain could retrieve.
	for n := 40; n > 0; n-- {
		catalog["image"] = append(catalog["image"], map[string]any{
			"id": fmt.Sprintf("00000000-0000-0000-0000-%012d", n), "type": "image", "name": "Same", "modes": []any{"text"}, "credit_price": 1,
		})
	}
	mode := catalog["video"][0]["modes"].([]any)[0].(map[string]any)
	mode["durations"] = map[string]any{"720p": []any{5, 6, 7, 8}}
	mode["prices"] = map[string]any{"720p": map[string]any{"5": 52, "6": 54, "7": 56, "8": 58}}
	inputs := xlbSyncInputs(t, plugin, catalog)
	result := callXiaolongbao(t, plugin, []string{"modelSync"}, inputs)
	items := result["items"].([]any)
	require.Len(t, items, 45)
	for i := range 40 {
		assert.Equal(t, fmt.Sprintf("次-same-图片-%d", i+1), items[i].(map[string]any)["alias"])
	}
	assert.Contains(t, items[42].(map[string]any)["description"], "| 720p | 5 | 6.24 |\n| 720p | 6 | 6.48 |\n| 720p | 7 | 6.72 |\n| 720p | 8 | 6.96 |")
}

func TestXiaolongbaoModelSyncRejectsIncompleteBatch(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	var catalog xlbSyncCatalog
	require.NoError(t, common.Unmarshal([]byte(xlbSyncFixture), &catalog))
	fixture, err := common.Marshal(xlbSyncInputs(t, plugin, catalog))
	require.NoError(t, err)
	for _, tc := range []string{
		"empty list", "partial list", "list error", "invalid UUID", "duplicate UUID", "wrong list type",
		"detail failure", "short batch", "detail error", "wrong detail ID", "wrong detail type", "missing name", "missing modes",
		"missing image price", "incomplete image tiers", "missing duration total", "unknown unit", "conflicting units", "missing base price",
		"missing history", "conflicting aliases", "type drift", "unit drift",
	} {
		t.Run(tc, func(t *testing.T) {
			var input map[string]any
			require.NoError(t, common.Unmarshal(fixture, &input))
			list := input["lists"].([]any)[0].(map[string]any)
			page := list["body"].(map[string]any)
			rows := page["data"].([]any)
			first := rows[0].(map[string]any)
			details := input["details"].([]any)
			body := func(i int) map[string]any { return details[i].(map[string]any)["body"].(map[string]any) }
			last := details[4].(map[string]any)
			prev := input["previous"].(map[string]any)
			if strings.HasPrefix(tc, "list ") || strings.HasSuffix(tc, "list") {
				input["stage"] = "details"
			}
			switch tc {
			case "empty list":
				page["data"] = []any{}
			case "partial list":
				page["total"] = 3
			case "list error":
				list["status"] = 503
			case "invalid UUID":
				first["id"] = "invalid"
			case "duplicate UUID":
				first["id"] = rows[1].(map[string]any)["id"]
			case "wrong list type":
				first["type"] = "video"
			case "detail failure":
				last["status"] = 401
				last["body"] = map[string]any{"message": "private fixture"}
			case "short batch":
				input["details"] = details[:4]
			case "detail error":
				body(4)["error"] = "private fixture"
			case "wrong detail ID":
				body(4)["id"] = body(0)["id"]
			case "wrong detail type":
				body(4)["type"] = "video"
			case "missing name":
				delete(body(4), "name")
			case "missing modes":
				delete(body(4), "modes")
			case "missing image price":
				delete(body(4), "credit_price")
			case "incomplete image tiers":
				delete(body(3)["resolution_prices"].(map[string]any), "hd")
			case "missing duration total":
				body(2)["modes"].([]any)[0].(map[string]any)["prices"] = map[string]any{"720p": map[string]any{"5": 52}}
			case "unknown unit":
				body(2)["price_kind"] = "other"
			case "conflicting units":
				body(2)["price_kind"] = "per_second"
			case "missing base price":
				delete(body(1)["price_rules"].(map[string]any)["720p"].(map[string]any), "base_credits")
			case "missing history":
				delete(input, "previous")
			case "conflicting aliases":
				prev[body(0)["id"].(string)] = "秒-old-标准-1"
				prev[body(1)["id"].(string)] = "秒-old-标准-1"
			case "type drift":
				prev[body(4)["id"].(string)] = "次-old-标准-1"
			case "unit drift":
				prev[body(2)["id"].(string)] = "秒-old-标准-1"
			}
			result, err := plugin.Engine.Call(t.Context(), "modelSync", input)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "private fixture")
			assert.Nil(t, result)
		})
	}
}

func TestXiaolongbaoSyncFullAndMixedCatalogs(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
	var catalog xlbSyncCatalog
	require.NoError(t, common.Unmarshal([]byte(xlbSyncFixture), &catalog))
	call := func(ctx map[string]any) map[string]any {
		return callXiaolongbao(t, plugin, []string{"modelSync"}, ctx)
	}
	want := call(xlbSyncInputs(t, plugin, catalog))["items"]
	lists := []any{}
	for _, kind := range []string{"image", "video"} {
		lists = append(lists, map[string]any{"status": 200, "body": map[string]any{"data": catalog[kind]}})
	}
	stage := map[string]any{"stage": "details", "lists": lists}
	plan := call(stage)
	require.Empty(t, plan["requests"])
	require.EqualValues(t, 5, plan["item_count"])
	input := map[string]any{"stage": "compile", "lists": lists, "previous": map[string]any{}, "details": []any{}}
	require.Equal(t, want, call(input)["items"])
	original := catalog["video"][0]
	catalog["video"][0] = map[string]any{"id": original["id"], "type": "video"}
	require.Equal(t, []any{map[string]any{"path": "/v1/models/" + original["id"].(string)}}, call(stage)["requests"])
	input["details"] = []any{map[string]any{"status": 200, "body": original}}
	require.Equal(t, want, call(input)["items"])
	input["reserved"] = []string{"次-sd2.6-满血-1"}
	got := call(input)["items"].([]any)
	require.Equal(t, "次-sd2.6-满血-2", got[2].(map[string]any)["alias"])
}

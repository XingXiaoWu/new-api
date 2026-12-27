package plugins_test

import (
	"context"
	"errors"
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
		require.ErrorContains(t, err, "INVALID_API_KEY")
		assert.ErrorContains(t, err, plugin.Meta.BaseURL+"/v1/models")
		assert.ErrorContains(t, err, "req-401")
		assert.NotContains(t, err.Error(), "do not echo")
	})
}

func TestXiaolongbaoResolveModel(t *testing.T) {
	plugin := newXiaolongbaoPlugin(t)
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
		{"画图模型", "image", `{"code":"INVALID_API_KEY"}`, 401, "", "INVALID_API_KEY"},
		{"未知", "image", image, 200, "", "找不到对应的"},
		{"画图模型", "image", `{"error":"unavailable"}`, 503, "", "HTTP 503"},
	} {
		t.Run(tc.model, func(t *testing.T) {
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
				require.Len(t, requests, 4)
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
	plugin := newXiaolongbaoPlugin(t)
	const id = "07808a0f-c8ad-4e2e-8423-d7add3a9db2f"
	const timeout = "net/http: TLS handshake timeout"
	for _, tc := range []struct {
		name, model string
		fail        map[int]string
		calls       int
		want        []string
	}{
		{"retry detail once", id, map[int]string{1: timeout}, 4, nil},
		{"persistent TLS failure", id, map[int]string{1: timeout, 2: timeout}, 2, []string{"模型详情", "TLS 握手超时", "已重试 1 次", "渠道代理"}},
		{"shared retry", id, map[int]string{1: timeout, 3: timeout}, 3, []string{"模型报价", "重试次数已用完"}},
		{"balance retry", id, map[int]string{3: "connection reset by peer"}, 4, nil},
		{"alias needs all four calls", "alias", map[int]string{1: timeout}, 1, []string{"模型列表", "未重试", "UUID"}},
		{"spent time budget", id, map[int]string{2: "utils.fetch to private.invalid ran past the 30s of requests per hook call"}, 2, []string{"模型报价", "累计超时"}},
		{"DNS failure", id, map[int]string{2: "lookup private.invalid: no such host"}, 2, []string{"模型报价", "DNS"}},
		{"invalid response", id, map[int]string{3: "html"}, 3, []string{"账户余额", "JSON"}},
		{"rate limited", id, map[int]string{2: "429"}, 2, []string{"模型报价", "HTTP 429", "限流"}},
		{"certificate failure", id, map[int]string{1: "x509: certificate has expired"}, 1, []string{"模型详情", "证书"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
		{"/balance", `{"available_credits":9}`, "上游账户积分不足"},
		{"", "", ""},
	} {
		ctx := jsplugin.WithFetcher(t.Context(), func(ctx context.Context, req jsplugin.FetchRequest) (jsplugin.FetchResponse, error) {
			if strings.Contains(req.URL, "/quote?") {
				assert.Contains(t, req.URL, "reference_seconds=3")
			}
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
		{"bad file", "bad file"}, {map[string]any{"message": "expired asset"}, "expired asset"},
		{map[string]any{"code": "INSUFFICIENT_CREDITS", "message": "balance: 456"}, "Upstream credit or pricing error"},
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
	plugin := newXiaolongbaoPlugin(t)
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
				case base + "/v1/balance":
					response = `{"available_credits":52}`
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
			assert.Equal(t, []string{path, quote, base + "/v1/balance"}, calls)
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

package jsplugin

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gabriel-vasile/mimetype"
	"github.com/gin-gonic/gin"
)

var xlbFormats = map[string]string{
	"image/png": "png", "image/jpeg": "jpeg", "image/webp": "webp", "image/gif": "gif",
	"video/mp4": "mp4", "video/quicktime": "mov", "video/webm": "webm",
	"audio/mpeg": "mp3", "audio/wav": "wav", "audio/mp4": "m4a", "audio/aac": "aac",
	"audio/ogg": "ogg", "audio/flac": "flac", "audio/webm": "webm",
}

type xlbAsset struct {
	file            *multipart.FileHeader
	mediaType, kind string
	webmSeconds     float64
}

func xlbFailure(status int, reason string, args ...any) *dto.TaskError {
	// Never include file names, transport errors, response bodies or upstream URLs.
	taskErr := service.TaskErrorWrapperLocal(fmt.Errorf("Xiaolongbao: "+reason, args...), "asset_upload_failed", status)
	taskErr.NoRetry = true
	return taskErr
}

// Scan the replayable multipart stream rather than iterating form.File (a map).
// The first pass validates every file before any side effect; the second streams
// the same bytes in wire order only after the host has reserved quota.
func xiaolongbaoFiles(c *gin.Context) ([]map[string]any, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	reader, err := storage.NewReader()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	_, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil {
		return nil, err
	}
	form := multipart.NewReader(reader, params["boundary"])
	files := make([]map[string]any, 0)
	indices := map[string]int{}
	for {
		part, err := form.NextPart()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		if part.FileName() == "" {
			continue
		}
		if len(files) >= 50 {
			return nil, errors.New("too many reference files")
		}
		data := bufio.NewReader(part)
		prefix, _ := data.Peek(4096)
		media, _, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil || len(part.Header.Values("Content-Type")) != 1 {
			return nil, errors.New("invalid reference content type")
		}
		if media == "application/octet-stream" {
			media = mimetype.Detect(prefix).String()
			switch media {
			case "audio/x-wav":
				media = "audio/wav"
			case "audio/x-m4a", "audio/m4a":
				media = "audio/mp4"
			case "audio/x-flac":
				media = "audio/flac"
			case "application/ogg":
				media = "audio/ogg"
			case "video/webm":
				if strings.HasSuffix(strings.ToLower(part.FileName()), ".weba") {
					media = "audio/webm"
				}
			case "application/octet-stream":
				if len(prefix) > 2 && prefix[0] == 0xff && prefix[1]&0xf6 == 0xf0 {
					media = "audio/aac"
				}
			}
		}
		size, err := io.Copy(io.Discard, io.LimitReader(data, (30<<20)+1))
		if err != nil {
			return nil, err
		}
		if size == 0 || size > 30<<20 || (strings.HasPrefix(media, "image/") && size > 25<<20) {
			return nil, errors.New("invalid reference file size")
		}
		field := part.FormName()
		files = append(files, map[string]any{"ref": pluginruntime.FileReference(field, indices[field]), "field": field, "filename": part.FileName(), "mimeType": media, "size": size})
		indices[field]++
	}
}

// PrepareTaskAssets is called only on the reserved submit attempt, not by
// decoders, usage hooks or polling. The JS runtime never receives file bytes.
func (a *TaskAdaptor) PrepareTaskAssets(c *gin.Context, info *relaycommon.RelayInfo) (bool, *dto.TaskError) {
	if a.plugin.Meta.Key != "xiaolongbao" || len(a.files) == 0 {
		return false, nil
	}
	if !a.assetExpiry.IsZero() {
		return true, nil
	}
	if info.ChannelType != constant.ChannelTypeTaskPlugin || strings.TrimSpace(info.ApiKey) == "" || a.credential != nil ||
		a.submit == nil || a.submit.Method != http.MethodPost || c.Request.Method != http.MethodPost {
		return false, xlbFailure(400, "invalid asset channel")
	}
	base, err := url.Parse(info.ChannelBaseUrl)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" ||
		(base.Scheme != "https" && !(base.Scheme == "http" && net.ParseIP(base.Hostname()).IsLoopback())) {
		return false, xlbFailure(400, "invalid asset channel")
	}
	root := info.ChannelBaseUrl + "/v1/"
	kind := "video"
	if a.submit.URL == root+"images" {
		kind = "image"
	} else if a.submit.URL != root+"videos" {
		return false, xlbFailure(400, "invalid generation endpoint")
	}
	submit, err := http.NewRequest(http.MethodPost, a.submit.URL, nil)
	if err != nil || a.BuildRequestHeader(c, submit, info) != nil || channel.ApplyHeaderOverride(info, c, submit) != nil ||
		submit.Header.Get("Authorization") != "Bearer "+info.ApiKey || submit.Host != base.Host {
		return false, xlbFailure(400, "inconsistent asset channel headers")
	}
	body, ok := a.submit.Body.(map[string]any)
	model, _ := body["model"].(string)
	mode, _ := body["mode"].(string)
	if !ok || model == "" || model != info.UpstreamModelName || model == "." || model == ".." || strings.ContainsAny(model, "/\\?#%") ||
		mode == "" || mode == "text" || mode == "frames" || body["asset_ids"] != nil {
		return false, xlbFailure(400, "invalid asset request")
	}
	form, err := common.ParseMultipartFormReusable(c)
	if err != nil {
		return false, xlbFailure(400, "invalid multipart request")
	}
	defer form.RemoveAll()
	count := len(a.files)
	if form.File["assets"] != nil || form.Value["asset_count"] != nil {
		if len(form.File) != 1 || len(form.File["assets"]) != count || count > 32 || !slices.Equal(form.Value["asset_count"], []string{strconv.Itoa(count)}) {
			return false, xlbFailure(400, "invalid asset count or fields")
		}
	}
	if form.Value["asset_ids"] != nil || form.Value["assets"] != nil {
		return false, xlbFailure(400, "invalid asset fields")
	}
	assets := make([]xlbAsset, count)
	indices := map[string]int{}
	for i, metadata := range a.files {
		field, _ := metadata["field"].(string)
		index := indices[field]
		indices[field]++
		if field == "" || index >= len(form.File[field]) || metadata["ref"] != pluginruntime.FileReference(field, index) {
			return false, xlbFailure(400, "invalid asset %d", i+1)
		}
		file := form.File[field][index]
		mediaType, _ := metadata["mimeType"].(string)
		declared, _, err := mime.ParseMediaType(file.Header.Get("Content-Type"))
		if err != nil || len(file.Header.Values("Content-Type")) != 1 || xlbFormats[mediaType] == "" || file.Size <= 0 ||
			metadata["size"] != file.Size || declared != "application/octet-stream" && declared != mediaType {
			return false, xlbFailure(400, "invalid asset %d", i+1)
		}
		mediaKind, _, _ := strings.Cut(mediaType, "/")
		limit := int64(30 << 20)
		if mediaKind == "image" {
			limit = 25 << 20
		}
		if file.Size > min(limit, maxInlineFileBytes()) {
			return false, xlbFailure(413, "asset %d exceeds size limit", i+1)
		}
		f, err := file.Open()
		if err != nil {
			return false, xlbFailure(400, "cannot open asset %d", i+1)
		}
		asset := xlbAsset{file: file, mediaType: mediaType, kind: mediaKind}
		var matches bool
		if xlbFormats[mediaType] == "webm" {
			detected, seconds := inspectWebM(f, file.Size)
			matches = detected == mediaType
			asset.webmSeconds = seconds
		} else {
			detected, err := mimetype.DetectReader(f)
			matches = err == nil && (detected.Is(mediaType) || mediaType == "audio/mp4" && detected.Is("audio/x-m4a"))
		}
		f.Close()
		if !matches {
			return false, xlbFailure(400, "asset %d media type mismatch", i+1)
		}
		assets[i] = asset
	}
	shared, err := service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
	if err != nil {
		return false, xlbFailure(502, "asset transport unavailable")
	}
	client := *shared
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if client.Timeout == 0 || client.Timeout > 2*time.Minute {
		client.Timeout = 2 * time.Minute
	}
	ctx := c.Request.Context()
	auth := submit.Header.Get("Authorization")
	catalog := a.assetModel
	if catalog == nil || catalog["id"] != model || (catalog["type"] != nil && catalog["type"] != kind) {
		return false, xlbFailure(502, "invalid model detail response")
	}
	if !xlbModeAllows(ctx, catalog, kind, mode, assets) {
		return false, xlbFailure(400, "unsupported model mode or asset combination")
	}
	ids := make([]string, 0, count)
	var earliest time.Time
	for i, asset := range assets {
		file, err := asset.file.Open()
		if err != nil {
			return false, xlbFailure(400, "cannot read asset %d", i+1)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, root+"assets?type="+url.QueryEscape(asset.mediaType), file)
		if err != nil {
			file.Close()
			return false, xlbFailure(400, "invalid asset endpoint")
		}
		req.ContentLength = asset.file.Size
		req.Header.Set("Content-Type", "application/octet-stream")
		result := xlbResponse(&client, req, auth, http.StatusCreated, 64<<10)
		id, _ := result["id"].(string)
		var expiry time.Time
		switch v := result["expires_at"].(type) {
		case string:
			expiry, _ = time.Parse(time.RFC3339, v)
		case float64:
			expiry = time.Unix(int64(v), 0)
		}
		if id == "" || strings.TrimSpace(id) != id {
			return false, xlbFailure(502, "asset %d upload failed or missing ID", i+1)
		}
		if !expiry.After(time.Now()) {
			return false, xlbFailure(502, "asset %d expired or missing expiry", i+1)
		}
		ids = append(ids, id)
		if earliest.IsZero() || expiry.Before(earliest) {
			earliest = expiry
		}
		if !earliest.After(time.Now()) {
			return false, xlbFailure(502, "asset expired during upload")
		}
	}
	// Do not write uploaded IDs back into the decoded client request or usage facts.
	payload := maps.Clone(body)
	payload["asset_ids"] = ids
	encoded, err := common.Marshal(payload)
	if err != nil {
		return false, xlbFailure(400, "invalid generation body")
	}
	a.submit.BodyText = encoded
	a.assetExpiry = earliest
	return true, nil
}

func xlbResponse(client *http.Client, req *http.Request, auth string, status int, limit int64) map[string]any {
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var result map[string]any
	if err != nil || int64(len(data)) > limit || common.Unmarshal(data, &result) != nil || result["error"] != nil {
		return nil
	}
	return result
}

// Image catalogs may use plain mode IDs, while video modes carry per-media
// rules. Apply both model-wide and mode-specific ceilings when present.
func xlbModeAllows(ctx context.Context, model map[string]any, kind, mode string, assets []xlbAsset) bool {
	modes, _ := model["modes"].([]any)
	var chosen map[string]any
	for _, entry := range modes {
		spec, _ := entry.(map[string]any)
		if entry == mode {
			chosen = map[string]any{}
			break
		}
		if spec["id"] == mode {
			chosen = spec
			break
		}
	}
	if chosen == nil {
		return false
	}
	counts := map[string]int{}
	for _, asset := range assets {
		counts[asset.kind]++
	}
	images := counts["image"]
	if kind == "image" && (mode != "reference" || images != len(assets)) {
		return false
	}
	caps, _ := chosen["capabilities"].(map[string]any)
	switch mode {
	case "first_frame":
		if images != 1 || len(assets) != 1 {
			return false
		}
	case "first_last_frame":
		// The last frame is optional only when the mode explicitly says so.
		rules, _ := chosen["assets"].(map[string]any)
		image, _ := rules["image"].(map[string]any)
		if image == nil {
			image, _ = rules["images"].(map[string]any)
		}
		optional := image["min_count"] == float64(1) || image["min"] == float64(1) || caps["min_reference_images"] == float64(1)
		if images != len(assets) || (images != 2 && (images != 1 || !optional)) {
			return false
		}
	}
	modelCaps, _ := model["capabilities"].(map[string]any)
	for _, rules := range []map[string]any{model, modelCaps, chosen, caps} {
		if !xlbCountAllowed(rules, "assets", len(assets)) {
			return false
		}
		for _, media := range []string{"image", "video", "audio"} {
			count := counts[media]
			if !xlbCountAllowed(rules, media+"s", count) || !xlbCountAllowed(rules, "reference_"+media+"s", count) || (count > 0 && rules["supports_"+media] == false) {
				return false
			}
		}
		if rules["allow_mixed"] == false && len(counts) > 1 {
			return false
		}
		if list, ok := rules["asset_types"].([]any); ok {
			for media := range counts {
				if !slices.Contains(list, any(media)) {
					return false
				}
			}
		}
		if rules["assets"] != nil && !xlbAssetRules(ctx, rules["assets"], assets, counts) {
			return false
		}
	}
	return true
}

func xlbCountAllowed(rules map[string]any, key string, count int) bool {
	for _, prefix := range []string{"min_", "max_"} {
		if raw := rules[prefix+key]; raw != nil {
			n, ok := raw.(float64)
			if !ok || n < 0 || math.Trunc(n) != n || (prefix == "min_" && float64(count) < n) || (prefix == "max_" && float64(count) > n) {
				return false
			}
		}
	}
	return true
}

func xlbAssetRules(ctx context.Context, raw any, assets []xlbAsset, counts map[string]int) bool {
	rules := map[string]any{}
	switch v := raw.(type) {
	case []any:
		for _, item := range v {
			if media, ok := item.(string); ok {
				rules[media] = true
				continue
			}
			spec, _ := item.(map[string]any)
			media, _ := spec["type"].(string)
			if media == "" {
				return false
			}
			rules[media] = spec
		}
	case map[string]any:
		rules = v
	default:
		return false
	}
	for _, media := range []string{"image", "video", "audio"} {
		rule := rules[media]
		if rule == nil {
			rule = rules[media+"s"]
		}
		count := counts[media]
		switch spec := rule.(type) {
		case nil:
			if count != 0 {
				return false
			}
		case bool:
			if !spec && count != 0 {
				return false
			}
		case float64:
			if float64(count) > spec {
				return false
			}
		case map[string]any:
			if !xlbCountAllowed(spec, "count", count) || spec["required"] == true && count == 0 || spec["enabled"] == false && count > 0 {
				return false
			}
			if n, ok := spec["max"].(float64); ok && float64(count) > n {
				return false
			}
			if n, ok := spec["min"].(float64); ok && float64(count) < n {
				return false
			}
			for _, asset := range assets {
				if media == asset.kind && !asset.allowed(ctx, spec) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func (asset xlbAsset) allowed(ctx context.Context, spec map[string]any) bool {
	ext := xlbFormats[asset.mediaType]
	for _, key := range []string{"formats", "mime_types"} {
		if spec[key] == nil {
			continue
		}
		formats, _ := spec[key].([]any)
		if !slices.ContainsFunc(formats, func(value any) bool {
			format, _ := value.(string)
			format = strings.TrimPrefix(strings.ToLower(format), ".")
			return format == asset.mediaType || format == ext || ext == "jpeg" && format == "jpg"
		}) {
			return false
		}
	}
	if n, ok := spec["max_size_mb"].(float64); ok && float64(asset.file.Size) > n*(1<<20) {
		return false
	}
	if asset.kind == "image" {
		return true
	}
	minSeconds, hasMin := spec["min_duration_seconds"].(float64)
	maxSeconds, hasMax := spec["max_duration_seconds"].(float64)
	if !hasMin && !hasMax {
		return true
	}
	duration := asset.webmSeconds
	if ext != "webm" {
		f, err := asset.file.Open()
		if err != nil {
			return false
		}
		defer f.Close()
		if ext == "mov" {
			ext = "mp4"
		}
		duration, err = common.GetAudioDuration(ctx, f, "."+ext)
		if err != nil {
			return false
		}
	}
	return duration > 0 && !math.IsInf(duration, 0) && (!hasMin || duration >= minSeconds) && (!hasMax || duration <= maxSeconds)
}

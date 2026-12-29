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
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pluginkit"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gabriel-vasile/mimetype"
	"github.com/gin-gonic/gin"
)

var mediaExtensions = map[string]string{
	"image/png": "png", "image/jpeg": "jpeg", "image/webp": "webp", "image/gif": "gif",
	"video/mp4": "mp4", "video/quicktime": "mov", "video/webm": "webm",
	"audio/mpeg": "mp3", "audio/wav": "wav", "audio/mp4": "m4a", "audio/aac": "aac",
	"audio/ogg": "ogg", "audio/flac": "flac", "audio/webm": "webm",
}

type uploadAsset struct {
	file     *multipart.FileHeader
	endpoint string
}

func uploadFailure(status int, reason string, args ...any) *dto.TaskError {
	// Never include file names, transport errors, response bodies or upstream URLs.
	taskErr := service.TaskErrorWrapperLocal(fmt.Errorf(reason, args...), "asset_upload_failed", status)
	taskErr.NoRetry = true
	return taskErr
}

// Scan the replayable multipart stream rather than iterating form.File (a map).
// The first pass validates every file before any side effect; the second streams
// the same bytes in wire order only after the host has reserved quota.
func orderedUploadFiles(c *gin.Context) ([]map[string]any, error) {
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
	var seekable *multipart.Form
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
		if size == 0 || size > 30<<20 {
			return nil, errors.New("invalid reference file size")
		}
		field := part.FormName()
		metadata := map[string]any{"ref": pluginruntime.FileReference(field, indices[field]), "field": field, "filename": part.FileName(), "mimeType": media, "size": size}
		// Quotes can depend on input duration before reservation. Only materialize
		// seekable files for video; never copy client-supplied duration fields.
		if strings.HasPrefix(media, "video/") && mediaExtensions[media] != "" {
			if seekable == nil {
				seekable, err = common.ParseMultipartFormReusable(c)
				if err != nil {
					return nil, err
				}
				defer seekable.RemoveAll()
			}
			parts := seekable.File[field]
			if indices[field] >= len(parts) || parts[indices[field]].Size != size {
				return nil, errors.New("invalid video reference")
			}
			if seconds := videoDuration(c.Request.Context(), parts[indices[field]], media); seconds > 0 && !math.IsInf(seconds, 0) {
				metadata["durationSeconds"] = seconds
			}
		}
		files = append(files, metadata)
		indices[field]++
	}
}

func videoDuration(ctx context.Context, file *multipart.FileHeader, media string) float64 {
	stream, err := file.Open()
	if err != nil {
		return 0
	}
	defer stream.Close()
	if media == "video/webm" {
		detected, seconds := inspectWebM(stream, file.Size)
		if detected == media {
			return seconds
		}
		return 0
	}
	// MP4 and QuickTime both store the movie duration in mvhd.
	seconds, err := common.GetAudioDuration(ctx, stream, ".mp4")
	if err != nil {
		return 0
	}
	return seconds
}

// PrepareTaskAssets is called only on the reserved submit attempt, not by
// decoders, usage hooks or polling. The JS runtime never receives file bytes.
func (a *TaskAdaptor) PrepareTaskAssets(c *gin.Context, info *relaycommon.RelayInfo) (prepared bool, taskErr *dto.TaskError) {
	if !a.plugin.Meta.BinaryUploads() || len(a.files) == 0 {
		return false, nil
	}
	if !a.assetExpiry.IsZero() {
		return true, nil
	}
	count := len(a.files)
	preparation := a.startStage(c, info, "assets", fmt.Sprintf(" asset_count=%d", count))
	phase := "validation"
	defer func() {
		if taskErr != nil {
			preparation.log("failed", " phase="+phase)
		} else if prepared {
			preparation.log("complete", "")
		}
	}()
	if info.ChannelType != constant.ChannelTypeTaskPlugin || strings.TrimSpace(info.ApiKey) == "" || a.credential != nil ||
		a.submit == nil || a.submit.Method != http.MethodPost || c.Request.Method != http.MethodPost {
		return false, uploadFailure(400, "invalid asset channel")
	}
	base := strings.TrimRight(info.ChannelBaseUrl, "/")
	operation, ok := strings.CutPrefix(a.submit.URL, base)
	endpoint, err := pluginkit.ChannelEndpoint(base, operation)
	if !ok || err != nil || endpoint != a.submit.URL {
		return false, uploadFailure(400, "invalid generation endpoint")
	}
	submit, err := http.NewRequest(http.MethodPost, a.submit.URL, nil)
	if err != nil || a.BuildRequestHeader(c, submit, info) != nil || channel.ApplyHeaderOverride(info, c, submit) != nil ||
		submit.Header.Get("Authorization") != "Bearer "+info.ApiKey || submit.Host != submit.URL.Host {
		return false, uploadFailure(400, "inconsistent asset channel headers")
	}
	body, ok := a.submit.Body.(map[string]any)
	plan := a.submit.Uploads
	if !ok || plan == nil || plan.IDField == "" || len(plan.Items) != len(a.files) || (a.submit.BodyType != "" && a.submit.BodyType != "json") {
		return false, uploadFailure(400, "invalid upload plan")
	}
	if _, exists := body[plan.IDField]; exists {
		return false, uploadFailure(400, "upload field already present")
	}
	form, err := common.ParseMultipartFormReusable(c)
	if err != nil {
		return false, uploadFailure(400, "invalid multipart request")
	}
	defer form.RemoveAll()
	assets := make([]uploadAsset, count)
	indices := map[string]int{}
	for i, metadata := range a.files {
		item := plan.Items[i]
		endpoint, err := pluginkit.ChannelEndpoint(base, item.Path)
		if err != nil || item.FileRef != metadata["ref"] {
			return false, uploadFailure(400, "invalid upload plan at asset %d", i+1)
		}
		field, _ := metadata["field"].(string)
		index := indices[field]
		indices[field]++
		if field == "" || index >= len(form.File[field]) || metadata["ref"] != pluginruntime.FileReference(field, index) {
			return false, uploadFailure(400, "invalid asset %d", i+1)
		}
		file := form.File[field][index]
		mediaType, _ := metadata["mimeType"].(string)
		declared, _, err := mime.ParseMediaType(file.Header.Get("Content-Type"))
		if err != nil || len(file.Header.Values("Content-Type")) != 1 || mediaExtensions[mediaType] == "" || file.Size <= 0 ||
			metadata["size"] != file.Size || declared != "application/octet-stream" && declared != mediaType {
			return false, uploadFailure(400, "invalid asset %d", i+1)
		}
		if file.Size > maxInlineFileBytes() {
			return false, uploadFailure(413, "asset %d exceeds size limit", i+1)
		}
		f, err := file.Open()
		if err != nil {
			return false, uploadFailure(400, "cannot open asset %d", i+1)
		}
		var duration float64
		ext := mediaExtensions[mediaType]
		var matches bool
		if ext == "webm" {
			detected, seconds := inspectWebM(f, file.Size)
			matches = detected == mediaType
			duration = seconds
		} else {
			detected, err := mimetype.DetectReader(f)
			matches = err == nil && (detected.Is(mediaType) || mediaType == "audio/mp4" && detected.Is("audio/x-m4a"))
		}
		f.Close()
		if !matches {
			return false, uploadFailure(400, "asset %d media type mismatch", i+1)
		}
		if item.MinDurationSeconds != nil || item.MaxDurationSeconds != nil {
			if strings.HasPrefix(mediaType, "video/") {
				duration, _ = metadata["durationSeconds"].(float64)
			} else if ext != "webm" {
				stream, err := file.Open()
				if err != nil {
					return false, uploadFailure(400, "cannot read asset %d", i+1)
				}
				duration, err = common.GetAudioDuration(c.Request.Context(), stream, "."+ext)
				stream.Close()
				if err != nil {
					return false, uploadFailure(400, "invalid asset %d duration", i+1)
				}
			}
			if !(duration > 0) || math.IsInf(duration, 0) || item.MinDurationSeconds != nil && duration < *item.MinDurationSeconds || item.MaxDurationSeconds != nil && duration > *item.MaxDurationSeconds {
				return false, uploadFailure(400, "invalid asset %d duration", i+1)
			}
		}
		assets[i] = uploadAsset{file: file, endpoint: endpoint}
	}
	shared, err := service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
	if err != nil {
		return false, uploadFailure(502, "asset transport unavailable")
	}
	client := *shared
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	account := xiaolongbaoUploadKey(a.plugin.Meta.Key, info.ApiKey)
	for _, item := range plan.Items {
		path, _, _ := strings.Cut(item.Path, "?")
		if path != "/v1/assets" {
			account = ""
			break
		}
	}
	limit := 2 * time.Minute
	if account != "" {
		limit = 5 * time.Minute
	}
	if client.Timeout == 0 || client.Timeout > limit {
		client.Timeout = limit
	}
	ctx := c.Request.Context()
	auth := submit.Header.Get("Authorization")
	ids := make([]string, 0, count)
	var earliest time.Time
	phase = "upload"
	for i, asset := range assets {
		exchange := a.startStage(c, info, "asset_upload",
			fmt.Sprintf(" asset_index=%d asset_count=%d bytes=%d", i+1, count, asset.file.Size))
		receipt, failure := a.uploadAssetFile(ctx, &client, asset, account, auth, exchange, i+1, earliest)
		if failure != nil {
			return false, failure
		}
		if receipt.ID == "" || strings.TrimSpace(receipt.ID) != receipt.ID {
			exchange.log("failed", " reason=missing_id")
			return false, uploadFailure(502, "asset %d upload failed or missing ID", i+1)
		}
		expiry := time.UnixMilli(receipt.ExpiresAt)
		if !expiry.After(time.Now()) {
			exchange.log("failed", " reason=invalid_expiry")
			return false, uploadFailure(502, "asset %d expired or missing expiry", i+1)
		}
		ids = append(ids, receipt.ID)
		if earliest.IsZero() || expiry.Before(earliest) {
			earliest = expiry
		}
		if !earliest.After(time.Now()) {
			exchange.log("failed", " reason=asset_expired")
			return false, uploadFailure(502, "asset expired during upload")
		}
		exchange.log("complete", " asset_id_present=true")
	}
	// Do not write uploaded IDs back into the decoded client request or usage facts.
	phase = "encode"
	payload := maps.Clone(body)
	payload[plan.IDField] = ids
	encoded, err := common.Marshal(payload)
	if err != nil {
		return false, uploadFailure(400, "invalid generation body")
	}
	a.submit.BodyText = encoded
	a.assetExpiry = earliest
	return true, nil
}

type assetReceipt struct {
	ID        string `json:"id"`
	ExpiresAt int64  `json:"expiresAt"`
}

func (a *TaskAdaptor) uploadAssetFile(ctx context.Context, client *http.Client, asset uploadAsset, account, auth string, stage submitStage, index int, earliest time.Time) (assetReceipt, *dto.TaskError) {
	if account != "" {
		deadline := time.Now().Add(15 * time.Minute)
		if !earliest.IsZero() && earliest.Before(deadline) {
			deadline = earliest
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	for attempt := 1; ; attempt++ {
		exchange := newAssetUploadAttempt(stage, attempt)
		if account != "" {
			if err := xiaolongbaoUploads.wait(ctx, account); err != nil {
				exchange.log("failed", " reason="+submitReason(ctx, err, "upload_limiter"))
				return assetReceipt{}, uploadFailure(503, "asset %d upload unavailable", index)
			}
		}
		file, err := asset.file.Open()
		if err != nil {
			return assetReceipt{}, uploadFailure(400, "cannot read asset %d", index)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, asset.endpoint, file)
		if err != nil {
			file.Close()
			return assetReceipt{}, uploadFailure(400, "invalid asset endpoint")
		}
		req.ContentLength = asset.file.Size
		req.Header.Set("Content-Type", "application/octet-stream")
		receipt, status, retryAfter, err := a.uploadReference(client, req, auth, exchange, account != "")
		if err == nil {
			return receipt, nil
		}
		if account == "" || ctx.Err() != nil {
			break
		}
		delay := uploadRetryDelay(status, err, retryAfter, attempt)
		if status == http.StatusTooManyRequests {
			if _, err := xiaolongbaoUploads.update(ctx, account, delay); err != nil {
				exchange.log("failed", " reason=upload_limiter")
				break
			}
		}
		if attempt >= 3 || delay <= 0 || delay > time.Minute {
			break
		}
		exchange.log("retry", fmt.Sprintf(" status=%d delay_ms=%d", status, delay.Milliseconds()))
		select {
		case <-ctx.Done():
			return assetReceipt{}, uploadFailure(502, "asset %d upload interrupted", index)
		case <-time.After(delay):
		}
	}
	return assetReceipt{}, uploadFailure(502, "asset %d upload failed or missing ID", index)
}

func (a *TaskAdaptor) uploadReference(client *http.Client, req *http.Request, auth string, exchange submitStage, xiaolongbao bool) (assetReceipt, int, string, error) {
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/json")
	ctx := req.Context()
	resp, err := client.Do(exchange.trace(req))
	if err != nil {
		exchange.result(ctx, resp, err)
		return assetReceipt{}, 0, "", err
	}
	defer resp.Body.Close()
	if requestID := resp.Header.Get("X-Request-Id"); xiaolongbao && validUploadRequestID(requestID) && !strings.Contains(requestID, strings.TrimPrefix(auth, "Bearer ")) {
		exchange.fields += " upstream_request_id=" + requestID
	}
	exchange.result(ctx, resp, nil)
	if resp.StatusCode/100 != 2 || xiaolongbao && resp.StatusCode != http.StatusCreated {
		exchange.log("failed", " reason=invalid_upload_response")
		return assetReceipt{}, resp.StatusCode, resp.Header.Get("Retry-After"), errors.New("invalid upload status")
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var body any
	if err != nil || len(data) > limit || common.Unmarshal(data, &body) != nil {
		exchange.log("failed", " reason="+submitReason(ctx, err, "invalid_upload_response"))
		if err == nil {
			err = errors.New("invalid upload response")
		}
		return assetReceipt{}, resp.StatusCode, resp.Header.Get("Retry-After"), err
	}
	var result assetReceipt
	err = a.plugin.Engine.CallInto(ctx, &result, "parseAssetUpload", map[string]any{"status": resp.StatusCode, "body": body})
	if err != nil {
		exchange.log("failed", " reason="+submitReason(ctx, err, "parse_upload"))
	}
	return result, resp.StatusCode, "", err
}

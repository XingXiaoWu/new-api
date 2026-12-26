package jsplugin

import (
	"bufio"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gabriel-vasile/mimetype"
	"github.com/gin-gonic/gin"
)

// Scan the replayable multipart stream rather than iterating form.File (a map).
// The first pass validates every file before any side effect; the second streams
// the same bytes in wire order only after the host has reserved quota.
func xiaolongbaoFiles(c *gin.Context, upload func(int, io.Reader) error) ([]map[string]any, error) {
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
		if upload != nil {
			if err := upload(len(files), part); err != nil {
				return nil, err
			}
			files = append(files, nil)
			continue
		}
		data := bufio.NewReader(part)
		prefix, _ := data.Peek(4096)
		media := mimetype.Detect(prefix).String()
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
			if part.Header.Get("Content-Type") == "audio/webm" || strings.HasSuffix(strings.ToLower(part.FileName()), ".weba") {
				media = "audio/webm"
			}
		case "application/octet-stream":
			if len(prefix) > 2 && prefix[0] == 0xff && prefix[1]&0xf6 == 0xf0 {
				media = "audio/aac"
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

func (a *TaskAdaptor) uploadXiaolongbaoFiles(c *gin.Context, info *relaycommon.RelayInfo, descriptor *requestDescriptor) error {
	body, ok := descriptor.Body.(map[string]any)
	if descriptor.BodyText != nil {
		if err := common.Unmarshal(descriptor.BodyText, &body); err != nil {
			return err
		}
	} else if !ok {
		return errors.New("invalid generation body")
	}
	if body["asset_ids"] != nil {
		return errors.New("duplicate assets")
	}
	client, err := service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, a.channelSetting())
	if err != nil {
		return err
	}
	sender := *client
	sender.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ids := make([]string, 0, len(a.files))
	_, err = xiaolongbaoFiles(c, func(i int, r io.Reader) error {
		if i >= len(a.files) {
			return errors.New("inconsistent file count")
		}
		file := a.files[i]
		target := strings.TrimRight(info.ChannelBaseUrl, "/") + "/v1/assets?type=" + url.QueryEscape(file["mimeType"].(string))
		req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, target, r)
		if err != nil {
			return err
		}
		req.ContentLength = file["size"].(int64)
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Authorization", descriptor.Headers["Authorization"])
		applyTaskCredential(a.credential, req.URL, req.Header)
		resp, err := sender.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		var result struct {
			ID    string `json:"id"`
			Error any    `json:"error"`
		}
		if resp.StatusCode != http.StatusCreated || common.DecodeJson(io.LimitReader(resp.Body, 64<<10), &result) != nil || strings.TrimSpace(result.ID) == "" || result.Error != nil {
			return errors.New("reference upload rejected")
		}
		ids = append(ids, result.ID)
		return nil
	})
	if err != nil {
		return err
	}
	if len(ids) != len(a.files) {
		return errors.New("inconsistent file count")
	}
	body["asset_ids"] = ids
	descriptor.Body, descriptor.BodyText = body, nil
	a.files = nil
	return nil
}

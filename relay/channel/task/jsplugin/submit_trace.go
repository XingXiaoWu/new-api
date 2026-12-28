package jsplugin

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// Keep diagnostics independent of request/response payloads and transport errors:
// even an error string may contain a signed URL or credentials.
type submitStage struct {
	logCtx  context.Context
	started time.Time
	fields  string
}

func (a *TaskAdaptor) startStage(c *gin.Context, info *relaycommon.RelayInfo, stage, details string) submitStage {
	s := submitStage{
		logCtx:  context.WithValue(context.Background(), common.RequestIdKey, c.GetString(common.RequestIdKey)),
		started: time.Now(),
		fields:  fmt.Sprintf("stage=%s plugin=%q channel_id=%d attempt=%d%s", stage, a.plugin.Meta.Key, info.GetChannelID(), info.RetryIndex+1, details),
	}
	s.log("start", "")
	return s
}

func (s submitStage) log(event, details string) {
	logger.LogInfo(s.logCtx, common.LogText("task_plugin subsystem=submit %s event=%s elapsed_ms=%d%s",
		s.fields, event, time.Since(s.started).Milliseconds(), details))
}

func submitReason(ctx context.Context, err error, fallback string) string {
	var timeout net.Error
	switch {
	case errors.Is(err, context.Canceled) || ctx.Err() == context.Canceled:
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded:
		return "deadline_exceeded"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	}
	return fallback
}

// A trace callback may run after Do returns. Capture only the immutable stage
// with a detached request ID, never the pooled Gin context. A local write
// is not proof of acceptance and may happen more than once on transport retries.
func (s submitStage) trace(req *http.Request) *http.Request {
	trace := &httptrace.ClientTrace{WroteRequest: func(w httptrace.WroteRequestInfo) {
		if w.Err != nil {
			s.log("write_failed", "")
			return
		}
		s.log("request_written", "")
	}}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
}

func (s submitStage) result(ctx context.Context, resp *http.Response, err error) {
	if err != nil || resp == nil {
		s.log("failed", " reason="+submitReason(ctx, err, "request_error"))
		return
	}
	s.log("response_headers", fmt.Sprintf(" status=%d", resp.StatusCode))
}

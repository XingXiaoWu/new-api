package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
)

func GetChannelModelSyncSchedule(c *gin.Context) { channelModelSyncSchedule(c, false) }
func SetChannelModelSyncSchedule(c *gin.Context) { channelModelSyncSchedule(c, true) }

func channelModelSyncSchedule(c *gin.Context, save bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}
	ctx := c.Request.Context()
	ch, settings, err := modelSyncChannel(id)
	if err != nil {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}
	schedule, err := model.GetChannelModelSyncSchedule(ctx, ch, settings.TaskPluginKey)
	if err != nil {
		common.ApiErrorT(c, "Failed to update channel")
		return
	}
	if save {
		var input struct {
			Enabled         *bool `json:"enabled"`
			IntervalMinutes int   `json:"interval_minutes"`
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
		if err != nil || common.Unmarshal(body, &input) != nil || input.Enabled == nil || input.IntervalMinutes < 1 || input.IntervalMinutes > model.MaxModelSyncIntervalMinutes {
			common.ApiErrorT(c, "Invalid request")
			return
		}
		if *input.Enabled {
			plugin, ok := jsplugin.DefaultRegistry.Generation().Get(settings.TaskPluginKey)
			if !ok || !model.SupportsModelSync(ctx, plugin) {
				common.ApiErrorT(c, "Invalid request")
				return
			}
		}
		schedule.Enabled, schedule.IntervalMinutes = *input.Enabled, input.IntervalMinutes
		if err := schedule.Save(ctx); err != nil {
			common.ApiErrorT(c, "Failed to update channel")
			return
		}
	}
	common.ApiSuccess(c, schedule)
}

type channelModelSyncHandler struct{}

func (channelModelSyncHandler) Type() string            { return model.SystemTaskTypeChannelModelSync }
func (channelModelSyncHandler) NewPayload() any         { return nil }
func (channelModelSyncHandler) Interval() time.Duration { return 15 * time.Second }
func (channelModelSyncHandler) Enabled() bool {
	rows, err := model.DueChannelModelSyncs(context.Background(), 1)
	if err != nil {
		common.SysLog(common.LogText("model sync schedule query failed: %v", err))
	}
	return len(rows) > 0
}

func (channelModelSyncHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	rows, err := model.DueChannelModelSyncs(ctx, 100)
	failed := []int{}
	for _, s := range rows {
		if ctx.Err() != nil {
			err = ctx.Err()
			break
		}
		if runScheduledModelSync(ctx, s) != nil {
			failed = append(failed, s.ChannelID)
		}
	}
	status := model.SystemTaskStatusSucceeded
	if err != nil || len(failed) > 0 {
		status = model.SystemTaskStatusFailed
		err = errors.New("scheduled channel model sync failed")
	}
	finishSystemTaskHandler(task, runnerID, status, map[string]any{"failed_channel_ids": failed, "channel_count": len(rows)}, err)
}

func runScheduledModelSync(parent context.Context, s model.ChannelModelSyncSchedule) error {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	claimed, err := s.Claim(ctx)
	if err != nil || !claimed {
		return err
	}
	ch, settings, err := modelSyncChannel(s.ChannelID)
	if err != nil {
		return err
	}
	if ch.Status != common.ChannelStatusEnabled || ch.CreatedTime != s.ChannelCreatedAt || settings.TaskPluginKey != s.PluginKey {
		return nil
	}
	plan, err := collectModelCatalog(ctx, ch, settings)
	if err != nil {
		return err
	}
	return plan.ApplyScheduled(ctx, s)
}

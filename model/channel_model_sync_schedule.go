package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const MaxModelSyncIntervalMinutes = 525600

// Keep automatic application separate from ordinary channel edits and copies.
type ChannelModelSyncSchedule struct {
	ChannelID        int    `gorm:"primaryKey;autoIncrement:false" json:"-"`
	ChannelCreatedAt int64  `gorm:"not null" json:"-"`
	PluginKey        string `gorm:"size:128;not null" json:"-"`
	Enabled          bool   `gorm:"not null" json:"enabled"`
	IntervalMinutes  int    `gorm:"not null" json:"interval_minutes"`
	NextRunAt        int64  `gorm:"index;not null" json:"-"`
}

func (s ChannelModelSyncSchedule) matches(ch *Channel, key string) bool {
	return s.ChannelID == ch.Id && s.ChannelCreatedAt == ch.CreatedTime && s.PluginKey == key
}

func GetChannelModelSyncSchedule(ctx context.Context, ch *Channel, key string) (ChannelModelSyncSchedule, error) {
	var s ChannelModelSyncSchedule
	result := DB.WithContext(ctx).Where("channel_id = ?", ch.Id).Limit(1).Find(&s)
	if !s.matches(ch, key) {
		s = ChannelModelSyncSchedule{ChannelID: ch.Id, ChannelCreatedAt: ch.CreatedTime, PluginKey: key, IntervalMinutes: 60}
	}
	return s, result.Error
}

func (s *ChannelModelSyncSchedule) Save(ctx context.Context) error {
	if s.IntervalMinutes < 1 || s.IntervalMinutes > MaxModelSyncIntervalMinutes {
		return gorm.ErrInvalidData
	}
	s.NextRunAt = 0
	if s.Enabled {
		s.NextRunAt = common.GetTimestamp() + int64(s.IntervalMinutes)*60
	}
	return DB.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Create(s).Error
}

func DueChannelModelSyncs(ctx context.Context, limit int) ([]ChannelModelSyncSchedule, error) {
	var rows []ChannelModelSyncSchedule
	active := DB.Model(&Channel{}).Select("id").Where("status = ? AND type = ?", common.ChannelStatusEnabled, constant.ChannelTypeTaskPlugin)
	err := DB.WithContext(ctx).Where("enabled = ? AND next_run_at > 0 AND next_run_at <= ? AND channel_id IN (?)", true, common.GetTimestamp(), active).Order("next_run_at, channel_id").Limit(limit).Find(&rows).Error
	return rows, err
}

// Advance before doing network I/O, so failures also wait a full interval.
func (s *ChannelModelSyncSchedule) Claim(ctx context.Context) (bool, error) {
	now := common.GetTimestamp()
	if !s.Enabled || s.NextRunAt <= 0 || s.NextRunAt > now {
		return false, nil
	}
	next := now + int64(s.IntervalMinutes)*60
	result := DB.WithContext(ctx).Model(&ChannelModelSyncSchedule{}).Where("channel_id = ? AND channel_created_at = ? AND plugin_key = ? AND enabled = ? AND next_run_at = ? AND interval_minutes = ?", s.ChannelID, s.ChannelCreatedAt, s.PluginKey, true, s.NextRunAt, s.IntervalMinutes).Update("next_run_at", next)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 1 {
		s.NextRunAt = next
		return true, nil
	}
	return false, nil
}

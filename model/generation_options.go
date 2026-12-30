package model

import (
	"slices"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
)

// GenerationOptions is the public subset of a confirmed task model. Never
// forward a plugin's raw catalog or an opaque JSON object to model consumers.
type GenerationOptions struct {
	Type  string           `json:"type"`
	Modes []GenerationMode `json:"modes"`
}

type GenerationMode struct {
	ID                string           `json:"id"`
	Resolutions       []string         `json:"resolutions,omitempty"`
	DefaultResolution string           `json:"default_resolution,omitempty"`
	AspectRatios      []string         `json:"aspect_ratios,omitempty"`
	Durations         map[string][]int `json:"durations,omitempty"`
}

// Valid checks the wire contract, not vendor rules. In particular, duration
// keys and defaults must refer to choices in the same mode.
func (o *GenerationOptions) Valid(allow func(string) bool) bool {
	if o.Type != "image" && o.Type != "video" {
		return false
	}
	seen := make(map[string]bool)
	hasChoices := false
	for _, m := range o.Modes {
		if seen[m.ID] || m.DefaultResolution != "" && !slices.Contains(m.Resolutions, m.DefaultResolution) {
			return false
		}
		seen[m.ID] = true
		for _, values := range [][]string{{m.ID}, m.Resolutions, m.AspectRatios} {
			for _, value := range values {
				if value == "" || len(value) > 128 || value != strings.TrimSpace(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 || allow != nil && !allow(value) {
					return false
				}
			}
		}
		for res, seconds := range m.Durations {
			if o.Type != "video" || !slices.Contains(m.Resolutions, res) || len(seconds) == 0 || slices.ContainsFunc(seconds, func(n int) bool { return n <= 0 }) {
				return false
			}
		}
		hasChoices = hasChoices || len(m.Resolutions) > 0 || len(m.AspectRatios) > 0
	}
	return hasChoices
}

type boundGenerationOptions struct {
	channelID int
	options   *GenerationOptions
}

// ModelGenerationOptions only decorates names already authorized for the
// caller. Across auto groups and fallback routes every enabled source must be
// the confirmed channel, even if another channel has a lower priority.
func ModelGenerationOptions(names, groups []string) map[string]*GenerationOptions {
	if len(names) == 0 || len(groups) == 0 {
		return nil
	}
	bindings := loadFreshTaskAliasView(jsplugin.DefaultRegistry.Generation()).generationOptions
	var candidates []string
	for _, name := range names {
		if _, ok := bindings[name]; ok {
			candidates = append(candidates, name)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	var rows []Ability
	err := DB.Table("abilities").Select("abilities.model, abilities.channel_id, abilities."+commonGroupCol).
		Joins("JOIN channels ON channels.id = abilities.channel_id").
		Where("abilities."+commonGroupCol+" IN ? AND abilities.model IN ? AND abilities.enabled = ? AND channels.status = ?", groups, candidates, true, common.ChannelStatusEnabled).
		Scan(&rows).Error
	if err != nil {
		return nil
	}
	result := make(map[string]*GenerationOptions)
	for _, row := range rows {
		if !slices.Contains(groups, row.Group) {
			continue
		}
		binding, ok := bindings[row.Model]
		if !ok {
			continue
		}
		if binding.channelID != row.ChannelId {
			result[row.Model] = nil
		} else if _, seen := result[row.Model]; !seen {
			result[row.Model] = binding.options
		}
	}
	return result
}

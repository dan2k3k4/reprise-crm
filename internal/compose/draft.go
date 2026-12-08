package compose

import (
	"context"
	"fmt"
	"strings"

	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// Settings are the user's drafting preferences, kept in the store.
type Settings struct {
	Agent        string `json:"agent"`        // AI command, e.g. "claude -p"; "" = auto-detect
	Samples      string `json:"samples"`      // the user's own past messages
	Instructions string `json:"instructions"` // added to every prompt
}

var settingKeys = [...]string{"agent", "samples", "instructions"}

func (s *Settings) fields() [3]*string { return [...]*string{&s.Agent, &s.Samples, &s.Instructions} }

// LoadSettings reads the drafting settings.
func LoadSettings(ctx context.Context, st *store.Store) (Settings, error) {
	var s Settings
	for i, ptr := range s.fields() {
		v, err := st.Setting(ctx, settingKeys[i])
		if err != nil {
			return s, err
		}
		*ptr = v
	}
	return s, nil
}

// SaveSettings stores the drafting settings.
func SaveSettings(ctx context.Context, st *store.Store, s Settings) error {
	s.Agent = strings.TrimSpace(s.Agent)
	for i, ptr := range s.fields() {
		if err := st.SetSetting(ctx, settingKeys[i], *ptr); err != nil {
			return err
		}
	}
	return nil
}

// AgentCommand is the configured AI command, or the first installed preset.
func (s *Settings) AgentCommand() string {
	if s.Agent != "" {
		return s.Agent
	}
	return Detect()
}

// Draft writes a draft for one contact with the user's AI tool and saves it as "drafted".
func Draft(ctx context.Context, st *store.Store, id int64, campaign, channel string) (store.Row, error) {
	row, err := st.Get(ctx, id, campaign)
	if err != nil {
		return row, err
	}
	camp, err := st.Campaign(ctx, campaign)
	if err != nil {
		return row, err
	}
	settings, err := LoadSettings(ctx, st)
	if err != nil {
		return row, err
	}
	if channel == "" {
		channel = Channel(&row, camp.Channel)
	}
	voice := Voice{Samples: settings.Samples, Instructions: settings.Instructions}
	text, err := Run(ctx, settings.AgentCommand(), Prompt(&row, channel, voice, camp.Brief))
	if err != nil {
		return row, fmt.Errorf("draft for %s: %w", row.Name(), err)
	}
	status := "drafted"
	return st.SaveMessage(ctx, id, campaign, store.Message{Channel: &channel, Draft: &text, Status: &status})
}

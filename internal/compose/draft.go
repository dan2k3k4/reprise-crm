package compose

import (
	"context"
	"fmt"
	"strings"

	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// Settings are the user's drafting preferences, kept in the store.
type Settings struct {
	Agent        string `json:"agent"`         // AI command, e.g. "claude -p"; "" = auto-detect
	Samples      string `json:"samples"`       // the user's own past messages
	Instructions string `json:"instructions"`  // added to every prompt
	GmailAccount string `json:"gmail_account"` // the Gmail account emails open in, when signed in to several
}

var settingKeys = [...]string{"agent", "samples", "instructions", "gmail_account"}

func (s *Settings) fields() [4]*string {
	return [...]*string{&s.Agent, &s.Samples, &s.Instructions, &s.GmailAccount}
}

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
	s.GmailAccount = strings.TrimSpace(s.GmailAccount)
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

// Request is everything needed to write one draft: who it is for, how it is sent, and the prompt.
type Request struct {
	Row     store.Row `json:"contact"`
	Channel string    `json:"channel"`
	Prompt  string    `json:"prompt"`
	agent   string
}

// Prepare builds the prompt for one contact in a campaign. channel "" picks one for the contact.
func Prepare(ctx context.Context, st *store.Store, id int64, campaign, channel string) (Request, error) {
	row, err := st.Get(ctx, id, campaign)
	if err != nil {
		return Request{}, err
	}
	camp, err := st.Campaign(ctx, campaign)
	if err != nil {
		return Request{}, err
	}
	settings, err := LoadSettings(ctx, st)
	if err != nil {
		return Request{}, err
	}
	if channel == "" {
		channel = Channel(&row, camp.Channel)
	}
	voice := Voice{Samples: settings.Samples, Instructions: settings.Instructions}
	return Request{Row: row, Channel: channel, Prompt: Prompt(&row, channel, voice, camp.Brief), agent: settings.AgentCommand()}, nil
}

// Draft writes a draft for one contact with the user's AI tool and saves it as "drafted".
func Draft(ctx context.Context, st *store.Store, id int64, campaign, channel string) (store.Row, error) {
	req, err := Prepare(ctx, st, id, campaign, channel)
	if err != nil {
		return store.Row{}, err
	}
	text, err := Run(ctx, req.agent, req.Prompt)
	if err != nil {
		return req.Row, fmt.Errorf("draft for %s: %w", req.Row.Name(), err)
	}
	status := "drafted"
	return st.SaveMessage(ctx, id, campaign, store.Message{Channel: &req.Channel, Draft: &text, Status: &status})
}

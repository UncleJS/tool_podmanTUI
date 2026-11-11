// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package traefik

import "encoding/json"

// configFields is Config without its methods, for encoding/json.
type configFields Config

// configWire is the JSON form of Config: its exported fields plus the
// labels provider context, which AddLabels needs after the `podman unshare`
// helper has sent DiscoverFiles' result as JSON.
type configWire struct {
	configFields
	LabelsContext *labelCtx `json:"labelsContext,omitempty"`
}

// MarshalJSON encodes c with its labels provider context.
func (c Config) MarshalJSON() ([]byte, error) {
	return json.Marshal(configWire{configFields: configFields(c), LabelsContext: c.lp})
}

// UnmarshalJSON decodes what MarshalJSON produced.
func (c *Config) UnmarshalJSON(data []byte) error {
	var w configWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*c = Config(w.configFields)
	c.lp = w.LabelsContext
	return nil
}

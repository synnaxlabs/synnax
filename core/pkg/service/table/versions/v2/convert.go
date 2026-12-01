// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2

import (
	"cmp"
	"encoding/json/v2"
	"math"
	"slices"
	"strings"
	"unicode"

	color "github.com/synnaxlabs/x/color/versions/v0"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// opaqueConfigFields names cell config fields whose contents carry semantic keys (telem
// pipeline segment names) and must not be case-converted.
var opaqueConfigFields = set.New("props")

// normalizeConfigKeys converts a cell config payload's field keys from the camelCase
// the
// Console wrote verbatim to the snake_case wire form of the cell config union. Already
// snake_case input passes through unchanged, so the conversion is idempotent. Values
// under opaque fields are left untouched.
func normalizeConfigKeys(raw msgpack.EncodedJSON) msgpack.EncodedJSON {
	if raw == nil {
		return nil
	}
	out, _ := normalizeConfigValue(map[string]any(raw)).(map[string]any)
	return out
}

func normalizeConfigValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			nk := camelToSnakeKey(k)
			if opaqueConfigFields.Contains(nk) {
				out[nk] = val
				continue
			}
			out[nk] = normalizeConfigValue(val)
		}
		return out
	case []any:
		for i := range t {
			t[i] = normalizeConfigValue(t[i])
		}
		return t
	default:
		return v
	}
}

// camelToSnakeKey converts a camelCase identifier to snake_case, leaving already
// snake_case identifiers unchanged.
func camelToSnakeKey(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// legacyStop is a gradient stop of a legacy redline, positioned in [0, 1] across the
// redline's bounds.
type legacyStop struct {
	Key      string  `json:"key"`
	Color    any     `json:"color"`
	Position float64 `json:"position"`
}

// legacyRedline is the redline Consoles before v2 stored.
type legacyRedline struct {
	Bounds *struct {
		Lower float64 `json:"lower"`
		Upper float64 `json:"upper"`
	} `json:"bounds"`
	Gradient []legacyStop `json:"gradient"`
}

// bandRedline rewrites a value cell's legacy redline into threshold bands, in place on
// the normalized wire map. Each stop becomes a band at its position scaled across the
// bounds. The bands interpolate and the lowest stop's color becomes the background, so
// every value keeps the fill the legacy renderer painted.
func bandRedline(cfg map[string]any) error {
	if cfg["variant"] != "value" {
		return nil
	}
	raw, ok := cfg["redline"]
	if !ok {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	var old legacyRedline
	if err = json.Unmarshal(b, &old); err != nil {
		return errors.Wrap(err, "invalid redline")
	}
	lower, upper := 0.0, 1.0
	if b := old.Bounds; b != nil {
		// The legacy renderer swapped reversed bounds before it scaled.
		lower, upper = min(b.Lower, b.Upper), max(b.Lower, b.Upper)
	}
	bands := make([]any, len(old.Gradient))
	for i, stop := range old.Gradient {
		bands[i] = map[string]any{
			"key":       stop.Key,
			"threshold": lower + stop.Position*(upper-lower),
			"color":     stop.Color,
		}
	}
	redline := map[string]any{"bands": bands}
	if len(old.Gradient) > 0 {
		redline["smooth"] = true
		lowest := slices.MinFunc(old.Gradient, func(a, b legacyStop) int {
			return cmp.Compare(a.Position, b.Position)
		})
		if !isZeroColor(lowest.Color) {
			cfg["background_color"] = lowest.Color
		}
	}
	cfg["redline"] = redline
	return nil
}

// zeroColorOpaqueFields names fields whose colors are required and so must keep a zero
// value, alongside the fields already excluded from normalization.
var zeroColorOpaqueFields = set.New("bands")

// stripZeroColors deletes every color-valued field holding the zero color. Consoles
// before v2 stored transparent black for an unchosen color; v2 stores nothing, so the
// theme picks the color instead. Redline bands and opaque fields are left alone.
func stripZeroColors(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if opaqueConfigFields.Contains(k) || zeroColorOpaqueFields.Contains(k) {
				continue
			}
			if strings.HasSuffix(k, "color") {
				if isZeroColor(val) {
					delete(t, k)
				}
				continue
			}
			stripZeroColors(val)
		}
	case []any:
		for _, item := range t {
			stripZeroColors(item)
		}
	}
}

// isZeroColor reports whether v decodes as the zero color in any stored encoding.
func isZeroColor(v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	var c color.Color
	if err := json.Unmarshal(b, &c); err != nil {
		return false
	}
	return c == color.Color{}
}

// legacyAligns maps the x-location alignment values the pre-typed text cell schema
// declared onto the flex alignments the alignment form control has always written.
var legacyAligns = map[string]string{"left": "start", "right": "end"}

// legacyWeights maps named CSS font weights onto the numeric weights the weight form
// control writes.
var legacyWeights = map[string]float64{
	"lighter": 300,
	"normal":  400,
	"bold":    700,
	"bolder":  700,
}

// extractLegacyArgs rewrites a stored cell config's legacy fields into the semantic
// arguments the schema now declares, in place on the normalized wire map. Value cells
// extract their channel, rolling average, precision, and notation from the stored telem
// pipeline spec; a zero channel (the legacy unset default) produces no argument. Spec
// fields are removed regardless so the entry decodes under the args-based schema. Text
// cells map legacy x-location alignments and named font weights onto their typed
// counterparts.
func extractLegacyArgs(cfg map[string]any) {
	variant := variantOf(cfg)
	switch variant {
	case "value":
		if ch, ok := segProp(cfg["telem"], "valueStream", "channel"); ok {
			cfg["channel"] = ch
		}
		if w, ok := segProp(cfg["telem"], "rollingAverage", "windowSize"); ok {
			cfg["rolling_average"] = floorWindow(w)
		}
		if p, ok := segProp(cfg["telem"], "stringifier", "precision"); ok {
			cfg["precision"] = truncPrecision(p)
		}
		if n, ok := segProp(cfg["telem"], "stringifier", "notation"); ok {
			cfg["notation"] = n
		}
		delete(cfg, "telem")
	case "text":
		if a, ok := cfg["align"].(string); ok {
			if mapped, ok := legacyAligns[a]; ok {
				cfg["align"] = mapped
			}
		}
		if w, ok := cfg["weight"].(string); ok {
			if mapped, ok := legacyWeights[w]; ok {
				cfg["weight"] = mapped
			}
		}
	}
}

// truncPrecision truncates a stored decimal-place count to a whole number, as the
// Console's toFixed call did. The pre-typed schema held it as a float, so a fractional
// value would fail to decode into the typed int and degrade the whole cell.
func truncPrecision(v any) any {
	switch t := v.(type) {
	case float64:
		return int64(math.Trunc(t))
	case float32:
		return int64(math.Trunc(float64(t)))
	}
	return v
}

// floorWindow rounds a stored averaging window down to a whole sample count. The
// Console's numeric input stored a typed fraction unrounded, and its window held the
// floor of that many samples.
func floorWindow(v any) any {
	switch t := v.(type) {
	case float64:
		return int64(math.Floor(t))
	case float32:
		return int64(math.Floor(float64(t)))
	}
	return v
}

// segProp reads a property from a named segment of a stored pipeline spec, reporting
// false when any layer is missing or the value is a zero channel.
func segProp(spec any, segment, prop string) (any, bool) {
	m, ok := spec.(map[string]any)
	if !ok {
		return nil, false
	}
	props, ok := m["props"].(map[string]any)
	if !ok {
		return nil, false
	}
	segments, ok := props["segments"].(map[string]any)
	if !ok {
		// Single-segment pipelines store the spec at the top level.
		segments = map[string]any{segment: m}
	}
	seg, ok := segments[segment].(map[string]any)
	if !ok {
		return nil, false
	}
	segProps, ok := seg["props"].(map[string]any)
	if !ok {
		return nil, false
	}
	v, ok := segProps[prop]
	if !ok {
		return nil, false
	}
	if prop == "channel" {
		if n, isNum := v.(float64); isNum && n == 0 {
			return nil, false
		}
	}
	return v, true
}

// colorRenames maps each cell variant's legacy color fields to the fields named for the
// part they paint.
var colorRenames = map[string]map[string]string{
	"text":  {"background_color": "fill_color"},
	"value": {"background_color": "fill_color", "color": "text_color"},
}

// renameColors rewrites a cell's legacy color fields to the names of the parts they
// paint, in place on the normalized wire map.
func renameColors(cfg map[string]any) {
	variant := variantOf(cfg)
	for from, to := range colorRenames[variant] {
		if val, ok := cfg[from]; ok {
			delete(cfg, from)
			cfg[to] = val
		}
	}
}

// variantOf returns the variant of a cell config, or the empty string when it has none.
func variantOf(cfg map[string]any) string {
	if variant, ok := cfg["variant"].(string); ok {
		return variant
	}
	return ""
}

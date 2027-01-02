// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ingest

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	typev1 "github.com/sift-stack/sift/go/gen/sift/common/type/v1"
	ingestionconfigsv2 "github.com/sift-stack/sift/go/gen/sift/ingestion_configs/v2"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// maxNameLength is the longest channel or flow name Sift accepts.
const maxNameLength = 255

var dataTypes = map[telem.DataType]typev1.ChannelDataType{
	telem.Float64T:   typev1.ChannelDataType_CHANNEL_DATA_TYPE_DOUBLE,
	telem.Float32T:   typev1.ChannelDataType_CHANNEL_DATA_TYPE_FLOAT,
	telem.Int8T:      typev1.ChannelDataType_CHANNEL_DATA_TYPE_INT_32,
	telem.Int16T:     typev1.ChannelDataType_CHANNEL_DATA_TYPE_INT_32,
	telem.Int32T:     typev1.ChannelDataType_CHANNEL_DATA_TYPE_INT_32,
	telem.Int64T:     typev1.ChannelDataType_CHANNEL_DATA_TYPE_INT_64,
	telem.TimestampT: typev1.ChannelDataType_CHANNEL_DATA_TYPE_INT_64,
	telem.Uint8T:     typev1.ChannelDataType_CHANNEL_DATA_TYPE_UINT_32,
	telem.Uint16T:    typev1.ChannelDataType_CHANNEL_DATA_TYPE_UINT_32,
	telem.Uint32T:    typev1.ChannelDataType_CHANNEL_DATA_TYPE_UINT_32,
	telem.Uint64T:    typev1.ChannelDataType_CHANNEL_DATA_TYPE_UINT_64,
	telem.BooleanT:   typev1.ChannelDataType_CHANNEL_DATA_TYPE_BOOL,
	telem.StringT:    typev1.ChannelDataType_CHANNEL_DATA_TYPE_STRING,
	telem.JSONT:      typev1.ChannelDataType_CHANNEL_DATA_TYPE_STRING,
	telem.UUIDT:      typev1.ChannelDataType_CHANNEL_DATA_TYPE_STRING,
	telem.BytesT:     typev1.ChannelDataType_CHANNEL_DATA_TYPE_BYTES,
}

// flow is the Sift flow for channels whose samples are on one clock. Sift maps each
// value of a request to a channel by its position in channels.
type flow struct {
	// name is the name of the flow in Sift.
	name     string
	channels []channel.Channel
}

func (f flow) config() *ingestionconfigsv2.FlowConfig {
	cfg := &ingestionconfigsv2.FlowConfig{
		Name:     f.name,
		Channels: make([]*ingestionconfigsv2.ChannelConfig, len(f.channels)),
	}
	for i, ch := range f.channels {
		cfg.Channels[i] = &ingestionconfigsv2.ChannelConfig{
			Name:     ch.Handle,
			DataType: dataTypes[ch.DataType],
			Unit:     laterUnit(ch),
		}
	}
	return cfg
}

// laterUnit returns the unit of ch, or "" while ch is in its first one. Sift documents
// that data goes to the same channel only while its name, data type, and unit stay the
// same, so a channel that gets its first unit must not state it.
func laterUnit(ch channel.Channel) string {
	if channel.IsFirstUnit(ch, ch.Unit) {
		return ""
	}
	return ch.UnitText()
}

// buildFlows returns one flow for each of groups, named after its first channel. The
// channels of a flow, and the flows, are in the order of their keys, so that equal
// groups give equal flows.
func buildFlows(channels []channel.Channel, groups []channel.Keys) []flow {
	byKey := make(map[channel.Key]channel.Channel, len(channels))
	for _, ch := range channels {
		byKey[ch.Key()] = ch
	}
	flows := make([]flow, len(groups))
	for i, keys := range groups {
		f := flow{channels: make([]channel.Channel, len(keys))}
		for j, key := range keys {
			f.channels[j] = byKey[key]
		}
		sortChannels(f.channels)
		f.name = f.channels[0].Handle
		flows[i] = f
	}
	slices.SortFunc(flows, func(a, b flow) int {
		return cmp.Compare(a.channels[0].Key(), b.channels[0].Key())
	})
	return flows
}

// starts returns the position of each channel of flows: its own in from, else start.
func starts(flows []flow, from Positions, start telem.TimeStamp) Positions {
	p := make(Positions)
	for _, f := range flows {
		for _, ch := range f.channels {
			pos, ok := from[ch.Key()]
			if !ok {
				pos = start
			}
			p[ch.Key()] = pos
		}
	}
	return p
}

func sortChannels(channels []channel.Channel) {
	slices.SortFunc(channels, func(a, b channel.Channel) int {
		return cmp.Compare(a.Key(), b.Key())
	})
}

// widen sets the data type of each channel of flows to the one type that holds its
// declared type and the type of each of its stored samples in tr, by telem.Widen, once
// units has converted them. A channel whose time in since is before tr starts there
// instead. widen leaves out each channel that has no such type, such as one with text
// and numbers, each channel with samples that do not convert to its unit, and each flow
// that then has no channel. It returns a validation error that names each channel left
// out, and returns that error as err when no flow is left.
func widen(
	ctx context.Context,
	svc *channel.Service,
	units *framer.UnitReader,
	flows []flow,
	tr telem.TimeRange,
	since Positions,
) (widened []flow, dropped []error, err error) {
	widened = make([]flow, 0, len(flows))
	for _, f := range flows {
		kept := make([]channel.Channel, 0, len(f.channels))
		for _, ch := range f.channels {
			sent := tr
			sent.Start = min(sent.Start, since[ch.Key()])
			stored, mixed, err := storedTypes(ctx, svc, units, ch.Key(), sent)
			if err != nil {
				return nil, nil, err
			}
			if len(mixed) > 0 {
				dropped = append(dropped, validate.Errorf("%s", mixed[0].Error()))
				continue
			}
			dt, ok := ch.DataType, true
			for _, t := range stored {
				if dt, err = telem.Widen(dt, t); err != nil {
					ok = false
					break
				}
			}
			if _, storable := dataTypes[dt]; !ok || !storable {
				dropped = append(dropped, validate.Errorf(
					"channel %s holds samples of the data types %s, which Sift "+
						"cannot take as one type",
					ch.Handle,
					typeList(ch.DataType, stored),
				))
				continue
			}
			ch.DataType = dt
			kept = append(kept, ch)
		}
		if len(kept) > 0 {
			f.channels = kept
			widened = append(widened, f)
		}
	}
	if len(widened) == 0 {
		return nil, nil, errors.Join(dropped...)
	}
	return widened, dropped, nil
}

// storedTypes returns the data types that the stored samples of key in tr have once
// units has converted them, and the units that do not convert.
func storedTypes(
	ctx context.Context,
	svc *channel.Service,
	units *framer.UnitReader,
	key channel.Key,
	tr telem.TimeRange,
) ([]telem.DataType, []framer.MixedUnitsError, error) {
	types, err := svc.DataTypes(ctx, key, tr)
	if err != nil {
		return nil, nil, err
	}
	stored, err := svc.StoredUnits(ctx, key, tr)
	if err != nil {
		return nil, nil, err
	}
	// A series with no samples converts as any other, and shows the type that it gets.
	fr := framer.Frame{}
	for _, dt := range types {
		for _, u := range stored {
			fr = fr.Append(key, telem.Series{DataType: dt, Unit: uint16(u)})
		}
	}
	fr, mixed, err := units.ConvertStrict(ctx, fr)
	if err != nil {
		return nil, nil, err
	}
	converted := make([]telem.DataType, 0, len(types))
	for _, s := range fr.Get(key).Series {
		if !slices.Contains(converted, s.DataType) {
			converted = append(converted, s.DataType)
		}
	}
	return converted, mixed, nil
}

// typeList returns declared and each type of stored that differs from it, joined by
// commas.
func typeList(declared telem.DataType, stored []telem.DataType) string {
	names := []string{string(declared)}
	for _, t := range stored {
		if !slices.Contains(names, string(t)) {
			names = append(names, string(t))
		}
	}
	return strings.Join(names, ", ")
}

func validateChannel(ch channel.Channel) error {
	_, storable := dataTypes[ch.DataType]
	var reason string
	switch {
	case ch.Virtual:
		reason = "is virtual, and the Core stores no data for virtual channels"
	case !storable:
		reason = fmt.Sprintf("has data type %s, which Sift cannot store", ch.DataType)
	default:
		return validateName(ch.Handle)
	}
	return validate.Errorf("channel %s %s", ch.Handle, reason)
}

func validateName(name string) error {
	if len(name) <= maxNameLength {
		return nil
	}
	return validate.Errorf(
		"channel %s has a name longer than the %d characters Sift allows",
		name,
		maxNameLength,
	)
}

// validateNames returns a validation error that holds the paths of two channels with
// one name, and the project of each. Sift knows a channel by its name alone, and
// folders and projects can hold equal names.
func validateNames(
	ctx context.Context,
	db *gorp.DB,
	channels []channel.Channel,
) error {
	byName := make(map[string]channel.Channel, len(channels))
	for _, ch := range channels {
		first, taken := byName[ch.Handle]
		if !taken {
			byName[ch.Handle] = ch
			continue
		}
		var texts []string
		if err := db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			paths, err := channel.Paths(ctx, snap, []channel.Channel{first, ch})
			if err != nil {
				return err
			}
			texts, err = channel.PlaceTexts(ctx, snap, nil, paths)
			return err
		}); err != nil {
			return err
		}
		return validate.Errorf(
			"channels %s and %s have one name, and Sift would store them as one "+
				"channel. Rename one of them, or send only one.",
			texts[0],
			texts[1],
		)
	}
	return nil
}

// clientKey returns the ingestion config key for flows on asset. Equal flows on the
// same asset give the same key, so the engine finds the config it made before.
func clientKey(asset string, flows []flow) string {
	h := sha256.New()
	write := func(s string) {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	write(asset)
	for _, f := range flows {
		write(f.name)
		for _, ch := range f.channels {
			write(ch.Handle)
			schema := string(ch.DataType)
			if unit := laterUnit(ch); unit != "" {
				schema += " " + unit
			}
			write(schema)
		}
	}
	return "synnax-" + hex.EncodeToString(h.Sum(nil))[:32]
}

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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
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

// flow is the Sift flow for the channels that share one index, or for every channel
// with no index. Sift maps each value of a request to a channel by its position in
// channels.
type flow struct {
	// index is the index of channels, or the zero channel for the channels with no
	// index.
	index channel.Channel
	// name is the name of the flow in Sift.
	name     string
	channels []channel.Channel
}

// timed reports whether f holds the channels with no index. Each series of such a
// channel takes its stamps from the series of its clock, and each channel has its own
// position.
func (f flow) timed() bool { return f.index.Key() == 0 }

// keys returns the keys the engine reads for the flow: the index first.
func (f flow) keys() channel.Keys {
	keys := make(channel.Keys, 0, len(f.channels)+1)
	if !f.timed() {
		keys = append(keys, f.index.Key())
	}
	for _, ch := range f.channels {
		keys = append(keys, ch.Key())
	}
	return keys
}

// positionKeys returns the keys that hold the positions of the flow.
func (f flow) positionKeys() channel.Keys {
	if f.timed() {
		return f.keys()
	}
	return channel.Keys{f.index.Key()}
}

func (f flow) config() *ingestionconfigsv2.FlowConfig {
	cfg := &ingestionconfigsv2.FlowConfig{
		Name:     f.name,
		Channels: make([]*ingestionconfigsv2.ChannelConfig, len(f.channels)),
	}
	for i, ch := range f.channels {
		cfg.Channels[i] = &ingestionconfigsv2.ChannelConfig{
			Name:     ch.Name,
			DataType: dataTypes[ch.DataType],
		}
	}
	return cfg
}

// buildFlows groups the data channels in channels into one flow per index, ordered by
// index key, then one flow for the channels with no index, named name or, when name is
// empty or the name of another flow, after its first channel. Each flow's channels are
// ordered by key. indexes holds the index channels of the data channels. It returns a
// validation error when Sift cannot take a channel or a flow name.
func buildFlows(channels, indexes []channel.Channel, name string) ([]flow, error) {
	byIndex := make(map[channel.Key]*flow)
	for _, idx := range indexes {
		byIndex[idx.Key()] = &flow{index: idx, name: idx.Name}
	}
	noIndex := &flow{}
	for _, ch := range channels {
		if ch.IsIndex {
			continue
		}
		if err := validateChannel(ch); err != nil {
			return nil, err
		}
		f := noIndex
		if ch.Index() != 0 {
			f = byIndex[ch.Index()]
		}
		f.channels = append(f.channels, ch)
	}
	flows := make([]flow, 0, len(byIndex)+1)
	for _, f := range byIndex {
		if len(f.channels) == 0 {
			continue
		}
		// Sift names each flow after its index.
		if err := validateName(f.index); err != nil {
			return nil, err
		}
		sortChannels(f.channels)
		flows = append(flows, *f)
	}
	slices.SortFunc(flows, func(a, b flow) int {
		return cmp.Compare(a.index.Key(), b.index.Key())
	})
	if len(noIndex.channels) > 0 {
		sortChannels(noIndex.channels)
		noIndex.name = name
		taken := slices.ContainsFunc(flows, func(f flow) bool {
			return f.name == name
		})
		if name == "" || taken {
			noIndex.name = noIndex.channels[0].Name
		}
		if len(noIndex.name) > maxNameLength {
			return nil, validate.Errorf(
				"flow %s has a name longer than the %d characters Sift allows",
				noIndex.name,
				maxNameLength,
			)
		}
		flows = append(flows, *noIndex)
	}
	if len(flows) == 0 {
		return nil, validate.Errorf("select at least one channel that is not an index")
	}
	return flows, nil
}

func sortChannels(channels []channel.Channel) {
	slices.SortFunc(channels, func(a, b channel.Channel) int {
		return cmp.Compare(a.Key(), b.Key())
	})
}

// widen sets the data type of each channel of flows to the one type that holds its
// declared type and the type of each of its stored samples in tr, by telem.Widen. A
// channel with an entry in since, for its key or its index, starts there instead when
// that is earlier. widen leaves out each channel that has no such type, such as one
// with text and numbers, and each flow that then has no channel, and returns a
// validation error that names each channel left out. It returns that error as err when
// no flow is left.
func widen(
	ctx context.Context,
	svc *channel.Service,
	flows []flow,
	tr telem.TimeRange,
	since map[channel.Key]telem.TimeStamp,
) (widened []flow, dropped []error, err error) {
	widened = make([]flow, 0, len(flows))
	for _, f := range flows {
		kept := make([]channel.Channel, 0, len(f.channels))
		for _, ch := range f.channels {
			sent := tr
			for _, key := range []channel.Key{ch.Key(), ch.Index()} {
				if s, ok := since[key]; ok {
					sent.Start = min(sent.Start, s)
				}
			}
			stored, err := svc.DataTypes(ctx, ch.Key(), sent)
			if err != nil {
				return nil, nil, err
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
					ch.Name,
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
		return validateName(ch)
	}
	return validate.Errorf("channel %s %s", ch.Name, reason)
}

func validateName(ch channel.Channel) error {
	if len(ch.Name) <= maxNameLength {
		return nil
	}
	return validate.Errorf(
		"channel %s has a name longer than the %d characters Sift allows",
		ch.Name,
		maxNameLength,
	)
}

// clientKey returns the ingestion config key for flows on asset. Equal flows on the
// same asset give the same key, so the engine finds the config it made before. The flow
// of the channels with no index comes last, so flows without it keep their key.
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
			write(ch.Name)
			write(string(ch.DataType))
		}
	}
	return "synnax-" + hex.EncodeToString(h.Sum(nil))[:32]
}

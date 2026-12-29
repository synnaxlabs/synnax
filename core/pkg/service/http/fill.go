// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"context"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// legacyRead is a frozen copy of the channels that the Console made for one path of a
// legacy HTTP device, by JSON pointer, with their time channel.
type legacyRead struct {
	Index    channel.Key            `json:"index"`
	Channels map[string]channel.Key `json:"channels"`
}

// legacyReads is a frozen copy of the read properties of a legacy HTTP device, by path.
type legacyReads struct {
	Read map[string]legacyRead `json:"read"`
}

// legacyWrites is a frozen copy of the write properties of a legacy HTTP device: the
// command channel of each path.
type legacyWrites struct {
	Write map[string]channel.Key `json:"write"`
}

// storedChannels holds the channels that the properties of a legacy device store.
type storedChannels struct {
	legacyReads
	legacyWrites
}

// addresses holds the paths that the stored tasks of each server name, and the pointers
// that they read at each path. A stored key that two addresses can stand for belongs to
// neither, also when they stand in two tasks.
type addresses map[server.Key]map[string]set.Set[string]

func (a addresses) add(dev *server.Key, path string, pointers ...string) {
	if dev == nil {
		return
	}
	if a[*dev] == nil {
		a[*dev] = make(map[string]set.Set[string])
	}
	if a[*dev][path] == nil {
		a[*dev][path] = make(set.Set[string])
	}
	a[*dev][path].Add(pointers...)
}

// channelFiller gives the entries of the stored tasks the channels that the properties
// of their legacy devices hold.
type channelFiller struct {
	config.Filler
	devices map[server.Key]storedChannels
	own     addresses
}

// legacyServers returns the HTTP devices of legacy.
func legacyServers(
	ctx context.Context,
	tx gorp.Tx,
	legacy *device.Service,
) ([]device.Device, error) {
	var rows []device.Device
	err := gorp.BindValues(
		legacy.NewRetrieve().
			Where(gorp.Match[device.Key, *device.Device](func(
				_ gorp.Context,
				d *device.Device,
			) (bool, error) {
				return strings.EqualFold(d.Make, "http"), nil
			})),
		&rows,
	).Exec(ctx, tx)
	return rows, err
}

// newChannelFiller returns the channelFiller of the HTTP devices of legacy. It leaves
// out the reads or the writes of a device that do not decode, with a warning.
func (s *Service) newChannelFiller(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	legacy *device.Service,
) (channelFiller, error) {
	devices, err := legacyServers(ctx, tx, legacy)
	if err != nil {
		return channelFiller{}, err
	}
	f := channelFiller{
		devices: make(map[server.Key]storedChannels, len(devices)),
		own:     make(addresses),
	}
	keys := make(set.Set[channel.Key])
	for _, d := range devices {
		p := storedChannels{
			legacyReads:  decodeStored[legacyReads](ins, d, "read"),
			legacyWrites: decodeStored[legacyWrites](ins, d, "write"),
		}
		f.devices[device.TypedKey(d.Key)] = p
		for _, r := range p.Read {
			keys.Add(lo.Values(r.Channels)...)
		}
		keys.Add(lo.Values(p.Write)...)
	}
	f.Filler, err = config.NewFiller(ctx, tx, s.cfg.Channel, keys)
	return f, err
}

// decodeStored returns the properties P of d. It drops them, with a warning that names
// kind, when they do not decode.
func decodeStored[P any](ins alamos.Instrumentation, d device.Device, kind string) P {
	var p, none P
	if err := d.Properties.Unmarshal(&p); err != nil {
		ins.L.Warn(
			"dropped the stored channels of an HTTP device that do not decode",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
			zap.String("kind", kind),
		)
		return none
	}
	return p
}

func pointersOf(ep v5.InlineEndpoint) []string {
	return lo.Map(ep.Fields, func(field v5.ReadField, _ int) string {
		return string(field.Pointer)
	})
}

// fillReads gives the staged fields of a read config of the device with key dev their
// channels. A field that gives the time of its endpoint takes none, since the lift
// finds the time without one.
func (f channelFiller) fillReads(dev *server.Key, eps []v5.InlineEndpoint) {
	if dev == nil {
		return
	}
	used := make(set.Set[channel.Key])
	for _, ep := range eps {
		for _, field := range ep.Fields {
			if !field.Disabled {
				used.Add(field.Channel)
			}
		}
	}
	own := f.own[*dev]
	reads := config.Mapped(f.devices[*dev].Read, set.New(lo.Keys(own)...))
	for _, ep := range eps {
		src := reads(ep.Path)
		channels := config.Mapped(src.Channels, own[ep.Path])
		for i := range ep.Fields {
			field := &ep.Fields[i]
			ch := channels(string(field.Pointer))
			if field.Key == ep.Index || ch == src.Index {
				continue
			}
			f.Take(&field.Channel, ch, codec.ChannelTypes(), field.Disabled, used)
		}
	}
}

// fillWrites gives the staged endpoints of cfg their command channels.
func (f channelFiller) fillWrites(cfg *WriteConfig, eps []v5.InlineWriteEndpoint) {
	if cfg.Device == nil {
		return
	}
	disabled := make(set.Set[string])
	for _, ep := range cfg.Endpoints {
		if ep.Disabled {
			disabled.Add(ep.Key)
		}
	}
	used := make(set.Set[channel.Key])
	for _, ep := range eps {
		if !disabled.Contains(ep.Key) {
			used.Add(ep.Channel.Channel)
		}
	}
	commands := config.Mapped(
		f.devices[*cfg.Device].Write, set.New(lo.Keys(f.own[*cfg.Device])...),
	)
	for i := range eps {
		ep := &eps[i]
		f.Take(
			&ep.Channel.Channel,
			commands(ep.Path),
			codec.ChannelTypes(),
			disabled.Contains(ep.Key),
			used,
		)
	}
}

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacyOpMode is a frozen copy of a sync mode that a 0.62 Core stores on a slave, with
// each time in nanoseconds.
type legacyOpMode struct {
	Name           string `json:"name"`
	AssignActivate uint16 `json:"assign_activate"`
	Sync0Cycle     int64  `json:"sync0_cycle"`
	Sync0Factor    int16  `json:"sync0_factor"`
	Sync0Shift     int64  `json:"sync0_shift"`
	Sync1Factor    int16  `json:"sync1_factor"`
	Sync1Shift     int64  `json:"sync1_shift"`
}

type legacyOpModeChoice struct {
	Index          uint16 `json:"index"`
	AssignActivate uint16 `json:"assign_activate"`
	Sync0Cycle     int64  `json:"sync0_cycle"`
	Sync1Cycle     int64  `json:"sync1_cycle"`
}

type legacyReadBinding struct {
	Index      uint16      `json:"index"`
	SubIndex   uint8       `json:"sub_index"`
	Scaled     bool        `json:"scaled"`
	Calibrated bool        `json:"calibrated"`
	Channel    channel.Key `json:"channel"`
}

type legacyWriteBinding struct {
	Index    uint16      `json:"index"`
	SubIndex uint8       `json:"sub_index"`
	Command  channel.Key `json:"command"`
	State    channel.Key `json:"state"`
}

// legacyChannels holds the bindings of a slave as a list, or as a map keyed by entry
// address with an optional prefix.
type legacyChannels struct {
	Channels jsontext.Value `json:"channels"`
}

var (
	readKey  = regexp.MustCompile(`^(scaled_)?(\d+)_(\d+)$`)
	writeKey = regexp.MustCompile(`^(state_)?(\d+)_(\d+)$`)
)

// bindingMap decodes the map form of channels, calling add with the entry address of
// each key that pattern matches and whether the key has its prefix.
func bindingMap(
	channels jsontext.Value,
	pattern *regexp.Regexp,
	add func(index uint16, subIndex uint8, prefixed bool, ch channel.Key),
) error {
	var m map[string]channel.Key
	if err := json.Unmarshal(channels, &m); err != nil {
		return err
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		match := pattern.FindStringSubmatch(k)
		if match == nil {
			continue
		}
		index, err := strconv.ParseUint(match[2], 10, 16)
		if err != nil {
			continue
		}
		sub, err := strconv.ParseUint(match[3], 10, 8)
		if err != nil {
			continue
		}
		add(uint16(index), uint8(sub), match[1] != "", m[k])
	}
	return nil
}

func (c legacyChannels) reads() ([]legacyReadBinding, error) {
	var out []legacyReadBinding
	if len(c.Channels) == 0 || c.Channels.Kind() == 'n' {
		return nil, nil
	}
	if c.Channels.Kind() == '[' {
		return out, json.Unmarshal(c.Channels, &out)
	}
	return out, bindingMap(c.Channels, readKey, func(
		index uint16, sub uint8, scaled bool, ch channel.Key,
	) {
		out = append(out, legacyReadBinding{
			Index: index, SubIndex: sub, Scaled: scaled, Channel: ch,
		})
	})
}

func (c legacyChannels) writes() ([]legacyWriteBinding, error) {
	var out []legacyWriteBinding
	if len(c.Channels) == 0 || c.Channels.Kind() == 'n' {
		return nil, nil
	}
	if c.Channels.Kind() == '[' {
		return out, json.Unmarshal(c.Channels, &out)
	}
	return out, bindingMap(c.Channels, writeKey, func(
		index uint16, sub uint8, state bool, ch channel.Key,
	) {
		i := slices.IndexFunc(out, func(b legacyWriteBinding) bool {
			return b.Index == index && b.SubIndex == sub
		})
		if i < 0 {
			out = append(out, legacyWriteBinding{Index: index, SubIndex: sub})
			i = len(out) - 1
		}
		if state {
			out[i].State = ch
		} else {
			out[i].Command = ch
		}
	})
}

// span returns ns nanoseconds as a span, or nil when ns is 0.
func span(ns int64) *telem.TimeSpan {
	if ns == 0 {
		return nil
	}
	return new(telem.TimeSpan(ns))
}

// configure sets the op modes, startup parameters, and indexes of next from the legacy
// slave r. It drops an op mode choice with a SYNC cycle that is negative or does not
// fit in uint32 nanoseconds, and a startup parameter whose value does not fit its data
// type, with a warning.
func (m move) configure(r legacyRow, next *slave.Slave) {
	p := r.props
	for _, o := range p.OpModes {
		mode := slave.OpMode{
			AssignActivate: o.AssignActivate,
			Sync0Cycle:     span(o.Sync0Cycle),
			Sync0Factor:    o.Sync0Factor,
			Sync0Shift:     telem.TimeSpan(o.Sync0Shift),
			Sync1Factor:    o.Sync1Factor,
			Sync1Shift:     telem.TimeSpan(o.Sync1Shift),
		}
		if o.Name != "" {
			mode.Name = new(o.Name)
		}
		next.OpModes = append(next.OpModes, mode)
	}
	if c := p.OpMode; c != nil {
		if c.Sync0Cycle < 0 || c.Sync0Cycle > math.MaxUint32 ||
			c.Sync1Cycle < 0 || c.Sync1Cycle > math.MaxUint32 {
			m.warn(r.Device, "dropped the op mode choice of an EtherCAT slave")
		} else {
			next.OpMode = &slave.OpModeChoice{
				Index:          c.Index,
				AssignActivate: c.AssignActivate,
				Sync0Cycle:     span(c.Sync0Cycle),
				Sync1Cycle:     span(c.Sync1Cycle),
			}
		}
	}
	for _, raw := range p.StartupParameters {
		var param slave.StartupParameter
		if err := json.Unmarshal(raw, &param); err != nil {
			m.ins.L.Warn(
				"dropped a startup parameter of an EtherCAT slave",
				zap.String("key", r.Key),
				zap.String("name", r.Name),
				zap.Error(err),
			)
			continue
		}
		next.StartupParameters = append(next.StartupParameters, param)
	}
	if p.ReadIndex != 0 {
		next.ReadIndex = new(p.ReadIndex)
	}
	if p.WriteStateIndex != 0 {
		next.WriteStateIndex = new(p.WriteStateIndex)
	}
}

// bind sets the bindings of the legacy slave r on the slave stored under key. It
// drops, with a warning, a binding to a missing or repeated entry or channel, and any
// binding that the slave refuses.
func (m move) bind(ctx context.Context, r legacyRow, key slave.Key) error {
	reads, err := r.props.Read.reads()
	if err == nil {
		var writes []legacyWriteBinding
		if writes, err = r.props.Write.writes(); err == nil {
			return m.apply(ctx, r, key, reads, writes)
		}
	}
	m.ins.L.Warn(
		"dropped the bindings of an EtherCAT slave",
		zap.String("key", r.Key),
		zap.String("name", r.Name),
		zap.Error(err),
	)
	return nil
}

func (m move) apply(
	ctx context.Context,
	r legacyRow,
	key slave.Key,
	reads []legacyReadBinding,
	writes []legacyWriteBinding,
) error {
	w := m.svc.Slaves.NewWriter(m.tx)
	set := func(path string, value any) (bool, error) {
		err := w.Apply(ctx, key, slave.NewSetAction(slave.SetPayload(patch.Set{
			Path:  []string{path},
			Value: value,
		})))
		if err == nil || !errors.Is(err, validate.ErrValidation) {
			return err == nil, err
		}
		m.ins.L.Warn(
			"dropped a binding of an EtherCAT slave",
			zap.String("key", r.Key),
			zap.String("name", r.Name),
			zap.Error(err),
		)
		return false, nil
	}
	var readBindings []slave.ReadBinding
	for _, b := range reads {
		next := append(slices.Clip(readBindings), slave.ReadBinding{
			Index:    b.Index,
			SubIndex: b.SubIndex,
			Samples:  samples(b.Scaled, b.Calibrated),
			Channel:  b.Channel,
		})
		ok, err := set("read_bindings", next)
		if err != nil {
			return err
		}
		if ok {
			readBindings = next
		}
	}
	var writeBindings []slave.WriteBinding
	for _, b := range writes {
		wb := slave.WriteBinding{
			Index:    b.Index,
			SubIndex: b.SubIndex,
			Command:  b.Command,
		}
		if b.State != 0 {
			wb.State = new(b.State)
		}
		next := append(slices.Clip(writeBindings), wb)
		ok, err := set("write_bindings", next)
		if err != nil {
			return err
		}
		if ok {
			writeBindings = next
		}
	}
	return nil
}

func samples(scaled, calibrated bool) slave.Samples {
	switch {
	case scaled && calibrated:
		return slave.SamplesCalibratedScaled
	case scaled:
		return slave.SamplesScaled
	case calibrated:
		return slave.SamplesCalibrated
	}
	return slave.SamplesRaw
}

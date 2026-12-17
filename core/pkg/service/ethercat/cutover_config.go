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

// legacyStartupParameter is a frozen copy of a startup parameter that a 0.62 Core
// stores on a slave.
type legacyStartupParameter struct {
	Index    uint16  `json:"index"`
	SubIndex uint8   `json:"sub_index"`
	DataType string  `json:"data_type"`
	Value    float64 `json:"value"`
	Name     string  `json:"name"`
}

// fitsInteger returns an error unless v is a whole number in the range of T.
func fitsInteger[T int8 | int16 | int32 | int64 | uint8 | uint16 | uint32 | uint64](
	v float64,
) error {
	n := 0
	for x := ^T(0); x != 0; x <<= 1 {
		n++
	}
	limit, low := math.Ldexp(1, n), 0.0
	if ^T(0) < 0 {
		limit /= 2
		low = -limit
	}
	if v != math.Trunc(v) || v < low || v >= limit {
		return errors.Newf("value %v does not fit in %d bits", v, n)
	}
	return nil
}

// fits returns an error unless t is a known data type that holds v.
func fits(t slave.StartupParameterType, v float64) error {
	switch t {
	case slave.Int8StartupParameterType:
		return fitsInteger[int8](v)
	case slave.Int16StartupParameterType:
		return fitsInteger[int16](v)
	case slave.Int32StartupParameterType:
		return fitsInteger[int32](v)
	case slave.Int64StartupParameterType:
		return fitsInteger[int64](v)
	case slave.Uint8StartupParameterType:
		return fitsInteger[uint8](v)
	case slave.Uint16StartupParameterType:
		return fitsInteger[uint16](v)
	case slave.Uint32StartupParameterType:
		return fitsInteger[uint32](v)
	case slave.Uint64StartupParameterType:
		return fitsInteger[uint64](v)
	case slave.Float32StartupParameterType:
		if math.Abs(v) > math.MaxFloat32 {
			return errors.Newf("value %v does not fit in float32", v)
		}
		return nil
	case slave.Float64StartupParameterType:
		return nil
	default:
		return errors.Newf("unknown data type %q", t)
	}
}

// startupParameter decodes raw and converts it to the variant of its data type. It
// fails when the data type is unknown or the value does not fit in it.
func startupParameter(raw jsontext.Value) (slave.StartupParameter, error) {
	var p legacyStartupParameter
	if err := json.Unmarshal(raw, &p); err != nil {
		return slave.StartupParameter{}, err
	}
	t := slave.StartupParameterType(p.DataType)
	if err := fits(t, p.Value); err != nil {
		return slave.StartupParameter{}, err
	}
	b := slave.StartupParameterBase{Index: p.Index, SubIndex: p.SubIndex, Name: p.Name}
	v := p.Value
	var out slave.StartupParameterVariant
	switch t {
	case slave.Int8StartupParameterType:
		out = slave.Int8StartupParameter{StartupParameterBase: b, Value: int8(v)}
	case slave.Int16StartupParameterType:
		out = slave.Int16StartupParameter{StartupParameterBase: b, Value: int16(v)}
	case slave.Int32StartupParameterType:
		out = slave.Int32StartupParameter{StartupParameterBase: b, Value: int32(v)}
	case slave.Int64StartupParameterType:
		out = slave.Int64StartupParameter{StartupParameterBase: b, Value: int64(v)}
	case slave.Uint8StartupParameterType:
		out = slave.Uint8StartupParameter{StartupParameterBase: b, Value: uint8(v)}
	case slave.Uint16StartupParameterType:
		out = slave.Uint16StartupParameter{StartupParameterBase: b, Value: uint16(v)}
	case slave.Uint32StartupParameterType:
		out = slave.Uint32StartupParameter{StartupParameterBase: b, Value: uint32(v)}
	case slave.Uint64StartupParameterType:
		out = slave.Uint64StartupParameter{StartupParameterBase: b, Value: uint64(v)}
	case slave.Float32StartupParameterType:
		out = slave.Float32StartupParameter{StartupParameterBase: b, Value: float32(v)}
	case slave.Float64StartupParameterType:
		out = slave.Float64StartupParameter{StartupParameterBase: b, Value: v}
	default:
		panic(errors.Newf("ethercat: unknown data type %q", t))
	}
	return slave.StartupParameter{Variant: out}, nil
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
		err := json.Unmarshal(c.Channels, &out)
		return out, err
	}
	err := bindingMap(c.Channels, readKey, func(
		index uint16, sub uint8, scaled bool, ch channel.Key,
	) {
		out = append(out, legacyReadBinding{
			Index: index, SubIndex: sub, Scaled: scaled, Channel: ch,
		})
	})
	return out, err
}

func (c legacyChannels) writes() ([]legacyWriteBinding, error) {
	var out []legacyWriteBinding
	if len(c.Channels) == 0 || c.Channels.Kind() == 'n' {
		return nil, nil
	}
	if c.Channels.Kind() == '[' {
		err := json.Unmarshal(c.Channels, &out)
		return out, err
	}
	err := bindingMap(c.Channels, writeKey, func(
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
	return out, err
}

// span returns ns nanoseconds as a span, or nil when ns is 0.
func span(ns int64) *telem.TimeSpan {
	if ns == 0 {
		return nil
	}
	return new(telem.TimeSpan(ns))
}

// configure sets the op modes and startup parameters of next from the legacy slave r.
// It drops an op mode choice with a SYNC cycle that is negative or does not fit in
// uint32 nanoseconds, and a startup parameter whose value does not fit its data type,
// with a warning.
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
		param, err := startupParameter(raw)
		if err != nil {
			m.dropped(r, "dropped a startup parameter of an EtherCAT slave", err)
			continue
		}
		next.StartupParameters = append(next.StartupParameters, param)
	}
}

// binder sets the indexes and bindings of one moved slave.
type binder struct {
	move
	w   slave.Writer
	r   legacyRow
	key slave.Key
}

// set applies value at path. It returns false, with a warning, when the slave refuses
// the value.
func (b binder) set(ctx context.Context, path string, value any) (bool, error) {
	err := b.w.Apply(ctx, b.key, slave.NewSetAction(slave.SetPayload(patch.Set{
		Path:  []string{path},
		Value: value,
	})))
	if err == nil || !errors.Is(err, validate.ErrValidation) {
		return err == nil, err
	}
	b.dropped(b.r, "dropped "+path+" of an EtherCAT slave", err)
	return false, nil
}

// bind sets the indexes and bindings of the legacy slave r on the slave stored under
// key. It drops, with a warning, an index or binding that the slave refuses, such as
// one to a missing channel or entry. A binding whose state channel the slave refuses
// keeps its command channel.
func (m move) bind(ctx context.Context, r legacyRow, key slave.Key) error {
	b := binder{move: m, w: m.svc.Slaves.NewWriter(m.tx), r: r, key: key}
	p := r.props
	for _, index := range []struct {
		path string
		key  channel.Key
	}{{"read_index", p.ReadIndex}, {"write_state_index", p.WriteStateIndex}} {
		if index.key == 0 {
			continue
		}
		if _, err := b.set(ctx, index.path, index.key); err != nil {
			return err
		}
	}
	if err := b.reads(ctx); err != nil {
		return err
	}
	return b.writes(ctx)
}

func (b binder) reads(ctx context.Context) error {
	reads, err := b.r.props.Read.reads()
	if err != nil {
		b.dropped(b.r, "dropped the read bindings of an EtherCAT slave", err)
		return nil
	}
	var bindings []slave.ReadBinding
	for _, rb := range reads {
		next := append(slices.Clip(bindings), slave.ReadBinding{
			Index:    rb.Index,
			SubIndex: rb.SubIndex,
			Samples:  samples(rb.Scaled, rb.Calibrated),
			Channel:  rb.Channel,
		})
		ok, err := b.set(ctx, "read_bindings", next)
		if err != nil {
			return err
		}
		if ok {
			bindings = next
		}
	}
	return nil
}

func (b binder) writes(ctx context.Context) error {
	writes, err := b.r.props.Write.writes()
	if err != nil {
		b.dropped(b.r, "dropped the write bindings of an EtherCAT slave", err)
		return nil
	}
	var bindings []slave.WriteBinding
	for _, wb := range writes {
		next := append(slices.Clip(bindings), slave.WriteBinding{
			Index:    wb.Index,
			SubIndex: wb.SubIndex,
			Command:  wb.Command,
		})
		if wb.State != 0 {
			next[len(next)-1].State = new(wb.State)
		}
		ok, err := b.set(ctx, "write_bindings", next)
		if err == nil && !ok && wb.State != 0 {
			next[len(next)-1].State = nil
			ok, err = b.set(ctx, "write_bindings", next)
		}
		if err != nil {
			return err
		}
		if ok {
			bindings = next
		}
	}
	return nil
}

func (m move) dropped(r legacyRow, msg string, err error) {
	m.ins.L.Warn(
		msg,
		zap.String("key", r.Key),
		zap.String("name", r.Name),
		zap.Error(err),
	)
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

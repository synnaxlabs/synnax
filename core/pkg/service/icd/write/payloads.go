// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"fmt"
	"iter"
	"math"
	"math/bits"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Payloads builds the payloads of one ICD message from the commands of its channel
// bindings. Payload i of a frame holds command i of each bound channel, and the last
// command of a channel with fewer. A field with no command since the last Reset sends
// its default. Payloads builds nothing until each field that needs a command has one. A
// command that its field cannot hold is dropped, and the field keeps its last good
// command. A command of another data type than its channel's converts to that type. It
// is dropped when the conversion would change its value, except that a float rounds to
// the nearest float32. Payload i goes out only when one of its commands is good.
// Payloads is not safe for concurrent use.
type Payloads struct {
	name    string
	encoder encoder
	// channels holds the command channel of each binding.
	channels channel.Keys
	// dataTypes holds the data type of the command channel of each binding.
	dataTypes []telem.DataType
	// names holds the name of the command channel of each binding.
	names    []string
	received []bool
	// last holds the last good command of each binding. Each one is non-nil, because
	// Encode writes the default for a nil command.
	last [][]byte
	// next holds the commands of the payload to encode, nil for a binding with none.
	next [][]byte
	// commands holds the commands of each binding in one frame.
	commands [][]command
	// size is the capacity of the next payload: the length of the last one, and an
	// eighth more for values that grow.
	size int
}

// newPayloads returns the Payloads of wm, the message of ic that a task sends. channels
// holds the command channels of wm, enumerations the enumerations that the fields of ic
// link, and name names the sender in each skip description.
func newPayloads(
	wm icd.WriteMessage,
	ic icd.ICD,
	channels map[channel.Key]icdv0.Channel,
	enumerations map[enumeration.Key]enumeration.Enumeration,
	name string,
) (*Payloads, error) {
	sampled := ChannelBindings(wm)
	n := len(sampled)
	p := &Payloads{
		name:      name,
		channels:  make(channel.Keys, n),
		dataTypes: make([]telem.DataType, n),
		names:     make([]string, n),
		received:  make([]bool, n),
		last:      make([][]byte, n),
		next:      make([][]byte, n),
		commands:  make([][]command, n),
	}
	dataTypes := make(map[channel.Key]telem.DataType, n)
	for i, b := range sampled {
		ch, ok := channels[b.Channel]
		if !ok {
			return nil, errors.Wrapf(
				validate.ErrValidation, "channel %d does not exist", b.Channel,
			)
		}
		dataTypes[b.Channel] = ch.DataType
		p.channels[i], p.dataTypes[i], p.names[i] = b.Channel, ch.DataType, ch.Name
		p.last[i] = []byte{}
	}
	var err error
	if p.encoder, err = newEncoder(wm, ic, dataTypes, enumerations); err != nil {
		return nil, err
	}
	return p, nil
}

// ChannelBindings returns the channel bindings of wm, in binding order.
func ChannelBindings(wm icd.WriteMessage) []icd.ChannelWriteBinding {
	return lo.FilterMap(wm.Bindings, func(b icd.WriteBinding, _ int) (
		icd.ChannelWriteBinding,
		bool,
	) {
		cb, ok := b.Variant.(icd.ChannelWriteBinding)
		return cb, ok
	})
}

// Channels returns the command channel of each channel binding, in binding order.
func (p *Payloads) Channels() channel.Keys { return p.channels }

// Reset forgets every command.
func (p *Payloads) Reset() { clear(p.received) }

// From returns the payloads of fr, each with its row: the index in fr of the commands
// that it holds. It counts each command in skips as read, and each command or payload
// that it drops as skipped.
func (p *Payloads) From(fr framer.Frame, skips *driver.Skips) iter.Seq2[int, []byte] {
	return func(yield func(int, []byte) bool) {
		for i := range p.gather(fr) {
			good := false
			for b, commands := range p.commands {
				if i >= len(commands) {
					continue
				}
				skips.Read()
				c := commands[i]
				err := c.err
				if err == nil {
					err = p.encoder.Check(b, c.sample)
				}
				if err != nil {
					p.skip(skips, err)
					continue
				}
				p.last[b] = append(p.last[b][:0], c.sample...)
				p.received[b], good = true, true
			}
			if !good || !p.fill() {
				continue
			}
			payload, err := p.encoder.Encode(make([]byte, 0, p.size), p.next)
			if err != nil {
				p.skip(skips, err)
				continue
			}
			p.size = len(payload) + len(payload)/8
			if !yield(i, payload) {
				return
			}
		}
	}
}

// skip counts in skips a command that err dropped.
func (p *Payloads) skip(skips *driver.Skips, err error) {
	skips.Skip(time.Now(), fmt.Sprintf("Command for %s: %s", p.name, err))
}

// gather fills commands with the commands of each binding in fr, and returns the count
// of payloads that they make.
func (p *Payloads) gather(fr framer.Frame) int {
	for b := range p.commands {
		p.commands[b] = p.commands[b][:0]
	}
	for key, s := range fr.Entries() {
		for b, ch := range p.channels {
			if ch == key {
				p.commands[b] = p.appendCommands(p.commands[b], b, s)
			}
		}
	}
	n := 0
	for _, commands := range p.commands {
		n = max(n, len(commands))
	}
	return n
}

// fill fills next with the last good command of each binding, nil for a binding with
// none, and reports whether the encoder is ready to encode next.
func (p *Payloads) fill() bool {
	missing := false
	for b := range p.next {
		p.next[b] = nil
		if p.received[b] {
			p.next[b] = p.last[b]
		} else {
			missing = true
		}
	}
	// An encoder is always ready when each binding has a command.
	return !missing || p.encoder.Ready(p.next)
}

// command is one command of a binding.
type command struct {
	sample []byte
	// err is the error of a sample that does not convert to the data type of its
	// channel, which leaves sample nil.
	err error
}

// appendCommands appends to dst the commands of s, a series of the command channel of
// binding b, each converted to the data type of the channel. When s does not convert,
// each sample converts alone, so one bad sample does not drop the rest.
func (p *Payloads) appendCommands(dst []command, b int, s telem.Series) []command {
	dt := p.dataTypes[b]
	if converted, err := convert(s, dt); err == nil {
		for sample := range converted.Samples() {
			dst = append(dst, command{sample: sample})
		}
		return dst
	}
	for sample := range s.Samples() {
		one := telem.Series{DataType: s.DataType, Data: sample}
		if s.DataType.IsVariable() {
			one.Data = telem.MarshalVariableSample(sample)
		}
		converted, err := convert(one, dt)
		if err != nil {
			dst = append(dst, command{err: errors.Wrapf(err, "channel %s", p.names[b])})
		} else {
			dst = append(dst, command{sample: converted.At(0)})
		}
	}
	return dst
}

// convert returns s converted to dt by telem.Convert. It returns the error of
// checkExact first.
func convert(s telem.Series, dt telem.DataType) (telem.Series, error) {
	if err := checkExact(s, dt); err != nil {
		return telem.Series{}, err
	}
	return telem.Convert(s, dt)
}

// checkExact returns a validation error for the first sample of s whose value
// telem.Convert would change in its conversion to dt: a float with a fraction for an
// integer type, an integer with more significant bits than a float type holds, or a
// number other than 0 or 1 for a boolean. A float64 for a float32 passes and rounds. A
// NaN for an integer type passes, since telem.Convert refuses it.
func checkExact(s telem.Series, dt telem.DataType) error {
	switch {
	case floating(s.DataType) && (integral(dt) || dt == telem.BooleanT):
		return checkFloats(s, dt)
	case signed(s.DataType) && (floating(dt) || dt == telem.BooleanT):
		return checkIntegers[int64](s, dt)
	case integral(s.DataType) && (floating(dt) || dt == telem.BooleanT):
		return checkIntegers[uint64](s, dt)
	}
	return nil
}

// checkFloats is checkExact for s, a float series.
func checkFloats(s telem.Series, dt telem.DataType) error {
	bitSize := int(s.DataType.Density()) * 8
	for i := range int(s.Len()) {
		f, err := telem.ValueAs[float64](s, i)
		if err != nil {
			return err
		}
		var reason string
		switch {
		case dt == telem.BooleanT && f != 0 && f != 1:
			reason = "is not 0 or 1"
		case dt != telem.BooleanT && !math.IsNaN(f) && f != math.Trunc(f):
			reason = "is not a whole number"
		default:
			continue
		}
		text := strconv.FormatFloat(f, 'g', -1, bitSize)
		return inexactError(text, s.DataType, reason, dt)
	}
	return nil
}

// checkIntegers is checkExact for s, an integer series whose samples T holds.
func checkIntegers[T int64 | uint64](s telem.Series, dt telem.DataType) error {
	for i := range int(s.Len()) {
		v, err := telem.ValueAs[T](s, i)
		if err != nil {
			return err
		}
		magnitude := uint64(v)
		if v < 0 {
			magnitude = uint64(-v)
		}
		var reason string
		switch {
		case dt == telem.BooleanT && v != 0 && v != 1:
			reason = "is not 0 or 1"
		case dt != telem.BooleanT && !holdsExactly(magnitude, dt):
			reason = "has too many significant bits"
		default:
			continue
		}
		return inexactError(fmt.Sprint(v), s.DataType, reason, dt)
	}
	return nil
}

// holdsExactly reports whether the float type dt holds an integer of magnitude m with
// no rounding: its significant bits fit the precision of dt.
func holdsExactly(m uint64, dt telem.DataType) bool {
	precision := 53
	if dt == telem.Float32T {
		precision = 24
	}
	return m == 0 || bits.Len64(m)-bits.TrailingZeros64(m) <= precision
}

// inexactError returns the validation error for text, a sample that to cannot hold.
func inexactError(
	text string,
	from telem.DataType,
	reason string,
	to telem.DataType,
) error {
	return validate.Errorf(
		"value %s of %s series %s, so %s cannot hold it",
		text,
		withArticle(from),
		reason,
		to,
	)
}

// withArticle returns dt after the indefinite article of its name.
func withArticle(dt telem.DataType) string {
	if strings.HasPrefix(string(dt), "int") {
		return "an " + string(dt)
	}
	return "a " + string(dt)
}

// floating reports whether dt holds floats.
func floating(dt telem.DataType) bool {
	return dt == telem.Float32T || dt == telem.Float64T
}

// signed reports whether dt holds signed integers.
func signed(dt telem.DataType) bool {
	switch dt {
	case telem.Int8T, telem.Int16T, telem.Int32T, telem.Int64T, telem.TimestampT:
		return true
	case telem.Uint8T, telem.Uint16T, telem.Uint32T, telem.Uint64T, telem.Float32T,
		telem.Float64T, telem.BooleanT, telem.UUIDT, telem.StringT, telem.BytesT,
		telem.JSONT:
		fallthrough
	default:
		return false
	}
}

// integral reports whether dt holds whole numbers.
func integral(dt telem.DataType) bool {
	switch dt {
	case telem.Int8T, telem.Int16T, telem.Int32T, telem.Int64T, telem.Uint8T,
		telem.Uint16T, telem.Uint32T, telem.Uint64T, telem.TimestampT:
		return true
	case telem.Float32T, telem.Float64T, telem.BooleanT, telem.UUIDT, telem.StringT,
		telem.BytesT, telem.JSONT:
		fallthrough
	default:
		return false
	}
}

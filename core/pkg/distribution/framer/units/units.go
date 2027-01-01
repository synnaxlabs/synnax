// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package units gives a reader the samples of each channel in one unit. Every series
// holds the key of the unit that it was recorded in, and a Reader converts the ones
// whose unit is not the reader's.
package units

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/validate"
)

// Selection names the unit that a reader gets each channel in. A channel that it does
// not name comes in the unit that the channel has when the reader opens.
type Selection struct {
	// Stored gives each sample in the unit that it was recorded in.
	Stored bool `json:"stored"`
	// Texts holds the unit of a channel as text, such as psi.
	Texts map[channel.Key]string `json:"texts"`
	// Keys holds the unit of a channel as its key in channel.Channel.Units. A reader
	// that opens again names the keys that it got, so a new unit or a new label of the
	// channel does not change its numbers.
	Keys map[channel.Key]uint16 `json:"keys"`
}

// IsZero reports whether s names no unit.
func (s Selection) IsZero() bool {
	return !s.Stored && len(s.Texts) == 0 && len(s.Keys) == 0
}

// Validate returns an error wrapping validate.ErrValidation when s names a unit with no
// text, or names two units for one channel. Its path starts at units, the field that
// holds a Selection in every request.
func (s Selection) Validate() error {
	v := validate.New()
	for _, key := range slices.Sorted(maps.Keys(s.Texts)) {
		field := "units.texts." + strconv.FormatUint(uint64(key), 10)
		v.NotEmptyString(field, unit.Normalize(s.Texts[key]))
		_, both := s.Keys[key]
		v.Ternary(field, both, "a channel cannot have a unit by text and by key")
	}
	return v.Error()
}

// names reports whether s names the unit of key.
func (s Selection) names(key channel.Key) bool {
	if _, ok := s.Texts[key]; ok {
		return true
	}
	_, ok := s.Keys[key]
	return ok
}

// Mixed returns two units, as text, when samples of ch in the units with keys do not
// come as numbers in one unit under s, and none otherwise. Samples with no known unit
// count as in the unit of the others. Its errors are those of Reader.Set.
func (s Selection) Mixed(ch channel.Channel, keys []uint16) ([]string, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	src, err := s.source(ch)
	if err != nil || !unit.Measures(ch.DataType) {
		return nil, err
	}
	if s.Stored {
		src.text = ""
	}
	asStored := src.text == ""
	for _, key := range keys {
		text := src.textOf(key)
		if text == "" {
			continue
		}
		if src.text == "" {
			src.text = text
			continue
		}
		if st := src.newStep(key); !st.same || (asStored && st.converts) {
			return []string{src.text, text}, nil
		}
	}
	return nil, nil
}

// source returns ch in the unit that s names, or in the one that it has now.
func (s Selection) source(ch channel.Channel) (source, error) {
	src := source{
		name:  ch.Name,
		units: ch.Units,
		text:  ch.Units[ch.Unit],
		key:   ch.Unit,
	}
	if text, ok := s.Texts[ch.Key()]; ok {
		src.text = unit.Normalize(text)
		if src.key, ok = ch.FindUnit(text); !ok {
			src.key = telem.NamedUnit
		}
	} else if named, ok := s.Keys[ch.Key()]; ok {
		if _, has := ch.Units[named]; !has && named != 0 {
			return source{}, validate.PathedError(
				validate.Errorf("channel %q has no unit %d", ch.Name, named),
				"units.keys."+strconv.FormatUint(uint64(ch.Key()), 10),
			)
		}
		src.key, src.text = named, ch.Units[named]
	}
	src.settle(ch.Units)
	return src, nil
}

// Reader converts the samples of each channel into one unit. The unit of a channel is
// fixed when the reader gets the channel, until a Selection names another one. A
// channel that had none then gets the first unit that it has later. A Reader is not
// safe for concurrent use.
type Reader struct {
	resolver channel.Resolver
	// channels holds each channel of the reader that had a unit, and each other one
	// that brought a series in a unit.
	channels map[channel.Key]*source
	// unitless holds the channels of the reader that had no unit. An open must stay
	// cheap, so the first lookup sorts them.
	unitless channel.Keys
	sorted   bool
	// keys holds the unit of each channel in a unit other than key 0.
	keys   map[channel.Key]uint16
	stored bool
}

// NewReader returns a Reader with no channels. It asks resolver for the units that a
// channel gets later.
func NewReader(resolver channel.Resolver) *Reader {
	return &Reader{
		resolver: resolver,
		channels: make(map[channel.Key]*source),
		keys:     make(map[channel.Key]uint16),
	}
}

// Set gives the reader channels, each in the unit that s names. It returns an error
// wrapping validate.ErrValidation when s is not valid, or names a key that a channel
// does not have.
func (r *Reader) Set(s Selection, channels map[channel.Key]channel.Channel) error {
	if err := s.Validate(); err != nil {
		return err
	}
	r.stored = s.Stored
	if s.Stored {
		clear(r.channels)
		clear(r.keys)
		r.unitless = r.unitless[:0]
		return nil
	}
	r.unitless = slices.DeleteFunc(r.unitless, func(key channel.Key) bool {
		_, ok := channels[key]
		return ok
	})
	r.unitless = slices.Grow(r.unitless, len(channels))
	r.sorted = false
	for key, ch := range channels {
		if err := r.set(s, key, ch); err != nil {
			return err
		}
	}
	return nil
}

func (r *Reader) set(s Selection, key channel.Key, ch channel.Channel) error {
	src, err := s.source(ch)
	if err != nil {
		return err
	}
	delete(r.keys, key)
	if src.key != 0 {
		r.keys[key] = src.key
	}
	delete(r.channels, key)
	if src.key == 0 && len(src.units) == 0 {
		r.unitless = append(r.unitless, key)
		return nil
	}
	// The copy allocates only for a channel that has a unit.
	held := src
	r.channels[key] = &held
	return nil
}

// Update changes the channels of the reader to keys. A channel that it had keeps its
// unit when s does not name one. It returns the errors of Set and of the resolver.
func (r *Reader) Update(ctx context.Context, s Selection, keys channel.Keys) error {
	changed := make(channel.Keys, 0, len(keys))
	kept := make(set.Set[channel.Key], len(keys))
	if !s.Stored {
		for _, key := range keys {
			had := r.has(key)
			if had {
				kept.Add(key)
			}
			if !had || s.names(key) {
				changed = append(changed, key)
			}
		}
	}
	maps.DeleteFunc(r.channels, func(key channel.Key, _ *source) bool {
		return !kept.Contains(key)
	})
	maps.DeleteFunc(r.keys, func(key channel.Key, _ uint16) bool {
		return !kept.Contains(key)
	})
	r.unitless = slices.DeleteFunc(r.unitless, func(key channel.Key) bool {
		return !kept.Contains(key)
	})
	var channels map[channel.Key]channel.Channel
	if len(changed) > 0 {
		var err error
		if channels, err = r.resolver.Resolve(ctx, changed); err != nil {
			return err
		}
	}
	return r.Set(s, channels)
}

// Selection returns a Selection that gives another reader the same numbers.
func (r *Reader) Selection() Selection {
	s := Selection{
		Stored: r.stored,
		Texts:  make(map[channel.Key]string),
		Keys:   make(map[channel.Key]uint16, len(r.channels)+len(r.unitless)),
	}
	for _, key := range r.unitless {
		s.Keys[key] = 0
	}
	for key, src := range r.channels {
		if src.key == telem.NamedUnit {
			s.Texts[key] = src.text
		} else {
			s.Keys[key] = src.key
		}
	}
	return s
}

// Convert returns fr with each series in the unit of the reader, and that unit in its
// Unit. A series that does not convert, such as one in volts for a reader in psi, comes
// back as it is, with its own unit. So does one for a reader with no unit, and one of a
// channel that the reader does not have. One with no unit comes back as it is too, and
// with telem.UnknownUnit when its key is not zero: a reader that got the channel before
// the unit went does not know the key, and must tell it from one that does not convert.
// Convert does not change fr, whose series other readers can hold.
func (r *Reader) Convert(ctx context.Context, fr frame.Frame) (frame.Frame, error) {
	if !r.differs(fr) {
		return fr, nil
	}
	fr = frame.Alloc(fr.Count()).Extend(fr)
	for i, key := range fr.RawKeys() {
		s := fr.RawSeriesAt(i)
		if !r.differsFrom(key, s.Unit) {
			continue
		}
		s, err := r.convert(ctx, key, s)
		if err != nil {
			return frame.Frame{}, err
		}
		fr.SetRawSeriesAt(i, s)
	}
	return fr, nil
}

// MixedError reports samples of a channel in a unit that does not convert to the unit
// of their reader, such as samples in volts for a reader in psi.
type MixedError struct {
	// Name is the name of the channel when the reader got it.
	Name string
	// From is the unit of the samples.
	From string
	// To is the unit of the reader.
	To string
	// Key is the key of the channel.
	Key channel.Key
}

// Error implements error.
func (e MixedError) Error() string {
	return fmt.Sprintf(
		"channel %s (%d) has samples in %s, which do not convert to %s",
		e.Name, e.Key, e.From, e.To,
	)
}

// ConvertStrict returns fr as Convert does, without the series in a known unit that
// does not convert to the reader's, and a MixedError for each such unit of a channel.
func (r *Reader) ConvertStrict(
	ctx context.Context,
	fr frame.Frame,
) (frame.Frame, []MixedError, error) {
	fr, err := r.Convert(ctx, fr)
	if err != nil {
		return frame.Frame{}, nil, err
	}
	if !r.differs(fr) {
		return fr, nil, nil
	}
	var (
		kept  = frame.Alloc(fr.Count())
		mixed []MixedError
	)
	for key, s := range fr.Entries() {
		from := r.mixedUnit(key, s)
		if from == "" {
			kept = kept.Append(key, s)
			continue
		}
		src := r.channels[key]
		e := MixedError{Key: key, Name: src.name, From: from, To: src.text}
		if !slices.Contains(mixed, e) {
			mixed = append(mixed, e)
		}
	}
	return kept, mixed, nil
}

// mixedUnit returns the unit of s, a series of the channel with key that Convert
// returned, when it is known and not the known unit of the reader, or empty text.
func (r *Reader) mixedUnit(key channel.Key, s telem.Series) string {
	src := r.channels[key]
	if !r.differsFrom(key, s.Unit) || src == nil || src.text == "" {
		return ""
	}
	return src.textOf(s.Unit)
}

// differs reports whether a series of fr is in another unit than the reader's.
func (r *Reader) differs(fr frame.Frame) bool {
	if r.stored {
		return false
	}
	series := fr.RawSeries()
	for i, key := range fr.RawKeys() {
		// Most readers have no channel in a unit other than key 0, and pay one compare.
		if series[i].Unit == 0 && len(r.keys) == 0 {
			continue
		}
		if r.differsFrom(key, series[i].Unit) && !fr.ShouldExcludeRaw(i) {
			return true
		}
	}
	return false
}

// differsFrom reports whether the reader has the channel with key in another unit.
func (r *Reader) differsFrom(key channel.Key, unit uint16) bool {
	return unit != r.keys[key] && r.has(key)
}

// has reports whether the reader has the channel with key.
func (r *Reader) has(key channel.Key) bool {
	if _, ok := r.channels[key]; ok {
		return true
	}
	if !r.sorted {
		slices.Sort(r.unitless)
		r.sorted = true
	}
	_, ok := slices.BinarySearch(r.unitless, key)
	return ok
}

func (r *Reader) convert(
	ctx context.Context,
	key channel.Key,
	s telem.Series,
) (telem.Series, error) {
	if !unit.Measures(s.DataType) {
		s.Unit = r.keys[key]
		return s, nil
	}
	src := r.channels[key]
	if src == nil {
		src = &source{}
		r.channels[key] = src
	}
	st, ok := src.steps[s.Unit]
	if !ok {
		if !src.has(s.Unit) {
			channels, err := r.resolver.Resolve(ctx, channel.Keys{key})
			if err != nil {
				return telem.Series{}, err
			}
			src.settle(channels[key].Units)
			src.add(channels[key].Units)
			if src.key != 0 {
				r.keys[key] = src.key
			}
		}
		st = src.newStep(s.Unit)
		if src.steps == nil {
			src.steps = make(map[uint16]step)
		}
		src.steps[s.Unit] = st
	}
	if st.converts {
		s = st.conversion.Series(s)
	}
	switch {
	case st.same:
		s.Unit = src.key
	case st.none:
		s.Unit = telem.UnknownUnit
	}
	return s, nil
}

// source is a channel of a Reader.
type source struct {
	// units holds the text of each unit, as it was when the reader got the channel or
	// when a series brought the unit. A later label changes none of them.
	units map[uint16]string
	// steps holds what to do with a series, by its unit.
	steps map[uint16]step
	name  string
	// text and key are the unit of the reader.
	text string
	key  uint16
}

// step turns a series in one unit into the unit of the reader.
type step struct {
	conversion unit.Conversion
	converts   bool
	// same is true when the series ends in the unit of the reader.
	same bool
	// none is true when the series is from a stretch after the channel lost its unit,
	// for a reader in a unit.
	none bool
}

// settle gives a source from before its channel had a unit the first of units, the ones
// that the channel has now. That unit says what the numbers of the reader already were.
func (s *source) settle(units map[uint16]string) {
	if s.key == 0 && s.text == "" {
		s.key = channel.FirstUnit(units)
		s.text = units[s.key]
	}
}

// has reports whether the source knows all that it can know of the unit with key.
func (s *source) has(key uint16) bool {
	_, ok := s.units[key]
	return ok || key == 0 || key == telem.UnknownUnit
}

// add adds the units that the source does not have.
func (s *source) add(units map[uint16]string) {
	// s.units is the map of a record, which others read.
	merged := make(map[uint16]string, len(units))
	for key, text := range units {
		// Samples with key 0 can come before a label of it.
		if key != 0 {
			merged[key] = text
		}
	}
	maps.Copy(merged, s.units)
	s.units = merged
}

// textOf returns the text of the unit with key, or empty text when it is not known.
func (s *source) textOf(key uint16) string {
	if key == telem.UnknownUnit {
		return s.only()
	}
	return s.units[key]
}

func (s *source) newStep(from uint16) step {
	text := s.textOf(from)
	if text == "" || s.text == "" {
		_, known := s.units[from]
		return step{none: known && from != 0 && text == "" && s.text != ""}
	}
	if text == s.text {
		return step{same: true}
	}
	u, ok := unit.Find(text)
	if !ok {
		return step{}
	}
	to, ok := unit.Find(s.text)
	if !ok {
		return step{}
	}
	c, ok := unit.NewConversion(u, to)
	return step{conversion: c, converts: ok, same: ok}
}

// only returns the unit of every sample of the channel, or empty text when there can be
// two.
func (s *source) only() string {
	text := s.units[0]
	for _, other := range s.units {
		if other != text {
			return ""
		}
	}
	return text
}

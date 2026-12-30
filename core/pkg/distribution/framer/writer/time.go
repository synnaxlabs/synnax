// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// declaresTime reports whether c declares time groups or a kind of time.
func (c Config) declaresTime() bool {
	return len(c.TimeGroups) > 0 || c.TimeOf != 0 || c.arrivalTimed()
}

func (c Config) arrivalTimed() bool { return c.ArrivalTimed != nil && *c.ArrivalTimed }

// timeField returns the field of the kind of time that c declares, for the path of an
// error that concerns the kind.
func (c Config) timeField() string {
	switch {
	case c.TimeOf != 0:
		return "time_of"
	case c.arrivalTimed():
		return "arrival_timed"
	default:
		return "time_groups"
	}
}

func invalid(msg string) error { return errors.Wrap(validate.ErrValidation, msg) }

func channelInvalid(key channel.Key, msg string) error {
	return channel.Error{Key: key, Err: invalid(msg)}
}

// validateTime checks the time that c declares with keys alone.
func (c Config) validateTime() error {
	if !c.declaresTime() {
		return nil
	}
	if (c.arrivalTimed() && c.TimeOf != 0) ||
		(c.TimeOf != 0 && len(c.TimeGroups) > 0) {
		return validate.PathedError(
			invalid(
				"a writer takes one kind of time: supplied, arrival_timed, or time_of",
			),
			c.timeField(),
		)
	}
	if c.TimeOf != 0 {
		if c.Start.IsZero() {
			return validate.PathedError(
				invalid("a writer with time_of needs a start"),
				"time_of",
			)
		}
		if c.Keys.Contains(c.TimeOf) {
			return validate.PathedError(channelInvalid(
				c.TimeOf,
				"times itself, so it cannot be the time_of source",
			), "time_of")
		}
		return nil
	}
	return c.validateGroups()
}

// validateGroups checks the time groups of c with keys alone.
func (c Config) validateGroups() error {
	var (
		opened  = set.New(c.Keys...)
		grouped = set.New[channel.Key]()
	)
	for i, group := range c.TimeGroups {
		var (
			path = []string{"time_groups", strconv.Itoa(i)}
			own  = set.New[channel.Key]()
		)
		if len(group) == 0 {
			return validate.PathedError(
				errors.Wrapf(
					validate.ErrValidation,
					"time group %d has no channels",
					i,
				),
				path...,
			)
		}
		for _, key := range group {
			var err error
			switch {
			case own.Contains(key):
				err = channel.Error{Key: key, Err: errors.Wrapf(
					validate.ErrValidation,
					"is twice in time group %d",
					i,
				)}
			case grouped.Contains(key):
				err = channelInvalid(key, "is in two time groups")
			case !opened.Contains(key):
				err = channelInvalid(
					key,
					"is in a time group, but the writer does not open it",
				)
			}
			if err != nil {
				return validate.PathedError(err, path...)
			}
			own.Add(key)
			grouped.Add(key)
		}
	}
	return nil
}

// checkTime checks the time that cfg declares against the records of its channels.
// stored holds the records of the stored keys of cfg, and virtual the leased virtual
// keys.
func (s *Service) checkTime(
	ctx context.Context,
	cfg Config,
	stored []channel.Channel,
	virtual set.Set[channel.Key],
) error {
	if !cfg.declaresTime() {
		return nil
	}
	if (cfg.TimeOf != 0 || cfg.arrivalTimed()) && len(stored) == 0 {
		return validate.PathedError(
			invalid("no channel of the writer has stored time"),
			cfg.timeField(),
		)
	}
	byKey := make(map[channel.Key]channel.Channel, len(stored))
	for _, ch := range stored {
		byKey[ch.Key()] = ch
	}
	if cfg.TimeOf != 0 {
		return validate.PathedError(s.checkTimeOf(ctx, cfg), "time_of")
	}
	if len(cfg.TimeGroups) == 0 {
		return nil
	}
	return checkGroupRecords(cfg, stored, byKey, virtual)
}

// checkGroupRecords checks the time groups of cfg against the records of their
// channels. byKey maps each channel of stored to its key.
func checkGroupRecords(
	cfg Config,
	stored []channel.Channel,
	byKey map[channel.Key]channel.Channel,
	virtual set.Set[channel.Key],
) error {
	grouped := set.New[channel.Key]()
	for i, group := range cfg.TimeGroups {
		for _, key := range group {
			if _, ok := byKey[key]; !ok || virtual.Contains(key) {
				return validate.PathedError(channelInvalid(
					key,
					"is virtual and has no stored time, so it is in no time group",
				), "time_groups", strconv.Itoa(i))
			}
			grouped.Add(key)
		}
	}
	for _, ch := range stored {
		if key := ch.Key(); !grouped.Contains(key) {
			return validate.PathedError(channel.Error{Key: key, Err: validate.Errorf(
				"is in no time group. Each stored channel of the writer is in exactly " +
					"one time group.",
			)}, "time_groups")
		}
	}
	return nil
}

// checkTimeOf checks the time_of source of cfg. Storage checks at the open that the
// start is a sample of the source.
func (s *Service) checkTimeOf(
	ctx context.Context,
	cfg Config,
) error {
	if cfg.Mode == ModeStreamOnly {
		return invalid(
			"a writer with time_of stores its channels, so it cannot only stream",
		)
	}
	var (
		source channel.Channel
		found  bool
	)
	if !cfg.TimeOf.Free() {
		rp := s.resolver.Load()
		if rp == nil || *rp == nil {
			return errors.New("cannot open a writer: no channel resolver configured")
		}
		records, err := (*rp).Resolve(ctx, channel.Keys{cfg.TimeOf})
		if err != nil {
			return err
		}
		source, found = records[cfg.TimeOf]
	}
	if !found || source.Virtual {
		return channelInvalid(
			cfg.TimeOf,
			"is the time_of source, and has no stored time",
		)
	}
	return nil
}

// timeOfError returns err, an error of a writer with the time_of source source, with a
// start that is not a stored sample of source as an error of time_of that names source.
// It returns err when source is zero.
func timeOfError(source channel.Key, err error) error {
	if source == 0 || !errors.Is(err, cesium.ErrNoSampleAtStart) {
		return err
	}
	return validate.PathedError(channel.Error{Key: source, Err: errors.Combine(
		errors.Mark(
			validate.Errorf(
				"has no stored sample at the start. A writer with time_of starts "+
					"at a stored sample of that channel.",
			),
			cesium.ErrNoSampleAtStart,
		),
		err,
	)}, "time_of")
}

// GroupClocks returns the clock of each group of c.TimeGroups, in the order of the
// groups, from picked, the clocks that storage picked for the channels of c.
func (c Config) GroupClocks(picked PickedClocks) channel.Keys {
	return lo.Map(c.TimeGroups, func(group channel.Keys, _ int) channel.Key {
		return picked[group[0]]
	})
}

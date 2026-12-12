// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"slices"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// createChannels creates channels in tx. The channel at each position of unsavedAt is
// the output of the unsaved calculation at the same position of unsaved, made through
// calculation.Writer.CreateOutput for a subject with allowed. When retrieveIfExists is
// true, a channel whose name or key is stored is found as channel.RetrieveIfNameExists
// finds it, and no calculation is made for it. It returns the stored channels in the
// order of channels, then the index channels of the new outputs. The error of a failed
// channel has its position in channels as the first segment of its path.
func (s *Service) createChannels(
	ctx context.Context,
	tx gorp.Tx,
	allowed bind.Retrievable,
	channels []channel.Channel,
	unsaved []calculation.Unsaved,
	unsavedAt []int,
	retrieveIfExists bool,
) ([]channel.Channel, error) {
	var (
		stored  = slices.Clone(channels)
		plainAt []int
		opts    []channel.CreateOption
		byName  = map[string]channel.Channel{}
		byKey   = map[channel.Key]channel.Channel{}
	)
	for i := range channels {
		if !slices.Contains(unsavedAt, i) {
			plainAt = append(plainAt, i)
		}
	}
	if retrieveIfExists {
		opts = append(opts, channel.RetrieveIfNameExists())
		found, err := s.storedChannels(ctx, tx, channels)
		if err != nil {
			return nil, err
		}
		for _, ch := range found {
			byName[ch.Name], byKey[ch.Key()] = ch, ch
		}
	}
	if err := s.createPlain(ctx, tx, stored, plainAt, opts); err != nil {
		return nil, err
	}
	var (
		w       = s.calculations.NewWriter(tx).WithAllowed(allowed)
		indexes []channel.Channel
	)
	for k, u := range unsaved {
		i := unsavedAt[k]
		if ch, ok := storedOf(byName, byKey, u.Output); ok && retrieveIfExists {
			stored[i] = ch
			continue
		}
		if err := s.checkKeyFree(ctx, tx, u.Output); err != nil {
			return nil, validate.PathedError(err, strconv.Itoa(i))
		}
		c := calculation.Calculation{Expression: u.Expression, Operations: u.Operations}
		created, err := w.CreateOutput(ctx, &c, u.Output)
		if err != nil {
			return nil, validate.PathedError(err, strconv.Itoa(i))
		}
		stored[i] = created[0]
		indexes = append(indexes, created[1:]...)
	}
	return slices.Concat(stored, indexes), nil
}

// createPlain creates the channels at plainAt of channels, which no calculation writes,
// and puts each created channel back at its position.
func (s *Service) createPlain(
	ctx context.Context,
	tx gorp.Tx,
	channels []channel.Channel,
	plainAt []int,
	opts []channel.CreateOption,
) error {
	plain := make([]channel.Channel, len(plainAt))
	for j, i := range plainAt {
		plain[j] = channels[i]
	}
	if err := s.internal.NewWriter(tx).CreateMany(ctx, &plain, opts...); err != nil {
		return atRequest(err, plainAt)
	}
	for j, i := range plainAt {
		channels[i] = plain[j]
	}
	return nil
}

// atRequest returns err, an error of a create of plain channels whose path starts with
// the position of a channel among them, with the position of that channel in the
// request, which plainAt holds.
func atRequest(err error, plainAt []int) error {
	pe, ok := errors.AsType[validate.PathError](err)
	if !ok || len(pe.Path) == 0 {
		return err
	}
	j, convErr := strconv.Atoi(pe.Path[0])
	if convErr != nil {
		return err
	}
	path := append([]string{strconv.Itoa(plainAt[j])}, pe.Path[1:]...)
	return validate.PathedError(pe.Err, path...)
}

// storedChannels returns the stored channels that have the name or key of a channel in
// channels.
func (s *Service) storedChannels(
	ctx context.Context,
	tx gorp.Tx,
	channels []channel.Channel,
) ([]channel.Channel, error) {
	var byName []channel.Channel
	if err := s.internal.NewRetrieve().
		Where(channel.MatchNames(channel.Names(channels)...)).
		Entries(&byName).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	var keys []channel.Key
	for _, ch := range channels {
		if ch.LocalKey != 0 {
			keys = append(keys, ch.Key())
		}
	}
	if len(keys) == 0 {
		return byName, nil
	}
	var byKey []channel.Channel
	if err := s.internal.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&byKey).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	return slices.Concat(byName, byKey), nil
}

// checkKeyFree returns an error wrapping validate.ErrValidation when ch names the key
// of a stored channel, which the old channel API refuses to create again.
func (s *Service) checkKeyFree(
	ctx context.Context,
	tx gorp.Tx,
	ch channel.Channel,
) error {
	if ch.LocalKey == 0 {
		return nil
	}
	exists, err := s.internal.NewRetrieve().
		Where(channel.MatchKeys(ch.Key())).
		Exists(ctx, tx)
	if err != nil || !exists {
		return err
	}
	return errors.Wrapf(validate.ErrValidation, "channel %s already exists", ch.Key())
}

// storedOf returns the stored channel that has the name or key of ch.
func storedOf(
	byName map[string]channel.Channel,
	byKey map[channel.Key]channel.Channel,
	ch channel.Channel,
) (channel.Channel, bool) {
	if ch.LocalKey != 0 {
		if s, ok := byKey[ch.Key()]; ok {
			return s, true
		}
	}
	s, ok := byName[ch.Name]
	return s, ok
}

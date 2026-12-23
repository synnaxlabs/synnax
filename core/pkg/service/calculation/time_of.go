// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"
	"slices"
	"strings"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// CreateTimeOf creates a calculated channel of the times of the samples of source, with
// the name, the group, and the description of output, and returns its key. It returns
// an error wrapping query.ErrNotFound when source does not exist, and fails as
// CreateOutput does.
func (w Writer) CreateTimeOf(
	ctx context.Context,
	source channel.Key,
	output channel.Channel,
) (channel.Key, error) {
	text, err := w.svc.channelText(ctx, w.tx, source)
	if err != nil {
		return 0, err
	}
	c := Calculation{Expression: timesOf(text)}
	if _, err = w.CreateOutput(ctx, &c, output); err != nil {
		return 0, err
	}
	return c.Output, nil
}

// TimesOf returns the calculated channels of the times of the samples of source, as
// CreateTimeOf creates one, in key order. It returns an error wrapping
// query.ErrNotFound
// when source does not exist.
func (s *Service) TimesOf(
	ctx context.Context,
	snap gorp.Snapshot,
	source channel.Key,
) (channel.Keys, error) {
	text, err := s.channelText(ctx, snap, source)
	if err != nil {
		return nil, err
	}
	var readers []Calculation
	if err = s.NewRetrieve().
		Where(MatchReads(source)).
		Entries(&readers).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var keys channel.Keys
	for _, c := range readers {
		if c.Expression == timesOf(text) && len(c.Operations) == 0 {
			keys = append(keys, c.Output)
		}
	}
	slices.Sort(keys)
	return keys, nil
}

// timesOf returns the expression of the times of the channel that Arc names by text.
func timesOf(text string) string { return "return time.of(" + text + ")" }

// channelText returns the text by which Arc names the channel with key: its path, in
// quotes when Arc reads the path only in quotes or a symbol of the language takes it.
func (s *Service) channelText(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
) (string, error) {
	var ch channel.Channel
	if err := s.channels.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, snap); err != nil {
		return "", err
	}
	paths, err := channel.Paths(ctx, snap, []channel.Channel{ch})
	if err != nil {
		return "", err
	}
	return parser.ChannelText(channel.PathTexts(paths)[0], func(path string) bool {
		head, _, _ := strings.Cut(path, ".")
		return slices.ContainsFunc(stl.NewSymbols(), func(s *symbol.Symbol) bool {
			return s.Name == head
		})
	}), nil
}

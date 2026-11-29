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
	"fmt"
	"strings"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// NameErrors returns err with each cesium.ChannelError in it naming its channel by
// record: `channel "<name>"`, or `deleted channel <key>` when no record has the key. A
// channel for which visible returns false keeps its key, and a nil visible names every
// channel. The returned error wraps err, so it matches what err matches under errors.Is
// and errors.As.
func (s *Service) NameErrors(
	ctx context.Context,
	err error,
	visible func(Key) bool,
) error {
	keys := set.New[Key]()
	addErrorKeys(keys, err)
	if len(keys) == 0 {
		return err
	}
	var found []Channel
	if rErr := s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](keys.Slice()...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, s.db); rErr != nil {
		s.cfg.L.Warn("failed to name the channels of an error", zap.Error(rErr))
		return err
	}
	labels := make(map[Key]string, len(keys))
	for k := range keys {
		if visible == nil || visible(k) {
			labels[k] = fmt.Sprintf("deleted channel <%d>", k)
		}
	}
	for _, c := range found {
		if _, ok := labels[c.Key()]; ok {
			labels[c.Key()] = fmt.Sprintf("channel %q", c.Name)
		}
	}
	if len(labels) == 0 {
		return err
	}
	return named{err: err, msg: label(err, labels)}
}

// addErrorKeys adds the key of each cesium.ChannelError in err to keys.
func addErrorKeys(keys set.Set[Key], err error) {
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, member := range multi.Unwrap() {
			addErrorKeys(keys, member)
		}
		return
	}
	if ce, ok := errors.AsType[cesium.ChannelError](err); ok {
		keys.Add(Key(ce.Key))
	}
	if wrapper, ok := err.(interface{ Unwrap() error }); ok {
		addErrorKeys(keys, wrapper.Unwrap())
	}
}

// label returns the message of err with each cesium.ChannelError whose key labels holds
// reading that label in place of its key.
func label(err error, labels map[Key]string) string {
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		members := multi.Unwrap()
		messages := make([]string, len(members))
		for i, member := range members {
			messages[i] = label(member, labels)
		}
		return strings.Join(messages, "\n")
	}
	msg := err.Error()
	// An error with the message of the first channel error in it adds no text to that
	// channel error, so it reads as that channel error.
	if ce, ok := errors.AsType[cesium.ChannelError](err); ok && msg == ce.Error() {
		if l, ok := labels[Key(ce.Key)]; ok {
			return l + ": " + label(ce.Err, labels)
		}
	}
	wrapper, ok := err.(interface{ Unwrap() error })
	if !ok {
		return msg
	}
	cause := wrapper.Unwrap()
	if cause == nil {
		return msg
	}
	if prefix, ok := strings.CutSuffix(msg, cause.Error()); ok {
		return prefix + label(cause, labels)
	}
	return msg
}

// named is err with a message that names its channels.
type named struct {
	err error
	msg string
}

// Error implements error.
func (n named) Error() string { return n.msg }

// Unwrap returns the error that n names.
func (n named) Unwrap() error { return n.err }

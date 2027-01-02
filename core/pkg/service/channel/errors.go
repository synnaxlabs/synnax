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
	"slices"
	"strings"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// NameErrors returns err with each channel error in it, from Cesium or from the
// distribution layer, naming its channel by record as `channel "<name>"`. A channel
// with no record, or for which visible returns false, keeps its key. A nil visible
// names every channel with a record. The returned error wraps err, so it matches what
// err matches under errors.Is and errors.As.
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
	if rErr := gorp.BindValues(s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](keys.Slice()...)).
		SkipMissingKeys(), &found).
		Exec(ctx, s.cfg.DB); rErr != nil {
		s.cfg.L.Warn("failed to name the channels of an error", zap.Error(rErr))
		return err
	}
	labels := make(map[Key]string, len(found))
	for _, c := range found {
		if visible == nil || visible(c.Key()) {
			labels[c.Key()] = fmt.Sprintf("channel %q", c.Handle)
		}
	}
	if len(labels) == 0 {
		return err
	}
	return newNamed(err, labels)
}

// WithoutPosition returns err, an error of a write of one channel, without the position
// 0 that starts its path.
func WithoutPosition(err error) error {
	pe, ok := errors.AsType[validate.PathError](err)
	if !ok || len(pe.Path) == 0 || pe.Path[0] != "0" {
		return err
	}
	if len(pe.Path) == 1 {
		return pe.Err
	}
	return validate.PathedError(pe.Err, pe.Path[1:]...)
}

// InFile returns err, an error of a write of one channel, with a path into the file of
// the channel, which has the handle in its name field.
func InFile(err error) error {
	err = WithoutPosition(err)
	pe, ok := errors.AsType[validate.PathError](err)
	if !ok || !slices.Equal(pe.Path, []string{"handle"}) {
		return err
	}
	return validate.PathedError(pe.Err, "name")
}

// addErrorKeys adds the key of each channel error in err to keys.
func addErrorKeys(keys set.Set[Key], err error) {
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		for _, member := range multi.Unwrap() {
			addErrorKeys(keys, member)
		}
		return
	}
	if ce, ok := findChannelError(err); ok {
		keys.Add(ce.key)
	}
	if wrapper, ok := err.(interface{ Unwrap() error }); ok {
		addErrorKeys(keys, wrapper.Unwrap())
	}
}

// ErrorKey returns the key of the first channel error in err, from Cesium or from the
// distribution layer, and false when err holds none. NameErrors can name an error that
// has one.
func ErrorKey(err error) (Key, bool) {
	ce, ok := findChannelError(err)
	return ce.key, ok
}

// channelError is a channel error from Cesium or from the distribution layer.
type channelError struct {
	key   Key
	cause error
	msg   string
}

// findChannelError returns the first channel error in err, the distribution layer's
// before Cesium's, since a distribution error can hold a Cesium one and Cesium never
// holds a distribution one.
func findChannelError(err error) (channelError, bool) {
	if de, ok := errors.AsType[distchannel.Error](err); ok {
		return channelError{key: de.Key, cause: de.Err, msg: de.Error()}, true
	}
	if ce, ok := errors.AsType[cesium.ChannelError](err); ok {
		return channelError{key: Key(ce.Key), cause: ce.Err, msg: ce.Error()}, true
	}
	return channelError{}, false
}

// render returns the message of err without ref, as errors.MessageWithout does, with
// each channel error whose key labels holds reading that label in place of its key. A
// nil ref removes nothing.
func render(err, ref error, labels map[Key]string) string {
	ce, ok := findChannelError(err)
	if !ok {
		return errors.MessageWithout(err, ref)
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		var messages []string
		for _, member := range multi.Unwrap() {
			if msg := render(member, ref, labels); msg != "" {
				messages = append(messages, msg)
			}
		}
		return strings.Join(messages, "\n")
	}
	msg := err.Error()
	// An error with the message of the first channel error in it adds no text to that
	// channel error, so it reads as that channel error.
	if l, ok := labels[ce.key]; ok && msg == ce.msg {
		if causeMsg := render(ce.cause, ref, labels); causeMsg != "" {
			return l + ": " + causeMsg
		}
		return l
	}
	wrapper, ok := err.(interface{ Unwrap() error })
	if !ok {
		return msg
	}
	cause := wrapper.Unwrap()
	prefix, ok := strings.CutSuffix(msg, cause.Error())
	if !ok {
		return msg
	}
	if prefix != "" && !strings.HasSuffix(prefix, ": ") {
		return prefix + render(cause, nil, labels)
	}
	if causeMsg := render(cause, ref, labels); causeMsg != "" {
		return prefix + causeMsg
	}
	return strings.TrimSuffix(prefix, ": ")
}

// named is err with a message that names its channels by labels.
type named struct {
	err    error
	labels map[Key]string
	msg    string
}

func newNamed(err error, labels map[Key]string) named {
	return named{err: err, labels: labels, msg: render(err, nil, labels)}
}

// Error implements error.
func (n named) Error() string { return n.msg }

// Unwrap returns the error that n names.
func (n named) Unwrap() error { return n.err }

// MessageWithout returns the message of n without ref, as errors.MessageWithout returns
// the message of n.err.
func (n named) MessageWithout(ref error) string { return render(n.err, ref, n.labels) }

// As sets a *validate.PathError target to the path error in n with its error named, so
// that an encoder of the path error sends the names.
func (n named) As(target any) bool {
	p, ok := target.(*validate.PathError)
	if !ok {
		return false
	}
	pathErr, ok := errors.AsType[validate.PathError](n.err)
	if !ok {
		return false
	}
	*p = validate.PathError{Path: pathErr.Path, Err: newNamed(pathErr.Err, n.labels)}
	return true
}

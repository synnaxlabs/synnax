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
	"context"
	"maps"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Write is a write of one ICD message, at a path of a task config.
type Write struct {
	// Path is the path of the write message in its config, such as targets.0.message.
	Path []string
	// Name names the write in an error, such as target plant/x, or is empty for a write
	// with no name.
	Name string
	// ICD is the key of the ICD that holds the message.
	ICD icd.Key
	// Message is the message to send and the binding of each field.
	Message icd.WriteMessage
	// Framed is true when the task frames the message on a byte stream with the framing
	// of the ICD, so an edit to the framing changes the hash.
	Framed bool
	// Request is true when a read task sends the message as a request, which has no
	// command channels. A request takes no channel binding, and a request with no
	// bindings sends the defaults of its fields.
	Request bool
	// HTTP is true when an HTTP task sends the message as the body of the HTTP request
	// of the message. The message must then have an HTTP request, and a value binding
	// may fill a parameter of it. An edit to the request changes the hash.
	HTTP bool
}

// ToTopic returns the write that sends message to topic for the target at index i of a
// config.
func ToTopic(i int, topic string, key icd.Key, message icd.WriteMessage) Write {
	w := Write{
		Path:    []string{"targets", strconv.Itoa(i), "message"},
		ICD:     key,
		Message: message,
	}
	if topic != "" {
		w.Name = "target " + topic
	}
	return w
}

// Resolver checks and hashes writes against the ICDs and the channels that they name.
type Resolver struct {
	icds     *icd.Service
	channels icdv0.Channels
}

// NewResolver returns a Resolver that retrieves ICDs from icds and channels with
// channels.
func NewResolver(icds *icd.Service, channels icdv0.Channels) Resolver {
	return Resolver{icds: icds, channels: channels}
}

// NewChecker returns the Checker of writes and of tags, the channels that a task takes
// beyond the bindings of writes. It holds each ICD from icds or else retrieved through
// snap, the enumerations that their fields link from enumerations or else retrieved
// through snap, and the channels of the bindings and the tags. icds and enumerations
// hold what a write has yet to create. An ICD, an enumeration, or a channel that does
// not exist is absent.
func (r Resolver) NewChecker(
	ctx context.Context,
	snap gorp.Snapshot,
	writes []Write,
	tags []channel.Key,
	icds map[icd.Key]icd.ICD,
	enumerations []enumeration.Enumeration,
) (Checker, error) {
	c := Checker{icds: make(map[icd.Key]icd.ICD, len(icds))}
	maps.Copy(c.icds, icds)
	var (
		icdKeys     []icd.Key
		channelKeys = slices.Clone(tags)
	)
	for _, w := range writes {
		if _, ok := c.icds[w.ICD]; !ok {
			icdKeys = append(icdKeys, w.ICD)
		}
		for _, b := range ChannelBindings(w.Message) {
			if b.Channel != 0 {
				channelKeys = append(channelKeys, b.Channel)
			}
		}
	}
	if len(icdKeys) > 0 {
		found, err := r.icds.NewRetrieve().
			Where(icd.MatchKeys(lo.Uniq(icdKeys)...)).
			SkipMissingKeys().
			ByKey(ctx, snap)
		if err != nil {
			return Checker{}, err
		}
		maps.Copy(c.icds, found)
	}
	var err error
	if len(channelKeys) > 0 {
		if c.channels, err = r.channels(ctx, snap, lo.Uniq(channelKeys)); err != nil {
			return Checker{}, err
		}
	}
	held := slices.Collect(maps.Values(c.icds))
	found, err := r.icds.Enumerations(ctx, snap, held...)
	if err != nil {
		return Checker{}, err
	}
	c.enumerations = lo.Assign(
		found,
		lo.KeyBy(enumerations, func(en enumeration.Enumeration) enumeration.Key {
			return en.Key
		}),
	)
	return c, nil
}

// Check checks the encoder of each of writes, built from its ICD, from icds or else
// retrieved through snap, and the data types of the channels that the lookup finds.
// enumerations holds the enumerations that a write has yet to create, as in NewChecker.
// It skips a write whose ICD does not exist, which the reference check of the write
// reports. It also saves a write with no bindings of a message that its ICD holds as a
// draft, while a user builds the message, and CheckBound reports it. A request is never
// a draft. It passes the error of a draft to keep but goes on past it, so a later save
// can keep that break. It checks each write fully, and returns the first validation
// error that keep, when not nil, does not go on past. Each error is at the path of the
// value that the user changes to fix it: the binding of a field, the key of a field
// under the bindings when no binding names it, or the message key for an error of the
// ICD alone. The error of a message that its ICD lacks names the write.
func (r Resolver) Check(
	ctx context.Context,
	snap gorp.Snapshot,
	writes []Write,
	icds map[icd.Key]icd.ICD,
	enumerations []enumeration.Enumeration,
	keep func(err error) bool,
) error {
	c, err := r.NewChecker(ctx, snap, writes, nil, icds, enumerations)
	if err != nil {
		return err
	}
	dataTypes := lo.MapValues(
		c.channels,
		func(ch icdv0.Channel, _ channel.Key) telem.DataType { return ch.DataType },
	)
	for _, w := range writes {
		ic, ok := c.icds[w.ICD]
		if !ok {
			continue
		}
		if !w.Request && unfilled(ic, w.Message) {
			if keep != nil {
				msg, _ := ic.Message(w.Message.Message)
				keep(validate.PathError{
					Err:  unsent(msg),
					Path: slices.Concat(w.Path, []string{"message"}),
				})
			}
			continue
		}
		if err = check(w, ic, dataTypes, c.enumerations, keep); err != nil {
			return err
		}
	}
	return nil
}

// CheckBound returns a validation error at the path of the message of the first of
// writes that Check skips: a write with no bindings, which a task cannot start with. It
// reads each ICD through snap, and skips a write of an ICD or a message that does not
// exist, which Check reports, and a request.
func (r Resolver) CheckBound(
	ctx context.Context,
	snap gorp.Snapshot,
	writes []Write,
) error {
	keys := lo.FilterMap(writes, func(w Write, _ int) (icd.Key, bool) {
		return w.ICD, !w.Request && len(w.Message.Bindings) == 0
	})
	if len(keys) == 0 {
		return nil
	}
	icds, err := r.icds.NewRetrieve().
		Where(icd.MatchKeys(lo.Uniq(keys)...)).
		SkipMissingKeys().
		ByKey(ctx, snap)
	if err != nil {
		return err
	}
	for _, w := range writes {
		ic, ok := icds[w.ICD]
		if w.Request || !ok || !unfilled(ic, w.Message) {
			continue
		}
		msg, _ := ic.Message(w.Message.Message)
		return validate.PathedError(unsent(msg), w.Path...)
	}
	return nil
}

// Checker holds the ICDs, the enumerations, and the channels of the writes of one task
// config, read from one snapshot.
type Checker struct {
	icds         map[icd.Key]icd.ICD
	enumerations map[enumeration.Key]enumeration.Enumeration
	channels     map[channel.Key]icdv0.Channel
}

// Payloads returns the Payloads of wm, a message of the ICD with key that a task sends.
// name names the sender in each skip description. It returns a validation error when
// the ICD or a command channel does not exist, or when wm does not build from the ICD.
func (c Checker) Payloads(
	wm icd.WriteMessage,
	key icd.Key,
	name string,
) (*Payloads, error) {
	ic, ok := c.icds[key]
	if !ok {
		return nil, errors.Wrapf(
			validate.ErrValidation, "icd: ICD %s does not exist", key,
		)
	}
	return newPayloads(wm, ic, c.channels, c.enumerations, name)
}

// Channels returns the channels of the bindings and the tags, by key. A channel that
// does not exist is absent.
func (c Checker) Channels() map[channel.Key]icdv0.Channel { return c.channels }

// unfilled reports whether wm has no bindings and sends a message that ic holds.
func unfilled(ic icd.ICD, wm icd.WriteMessage) bool {
	if len(wm.Bindings) > 0 {
		return false
	}
	_, ok := ic.Message(wm.Message)
	return ok
}

// Hash writes to h the payload of each ICD message that writes send, retrieved through
// snap, the replies and the reply time of each request, and the HTTP request of each
// HTTP write, so an edit to the format of one changes the hash. A write of a message
// that its ICD lacks writes only that the message is absent. Hash returns
// query.ErrNotFound when an ICD of writes does not exist.
func (r Resolver) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	writes []Write,
) error {
	if len(writes) == 0 {
		return nil
	}
	keys := lo.Uniq(lo.Map(writes, func(w Write, _ int) icd.Key { return w.ICD }))
	icds, err := r.icds.NewRetrieve().Where(icd.MatchKeys(keys...)).ByKey(ctx, snap)
	if err != nil {
		return err
	}
	enumerations, err := r.icds.Enumerations(
		ctx, snap, slices.Collect(maps.Values(icds))...,
	)
	if err != nil {
		return err
	}
	for _, w := range writes {
		if w.Framed {
			if err := icd.HashFraming(h, icds[w.ICD]); err != nil {
				return err
			}
		}
		err = icd.HashMessage(h, icds[w.ICD], w.Message.Message, enumerations)
		if err != nil {
			return err
		}
		if w.Request {
			icd.HashReplies(h, icds[w.ICD], w.Message.Message)
		}
		if w.HTTP {
			if err = icd.HashHTTP(h, icds[w.ICD], w.Message.Message); err != nil {
				return err
			}
		}
	}
	return nil
}

// HashChannels writes to h the data type of the command channel of each binding of
// writes, read through snap, so a change to the data type of a bound channel changes
// the hash. A binding of a channel that a client has yet to create writes nothing.
func (r Resolver) HashChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	writes []Write,
) error {
	var keys []channel.Key
	for _, w := range writes {
		for _, b := range w.Message.Bindings {
			if cb, ok := b.Variant.(icd.ChannelWriteBinding); ok && cb.Channel != 0 {
				keys = append(keys, cb.Channel)
			}
		}
	}
	return icd.HashChannelTypes(ctx, snap, h, r.channels, keys)
}

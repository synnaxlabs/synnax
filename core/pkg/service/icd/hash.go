// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"context"
	"encoding/json/v2"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/content"
)

// HashMessage writes to h the payload of the message of ic with key, and the value of
// the entry of each word of its fields from enumerations, so an edit to its format or
// to a value changes the hash. When ic lacks the message, it writes only that the
// message is absent. It returns the error of WordValues.
func HashMessage(
	h *content.Hash,
	ic ICD,
	key MessageKey,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) error {
	m, ok := ic.Message(key)
	h.Bool(ok)
	if !ok {
		return nil
	}
	b, err := json.Marshal(m.Payload, json.Deterministic(true))
	if err != nil {
		return err
	}
	h.Bytes(b)
	jp, ok := m.Payload.Variant.(JSONPayload)
	if !ok {
		return nil
	}
	for _, f := range jp.Fields {
		st := StatesOf(f)
		if st == nil {
			continue
		}
		values, err := WordValues(*st, enumerations)
		if err != nil {
			return err
		}
		for _, v := range values {
			h.Float(v)
		}
	}
	return nil
}

// HashReplies writes to h the replies and the reply time of the message of ic with key,
// which a task that sends the message as a request waits for, so an edit to either
// changes the hash. It writes only that the message is absent when ic lacks it.
func HashReplies(h *content.Hash, ic ICD, key MessageKey) {
	m, ok := ic.Message(key)
	h.Bool(ok)
	if !ok {
		return
	}
	h.Len(len(m.Replies))
	for _, r := range m.Replies {
		h.String(r.String())
	}
	h.Bool(m.ReplyTime != nil)
	if m.ReplyTime != nil {
		h.Uint(uint64(*m.ReplyTime))
	}
}

// HashHTTP writes to h the HTTP request of the message of ic with key, which a task
// sends with the message, so an edit to its method, path, parameters, or idempotence
// changes the hash. It writes only that the message is absent when ic lacks it.
func HashHTTP(h *content.Hash, ic ICD, key MessageKey) error {
	m, ok := ic.Message(key)
	h.Bool(ok)
	if !ok {
		return nil
	}
	h.Bool(m.HTTP != nil)
	if m.HTTP == nil {
		return nil
	}
	b, err := json.Marshal(*m.HTTP, json.Deterministic(true))
	if err != nil {
		return err
	}
	h.Bytes(b)
	return nil
}

// HashChannelTypes writes to h the data type of each channel of keys, read through snap
// with channels, so a change to the data type of a bound channel changes the hash. For
// a key with no channel, it writes only that the channel is absent.
func HashChannelTypes(
	ctx context.Context,
	snap gorp.Snapshot,
	h *content.Hash,
	channels v0.Channels,
	keys []channel.Key,
) error {
	if len(keys) == 0 {
		return nil
	}
	found, err := channels(ctx, snap, keys)
	if err != nil {
		return err
	}
	for _, key := range keys {
		ch, ok := found[key]
		h.Bool(ok)
		if ok {
			h.String(string(ch.DataType))
		}
	}
	return nil
}

// HashedTables returns the tables of the records that the hash of an ICD message
// depends on: ICDs, the enumerations that their fields link, and the scales of the read
// bindings.
func HashedTables() []string {
	return append(scale.HashedTables(), tableName, "enumeration")
}

// HashFraming writes to h the framing of ic, so an edit to how ic splits a byte stream
// changes the hash.
func HashFraming(h *content.Hash, ic ICD) error {
	h.Bool(ic.Framing != nil)
	if ic.Framing == nil {
		return nil
	}
	b, err := json.Marshal(*ic.Framing, json.Deterministic(true))
	if err != nil {
		return err
	}
	h.Bytes(b)
	return nil
}

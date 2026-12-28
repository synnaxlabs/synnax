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
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strconv"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
)

// createBody is a CreateRequest as a client sends it.
type createBody struct {
	Channels             []createEntry `json:"channels"`
	RetrieveIfNameExists bool          `json:"retrieve_if_name_exists"`
}

// createEntry is a channel of a createBody. A client of v0.62 can still send the fields
// of an index, which a channel does not have.
type createEntry struct {
	Channel
	IsIndex bool        `json:"is_index"`
	Index   channel.Key `json:"index"`
}

// UnmarshalJSONFrom decodes the request. Create refuses one that sent an index.
func (r *CreateRequest) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	var body createBody
	if err := json.UnmarshalDecode(dec, &body); err != nil {
		return err
	}
	*r = body.request()
	return nil
}

// DecodeMsgpack decodes the request. Create refuses one that sent an index.
func (r *CreateRequest) DecodeMsgpack(dec *msgpack.Decoder) error {
	var body createBody
	if err := dec.Decode(&body); err != nil {
		return err
	}
	*r = body.request()
	return nil
}

func (b createBody) request() CreateRequest {
	r := CreateRequest{
		RetrieveIfNameExists: b.RetrieveIfNameExists,
		refused:              refuseIndexes(b.Channels),
	}
	if b.Channels != nil {
		r.Channels = make([]Channel, len(b.Channels))
	}
	for i, entry := range b.Channels {
		r.Channels[i] = entry.Channel
	}
	return r
}

// refuseIndexes returns a validation error for the first of entries that is an index or
// names one.
func refuseIndexes(entries []createEntry) error {
	for i, entry := range entries {
		var field string
		switch {
		case entry.IsIndex:
			field = "is_index"
		case entry.Index != 0:
			field = "index"
		default:
			continue
		}
		return validate.PathedError(validate.Errorf(
			"a new channel has no index: give the time of its samples as `time` in "+
				"each write, and read it with `frame.time(channel)`",
		), strconv.Itoa(i), field)
	}
	return nil
}

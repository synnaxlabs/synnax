// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icd "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// ResolveWriteConfig moves the staged request, channel, and fields of each endpoint of
// cfg into a new ICD named name, with one JSON message per endpoint, named after its
// method and path. The message holds the request, with an open parameter for each
// header and query parameter, whose value the write of the endpoint binds. Each
// Content-Type header drops, as the message sends the type that v0.62.1 always sent.
// It sets the ICD and message of each endpoint and clears cfg.Inline. A channel
// that snap does not hold binds no channel, but the data type of a new one. A channel
// field with enum values gets states through intern, as icd.LiftWrite gives them.
// ResolveWriteConfig returns false and no ICD when cfg stages nothing. note receives
// the path of a field in cfg and each change to what the field sends.
func ResolveWriteConfig(
	ctx context.Context,
	snap gorp.Snapshot,
	channels icdv0.Channels,
	name string,
	cfg *WriteConfig,
	intern icd.Intern,
	note func(path, change string),
) (icd.ICD, bool, error) {
	if cfg.Inline == nil {
		return icd.ICD{}, false, nil
	}
	staged := cfg.Inline.Endpoints
	found, err := channels.Of(
		ctx,
		snap,
		lo.Map(staged, func(e InlineWriteEndpoint, _ int) icdv0.InlineField {
			return icdv0.InlineField{Channel: e.Channel.Channel}
		}),
	)
	if err != nil {
		return icd.ICD{}, false, err
	}
	ic := icd.ICD{
		Key:      uuid.New(),
		Name:     name,
		Messages: make([]icd.Message, len(staged)),
	}
	names := make(set.Set[string])
	for i, e := range staged {
		at, err := stagedIndex(cfg.Endpoints, e.Key, func(ep WriteEndpoint) string {
			return ep.Key
		})
		if err != nil {
			return icd.ICD{}, false, err
		}
		ep := &cfg.Endpoints[at]
		path := "endpoints." + strconv.Itoa(at)
		r := stagedWriteRequest(e)
		if err = r.repair(true, path, note); err != nil {
			return icd.ICD{}, false, err
		}
		msg, write, err := icd.LiftWrite(
			ctx,
			inlineWrite(e, r.requestName(), path, note),
			found,
			name,
			intern,
			note,
		)
		if err != nil {
			return icd.ICD{}, false, err
		}
		msg.Name = icdv0.UniqueName(names, r.requestName())
		liftWriteRequest(r, &msg, &write)
		ic.Messages[i] = msg
		ep.ICD, ep.Message = new(ic.Key), &write
	}
	cfg.Inline = nil
	return ic, true, nil
}

// stagedWriteRequest returns the request of e, which has no body.
func stagedWriteRequest(e InlineWriteEndpoint) stagedRequest {
	return stagedRequest{
		method:      e.Method,
		path:        e.Path,
		headers:     e.Headers,
		queryParams: e.QueryParams,
	}
}

// stagedIndex returns the index in endpoints of the endpoint whose key is key, the key
// of a staged endpoint, or an error when there is none.
func stagedIndex[E any](endpoints []E, key string, keyOf func(E) string) (int, error) {
	at := slices.IndexFunc(endpoints, func(ep E) bool { return keyOf(ep) == key })
	if at < 0 {
		return 0, errors.Newf(
			"staged endpoint %s is not an endpoint of the config",
			key,
		)
	}
	return at, nil
}

// inlineWrite returns the write of e, which sends request, for the lift. path is the
// path of e's endpoint in its config. note receives each field that the lift drops.
func inlineWrite(
	e InlineWriteEndpoint,
	request string,
	path string,
	note func(path, change string),
) icd.InlineWrite {
	fields := make([]icd.InlineWriteField, 0, len(e.Fields))
	for j, f := range e.Fields {
		fieldPath := path + ".fields." + strconv.Itoa(j)
		switch v := f.Variant.(type) {
		case StaticWriteField:
			fields = append(fields, icd.StaticInlineField{
				Path:    fieldPath,
				Pointer: v.Pointer,
				Value:   v.Value,
			})
		case GeneratedWriteField:
			fields = append(fields, icd.GeneratedInlineField{
				Path:       fieldPath,
				Pointer:    v.Pointer,
				Generator:  v.Generator,
				TimeFormat: v.TimeFormat,
			})
		case nil:
			note(fieldPath, "a null field was dropped")
		default:
			panic(fmt.Sprintf("unknown write field variant %T", f.Variant))
		}
	}
	c := e.Channel
	return icd.InlineWrite{
		Target: request,
		Channel: icd.InlineChannelField{
			Path:       path + ".channel",
			Pointer:    c.Pointer,
			JSONType:   c.JSONType,
			Channel:    c.Channel,
			Name:       c.Name,
			DataType:   c.DataType,
			TimeFormat: c.TimeFormat,
			EnumValues: c.EnumValues,
		},
		Fields: fields,
	}
}

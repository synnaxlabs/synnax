// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"context"
	"slices"
	"strconv"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// readResolver resolves read configs against the ICDs and channels they read.
type readResolver struct {
	icds         *icd.Service
	enumerations *enumeration.Service
	channels     icdv0.Channels
	servers      *server.Service
	reads        read.Resolver
	ins          alamos.Instrumentation
}

// resolve moves the inline fields of cfg into a new ICD named name, then checks each
// endpoint of cfg against its ICD and its channels, read through snap. It returns the
// write that creates the ICD and the enumerations of its fields, or nil when cfg holds
// no inline fields.
func (r readResolver) resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	name string,
	stored, cfg *ReadConfig,
) (func(context.Context, gorp.Tx) error, error) {
	keep, err := config.Ratchet(
		stored,
		cfg,
		func(c *ReadConfig, keep config.Keep) error {
			return r.check(ctx, snap, c, nil, nil, keep)
		},
	)
	if err != nil {
		return nil, err
	}
	in := enumeration.NewPendingInterner()
	ic, ok, err := v5.ResolveReadConfig(
		ctx, snap, r.channels, name, cfg, in.Intern, v5.NoteLift(r.ins, cfg.Key),
	)
	if err != nil {
		return nil, err
	}
	icds := make(map[icd.Key]icd.ICD)
	if ok {
		icds[ic.Key] = ic
	}
	err = r.check(ctx, snap, cfg, icds, in.Pending(), keep)
	if err != nil || !ok {
		return nil, err
	}
	return func(ctx context.Context, tx gorp.Tx) error {
		err := r.enumerations.NewWriter(tx).CreateMany(ctx, in.Pending())
		if err != nil {
			return err
		}
		return r.icds.NewWriter(tx).Create(ctx, &ic)
	}, nil
}

// hash writes to h how the Driver connects to the server of cfg, and the payload of
// each ICD message that an enabled endpoint of cfg reads, so an edit to either changes
// the config hash of the task.
func (r readResolver) hash(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
	h *content.Hash,
) error {
	if err := r.servers.Hash(ctx, snap, h, cfg.Device); err != nil {
		return err
	}
	return r.reads.Hash(ctx, snap, h, readsOf(cfg))
}

// checkReferences checks each enabled endpoint of cfg against its ICD and its channels,
// read through snap, as resolve does for a config that lifts nothing. It also checks
// that each message of the endpoint binds a field and that each header names a channel.
func (r readResolver) checkReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) error {
	if err := r.check(ctx, snap, cfg, nil, nil, nil); err != nil {
		return err
	}
	if err := checkHeaderChannels(cfg); err != nil {
		return err
	}
	return r.reads.CheckBound(ctx, snap, readsOf(cfg))
}

// checkHeaderChannels returns a validation error for the first header of an enabled
// endpoint of cfg that names no channel. A save keeps such a header, so a person can
// pick its channel later, but the task cannot run with it.
func checkHeaderChannels(cfg *ReadConfig) error {
	for i, ep := range cfg.Endpoints {
		if ep.Disabled {
			continue
		}
		for j, h := range ep.ResponseHeaders {
			if h.Channel != nil {
				continue
			}
			return validate.PathedError(
				validate.Errorf(
					"header %q of %s has no channel",
					h.Name, endpointName(string(ep.Method), ep.Path),
				),
				"endpoints", strconv.Itoa(i),
				"response_headers", strconv.Itoa(j), "channel",
			)
		}
	}
	return nil
}

// check checks each enabled endpoint of cfg against its ICD, from icds or else read
// through snap, and its channels, as read.Resolver.Check does. It also checks that the
// status and header channels of each endpoint can hold their values and that no other
// endpoint writes them or their index channels. enumerations holds the enumerations
// that a write has yet to create. It goes on past each error that keep, when not nil,
// keeps.
func (r readResolver) check(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
	icds map[icd.Key]icd.ICD,
	enumerations []enumeration.Enumeration,
	keep config.Keep,
) error {
	reads := readsOf(cfg)
	c, err := r.reads.NewChecker(
		ctx, snap, reads, responseChannelsOf(cfg), icds, enumerations,
	)
	if err != nil {
		return err
	}
	if err = c.Check(reads, keep); err != nil {
		return err
	}
	for i, ep := range cfg.Endpoints {
		if ep.Disabled {
			continue
		}
		prefix := []string{"endpoints", strconv.Itoa(i)}
		if ep.StatusChannel != nil {
			path := slices.Concat(prefix, []string{"status_channel"})
			err = checkResponseChannel(c, *ep.StatusChannel, prefix, path, true)
			if err != nil && (keep == nil || !keep(err)) {
				return err
			}
		}
		for j, h := range ep.ResponseHeaders {
			if h.Channel == nil {
				continue
			}
			path := slices.Concat(
				prefix,
				[]string{"response_headers", strconv.Itoa(j), "channel"},
			)
			err = checkResponseChannel(c, *h.Channel, prefix, path, false)
			if err != nil && (keep == nil || !keep(err)) {
				return err
			}
		}
	}
	return nil
}

// checkResponseChannel checks key, the status channel of the endpoint at prefix when
// status is true and else one of its header channels, at path, and claims it and its
// index channel in c. It returns a validation error when key is an index channel or
// cannot hold the value, or when another endpoint or a message writes key or its index
// channel.
func checkResponseChannel(
	c read.Checker,
	key channel.Key,
	prefix, path []string,
	status bool,
) error {
	if ch, ok := c.Channel(key); ok && !ch.Index {
		if status && !holdsNumber(ch.DataType) {
			return validate.PathedError(validate.Errorf(
				"channel %s holds %s values, so it cannot hold a status code",
				ch.Name, ch.DataType,
			), path...)
		}
		if !status && !holdsHeader(ch.DataType) {
			return validate.PathedError(validate.Errorf(
				"channel %s holds %s values, so it cannot hold a header value",
				ch.Name, ch.DataType,
			), path...)
		}
	}
	if err := c.Tag(key, path, holdsAny); err != nil {
		return err
	}
	return c.ClaimIndex(key, prefix, path)
}

// numberTypes holds the data types of channels that hold numbers.
var numberTypes = []telem.DataType{
	telem.Float64T, telem.Float32T,
	telem.Int8T, telem.Int16T, telem.Int32T, telem.Int64T,
	telem.Uint8T, telem.Uint16T, telem.Uint32T, telem.Uint64T,
}

// holdsNumber reports whether a channel of data type dt holds numbers.
func holdsNumber(dt telem.DataType) bool { return slices.Contains(numberTypes, dt) }

// holdsHeader reports whether a channel of data type dt can hold the value of a header:
// text, a number, or a timestamp.
func holdsHeader(dt telem.DataType) bool {
	return holdsNumber(dt) || dt == telem.StringT || dt == telem.TimestampT
}

// holdsAny reports true for each data type.
func holdsAny(telem.DataType) bool { return true }

// responseChannelsOf returns the status and header channels of each enabled endpoint of
// cfg.
func responseChannelsOf(cfg *ReadConfig) []channel.Key {
	var keys []channel.Key
	for _, ep := range cfg.Endpoints {
		if ep.Disabled {
			continue
		}
		if ep.StatusChannel != nil {
			keys = append(keys, *ep.StatusChannel)
		}
		for _, h := range ep.ResponseHeaders {
			if h.Channel != nil {
				keys = append(keys, *h.Channel)
			}
		}
	}
	return keys
}

// detachReferences removes from the endpoints of cfg each binding of a field that its
// ICD, read through snap, no longer holds.
func (r readResolver) detachReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) (bool, error) {
	return read.DetachEach(
		ctx,
		snap,
		r.reads,
		cfg.Endpoints,
		func(ep ReadEndpoint) (icd.Key, []icd.ReadMessage, bool) {
			if ep.ICD == nil {
				return icd.Key{}, nil, false
			}
			return *ep.ICD, ep.Messages, true
		},
		func(ep ReadEndpoint, msgs []icd.ReadMessage) ReadEndpoint {
			ep.Messages = msgs
			return ep
		},
	)
}

// endpointName names an endpoint in an error as the task tree of the Console shows it:
// "endpoint GET /a", or "new GET endpoint" for an empty path, which reads the base URL
// of the device.
func endpointName(method, path string) string {
	if path == "" {
		return "new " + method + " endpoint"
	}
	return "endpoint " + method + " " + path
}

// readsOf returns the read of each enabled endpoint of cfg that names an ICD.
func readsOf(cfg *ReadConfig) []read.Read {
	var reads []read.Read
	for i, ep := range cfg.Endpoints {
		if !ep.Disabled && ep.ICD != nil {
			reads = append(reads, read.Read{
				Path:     []string{"endpoints", strconv.Itoa(i)},
				Name:     endpointName(string(ep.Method), ep.Path),
				ICD:      *ep.ICD,
				Messages: ep.Messages,
			})
		}
	}
	return reads
}

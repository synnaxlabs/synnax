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
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// slotPrefix returns the prefix of the names of the channels that a deploy makes for an
// endpoint that sends request wm of ic, to the server with key.
func slotPrefix(
	ctx context.Context,
	snap gorp.Snapshot,
	servers *server.Service,
	key *server.Key,
) (func(ic icd.ICD, wm *icd.WriteMessage) string, error) {
	if key == nil {
		return nil, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "choose a server"), "device",
		)
	}
	var srv server.Server
	if err := servers.NewRetrieve().
		Where(server.MatchKeys(*key)).
		Entry(&srv).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	name := channel.EscapeName(srv.Name)
	return func(ic icd.ICD, wm *icd.WriteMessage) string {
		if wm == nil {
			return name
		}
		_, path, _ := requestOf(ic, *wm)
		if path == "" {
			return name
		}
		return name + channel.EscapeName(path)
	}, nil
}

func readICD(ep ReadEndpoint) *icd.Key { return ep.ICD }

func writeICD(ep WriteEndpoint) *icd.Key { return ep.ICD }

// endpointICDs returns the ICD that icdOf gives for each of eps that names one.
func endpointICDs[E any](eps []E, icdOf func(E) *icd.Key) []icd.Key {
	var keys []icd.Key
	for _, ep := range eps {
		if key := icdOf(ep); key != nil {
			keys = append(keys, *key)
		}
	}
	return lo.Uniq(keys)
}

// slots returns the channel of each field that an endpoint of cfg reads.
func (r readResolver) slots(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) ([]config.Slot, error) {
	prefix, err := slotPrefix(ctx, snap, r.servers, cfg.Device)
	if err != nil {
		return nil, err
	}
	icds, err := icdsOf(ctx, snap, r.icds, endpointICDs(cfg.Endpoints, readICD), nil)
	if err != nil {
		return nil, err
	}
	var reads []read.SlotRead
	for i, ep := range cfg.Endpoints {
		if ep.ICD != nil {
			reads = append(reads, read.SlotRead{
				Read:     readOf(i, ep, icds),
				Keys:     []string{"endpoints", ep.Key},
				Prefix:   prefix(icds[*ep.ICD], ep.Request),
				Disabled: ep.Disabled,
			})
		}
	}
	return r.reads.Slots(ctx, snap, reads)
}

// slots returns the command channel of each field that an endpoint of cfg sends.
func (r writeResolver) slots(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
) ([]config.Slot, error) {
	prefix, err := slotPrefix(ctx, snap, r.servers, cfg.Device)
	if err != nil {
		return nil, err
	}
	icds, err := icdsOf(ctx, snap, r.icds, endpointICDs(cfg.Endpoints, writeICD), nil)
	if err != nil {
		return nil, err
	}
	var writes []write.SlotWrite
	for i, ep := range cfg.Endpoints {
		if ep.ICD != nil && ep.Message != nil {
			writes = append(writes, write.SlotWrite{
				Write: write.Write{
					Path:    []string{"endpoints", strconv.Itoa(i), "message"},
					ICD:     *ep.ICD,
					Message: *ep.Message,
					HTTP:    true,
				},
				Keys:     []string{"endpoints", ep.Key, "message"},
				Prefix:   prefix(icds[*ep.ICD], ep.Message),
				Disabled: ep.Disabled,
			})
		}
	}
	return r.writes.Slots(ctx, snap, writes)
}

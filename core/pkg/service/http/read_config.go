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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/content"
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
			return r.reads.Check(ctx, snap, readsOf(c), nil, nil, keep)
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
	err = r.reads.Check(ctx, snap, readsOf(cfg), icds, in.Pending(), keep)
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
// that each message of the endpoint binds a field.
func (r readResolver) checkReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) error {
	reads := readsOf(cfg)
	if err := r.reads.Check(ctx, snap, reads, nil, nil, nil); err != nil {
		return err
	}
	return r.reads.CheckBound(ctx, snap, reads)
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

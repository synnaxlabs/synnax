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
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/validate"
)

// writeResolver resolves write configs against the ICDs and channels they write.
type writeResolver struct {
	icds         *icd.Service
	enumerations *enumeration.Service
	channels     icdv0.Channels
	servers      *server.Service
	writes       write.Resolver
	ins          alamos.Instrumentation
}

// resolve moves the staged request, channel, and fields of cfg, which a config from
// before ICDs holds, into a new ICD named name, and returns the write that creates it
// and the
// enumerations of its fields. A stored or imported config always converts, so only a
// config that stages nothing is checked: each enabled endpoint against its ICD and its
// channels, read through snap, with the Keep that config.Ratchet returns for stored.
func (r writeResolver) resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	name string,
	stored, cfg *WriteConfig,
) (func(context.Context, gorp.Tx) error, error) {
	in := enumeration.NewPendingInterner()
	ic, ok, err := v5.ResolveWriteConfig(
		ctx, snap, r.channels, name, cfg, in.Intern, v5.NoteWriteLift(r.ins, cfg.Key),
	)
	if err != nil {
		return nil, err
	}
	if ok {
		return func(ctx context.Context, tx gorp.Tx) error {
			err := r.enumerations.NewWriter(tx).CreateMany(ctx, in.Pending())
			if err != nil {
				return err
			}
			return r.icds.NewWriter(tx).Create(ctx, &ic)
		}, nil
	}
	keep, err := config.Ratchet(
		stored,
		cfg,
		func(c *WriteConfig, keep config.Keep) error {
			return r.check(ctx, snap, c, keep)
		},
	)
	if err != nil {
		return nil, err
	}
	return nil, r.check(ctx, snap, cfg, keep)
}

// hash writes to h how the Driver connects to the server of cfg, and the payload of the
// ICD message that each enabled endpoint of cfg sends, with the HTTP request of the
// message, so an edit to any of them changes the config hash of the task.
func (r writeResolver) hash(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
	h *content.Hash,
) error {
	if err := r.servers.Hash(ctx, snap, h, cfg.Device); err != nil {
		return err
	}
	writes, _, err := r.writesOf(ctx, snap, cfg)
	if err != nil {
		return err
	}
	return r.writes.Hash(ctx, snap, h, writes)
}

// checkReferences checks each enabled endpoint of cfg against its ICD and its channels,
// read through snap. It also refuses an endpoint with no message or no bindings, which
// resolve saves as a draft.
func (r writeResolver) checkReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
) error {
	for i, ep := range cfg.Endpoints {
		if !ep.Disabled && ep.Message == nil {
			return validate.PathedError(
				validate.Errorf("required for an enabled endpoint"),
				"endpoints", strconv.Itoa(i), "message",
			)
		}
	}
	writes, icds, err := r.writesOf(ctx, snap, cfg)
	if err != nil {
		return err
	}
	if err = r.writes.Check(ctx, snap, writes, icds, nil, nil); err != nil {
		return err
	}
	return r.writes.CheckBound(ctx, snap, writes)
}

// check checks each enabled endpoint of cfg against its ICD and its channels, read
// through snap, and goes on past each error that keep keeps.
func (r writeResolver) check(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
	keep config.Keep,
) error {
	writes, icds, err := r.writesOf(ctx, snap, cfg)
	if err != nil {
		return err
	}
	return r.writes.Check(ctx, snap, writes, icds, nil, keep)
}

// detachReferences removes from the endpoints of cfg each binding of a field that its
// ICD, read through snap, no longer holds.
func (r writeResolver) detachReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
) (bool, error) {
	return write.DetachEach(
		ctx,
		snap,
		r.writes,
		cfg.Endpoints,
		func(ep WriteEndpoint) (icd.Key, icd.WriteMessage, bool) {
			if ep.ICD == nil || ep.Message == nil {
				return icd.Key{}, icd.WriteMessage{}, false
			}
			return *ep.ICD, *ep.Message, true
		},
		func(ep WriteEndpoint, wm icd.WriteMessage) WriteEndpoint {
			ep.Message = &wm
			return ep
		},
	)
}

// detachMessages clears the message of each endpoint of cfg that names no ICD, as a
// normalize leaves one whose ICD the Core lacks.
func detachMessages(_ context.Context, _ gorp.Tx, cfg *WriteConfig) error {
	for i := range cfg.Endpoints {
		if cfg.Endpoints[i].ICD == nil {
			cfg.Endpoints[i].Message = nil
		}
	}
	return nil
}

// writesOf returns the write of each enabled endpoint of cfg that names an ICD, named
// after the HTTP request of its message, and the ICDs that they name, read through
// snap. It returns a validation error for an endpoint that names only one of an ICD and
// a message.
func (r writeResolver) writesOf(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
) ([]write.Write, map[icd.Key]icd.ICD, error) {
	var keys []icd.Key
	for i, ep := range cfg.Endpoints {
		path := []string{"endpoints", strconv.Itoa(i)}
		switch {
		case ep.ICD != nil && ep.Message == nil:
			return nil, nil, validate.PathedError(
				validate.Errorf("required for an endpoint with an ICD"),
				append(path, "message")...,
			)
		case ep.ICD == nil && ep.Message != nil:
			return nil, nil, validate.PathedError(
				validate.Errorf("required for an endpoint with a message"),
				append(path, "icd")...,
			)
		case ep.ICD != nil && !ep.Disabled:
			keys = append(keys, *ep.ICD)
		}
	}
	icds, err := icdsOf(ctx, snap, r.icds, lo.Uniq(keys), nil)
	if err != nil {
		return nil, nil, err
	}
	var writes []write.Write
	for i, ep := range cfg.Endpoints {
		if ep.ICD == nil || ep.Disabled {
			continue
		}
		writes = append(writes, write.Write{
			Path:    []string{"endpoints", strconv.Itoa(i), "message"},
			Name:    endpointName(icds[*ep.ICD], ep.Message.Message),
			ICD:     *ep.ICD,
			Message: *ep.Message,
			HTTP:    true,
		})
	}
	return writes, icds, nil
}

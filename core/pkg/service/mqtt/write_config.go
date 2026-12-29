// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt

import (
	"context"
	"strconv"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/content"
)

// writeResolver resolves write configs against the ICDs and channels they write.
type writeResolver struct {
	icds         *icd.Service
	enumerations *enumeration.Service
	channels     icdv0.Channels
	writes       write.Resolver
	ins          alamos.Instrumentation
}

// resolve moves the inline targets of cfg into a new ICD named name, then checks each
// enabled plain target of cfg against its ICD and its channels, read through snap, with
// the Keep that config.Ratchet returns for stored. It returns the write that creates
// the ICD and the enumerations of its fields, or nil when cfg holds no inline targets.
func (r writeResolver) resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	name string,
	stored, cfg *WriteConfig,
) (func(context.Context, gorp.Tx) error, error) {
	keep, err := config.Ratchet(
		stored,
		cfg,
		func(c *WriteConfig, keep config.Keep) error {
			return r.writes.Check(ctx, snap, writesOf(c), nil, nil, keep)
		},
	)
	if err != nil {
		return nil, err
	}
	in := enumeration.NewPendingInterner()
	ic, ok, err := v3.ResolveWriteConfig(
		ctx, snap, r.channels, name, cfg, in.Intern, v3.NoteLift(r.ins, cfg.Key),
	)
	if err != nil {
		return nil, err
	}
	icds := make(map[icd.Key]icd.ICD)
	if ok {
		icds[ic.Key] = ic
	}
	err = r.writes.Check(ctx, snap, writesOf(cfg), icds, in.Pending(), keep)
	if err != nil || !ok {
		return nil, err
	}
	return func(ctx context.Context, tx gorp.Tx) error {
		err := r.enumerations.NewWriter(tx).
			WithRenameIfTaken(true).
			CreateMany(ctx, in.Pending())
		if err != nil {
			return err
		}
		return r.icds.NewWriter(tx).WithRenameIfTaken(true).Create(ctx, &ic)
	}, nil
}

// hash writes to h the payload of the ICD message that each enabled plain target of cfg
// sends, and the data type of each channel that it binds, so an edit to the format of
// one or a change to the data type of a channel changes the config hash of the task.
func (r writeResolver) hash(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
	h *content.Hash,
) error {
	writes := writesOf(cfg)
	if err := r.writes.Hash(ctx, snap, h, writes); err != nil {
		return err
	}
	return r.writes.HashChannels(ctx, snap, h, writes)
}

// checkReferences checks each enabled plain target of cfg against its ICD and its
// channels, read through snap, as resolve does for a config that lifts nothing. It also
// refuses a target with no bindings, which resolve saves as a draft.
func (r writeResolver) checkReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
) error {
	writes := writesOf(cfg)
	if err := r.writes.Check(ctx, snap, writes, nil, nil, nil); err != nil {
		return err
	}
	return r.writes.CheckBound(ctx, snap, writes)
}

// detachReferences removes from the plain targets of cfg each binding of a field that
// its ICD, read through snap, no longer holds.
func (r writeResolver) detachReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
) (bool, error) {
	return write.DetachEach(
		ctx,
		snap,
		r.writes,
		cfg.Targets,
		func(t WriteTarget) (icd.Key, icd.WriteMessage, bool) {
			plain, ok := t.Variant.(PlainWriteTarget)
			return plain.ICD, plain.Message, ok
		},
		func(t WriteTarget, wm icd.WriteMessage) WriteTarget {
			plain, ok := t.Variant.(PlainWriteTarget)
			if !ok {
				panic("mqtt: detached a write target that is not plain")
			}
			plain.Message = wm
			t.Variant = plain
			return t
		},
	)
}

// writesOf returns the write of each enabled plain target of cfg.
func writesOf(cfg *WriteConfig) []write.Write {
	var writes []write.Write
	for i, tg := range cfg.Targets {
		if t, ok := tg.Variant.(PlainWriteTarget); ok && !t.Disabled {
			writes = append(writes, writeOf(i, t))
		}
	}
	return writes
}

// writeOf returns the write of t, the plain target at i of a config.
func writeOf(i int, t PlainWriteTarget) write.Write {
	w := write.Write{
		Path:    []string{"targets", strconv.Itoa(i), "message"},
		ICD:     t.ICD,
		Message: t.Message,
	}
	if t.Topic != "" {
		w.Name = "target " + t.Topic
	}
	return w
}

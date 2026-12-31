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
	"fmt"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icdv1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/sparkplug"
	v2 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/content"
)

// createICD returns the function that opens the v2.CreateICD of a transaction. It lifts
// an ICD to the current shape, gives each field with enum values an enumeration from
// enumerations, and creates the ICD with icds.
func createICD(
	icds *icd.Service,
	enumerations *enumeration.Service,
) func(gorp.Tx) v2.CreateICD {
	return func(tx gorp.Tx) v2.CreateICD {
		intern := enumerations.NewWriter(tx).NewInterner().Intern
		return func(
			ctx context.Context,
			old icdv0.ICD,
			paths []string,
			note func(path, change string),
		) error {
			ic, err := icdv1.MigrateICD(ctx, old)
			if err != nil {
				return err
			}
			if err := icdv1.InternStates(
				ctx,
				&ic,
				old,
				paths,
				intern,
				note,
			); err != nil {
				return err
			}
			return icds.NewWriter(tx).WithRenameIfTaken(true).Create(ctx, &ic)
		}
	}
}

// readResolver resolves read configs against the ICDs and channels they read.
type readResolver struct {
	icds         *icd.Service
	enumerations *enumeration.Service
	channels     icdv0.Channels
	// imported is what converts the inline records of a v0.62 config.
	imported icdv0.Channels
	reads    read.Resolver
	ins      alamos.Instrumentation
}

// resolve moves the inline entries of cfg into a new ICD named name, then checks each
// enabled entry of cfg against its ICD and its channels, read through snap, with the
// Keep that config.Ratchet returns for stored. It returns the write that creates the
// ICD and the enumerations of its fields, or nil when cfg holds no inline entries.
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
			_, err := check(ctx, snap, r.reads, c, nil, nil, keep)
			return err
		},
	)
	if err != nil {
		return nil, err
	}
	in := enumeration.NewPendingInterner()
	ic, ok, err := v3.ResolveReadConfig(
		ctx, snap, r.imported, name, cfg, in.Intern, v2.NoteLift(r.ins, cfg.Key),
	)
	if err != nil {
		return nil, err
	}
	icds := make(map[icd.Key]icd.ICD)
	if ok {
		icds[ic.Key] = ic
	}
	_, err = check(ctx, snap, r.reads, cfg, icds, in.Pending(), keep)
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

// hash writes to h the payload of each ICD message that an enabled plain entry of cfg
// reads, the data type of each channel that it binds, and what each scale of a
// Sparkplug B entry does to a reading, so an edit to any of them changes the config
// hash of the task.
func (r readResolver) hash(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
	h *content.Hash,
) error {
	reads := readsOf(cfg)
	if err := r.reads.Hash(ctx, snap, h, reads); err != nil {
		return err
	}
	if err := r.reads.HashChannels(ctx, snap, h, reads); err != nil {
		return err
	}
	return r.icds.Scales().Hash(ctx, snap, h, tagScalesOf(cfg)...)
}

// checkReferences checks each enabled entry of cfg against its ICD and its channels,
// read through snap, as resolve does for a config that lifts nothing. It also checks
// that each message of the entry binds a field.
func (r readResolver) checkReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) error {
	if _, err := check(ctx, snap, r.reads, cfg, nil, nil, nil); err != nil {
		return err
	}
	return r.reads.CheckStart(ctx, snap, readsOf(cfg))
}

// checkUnits checks that each scale of cfg, read through snap, takes the unit of its
// field.
func (r readResolver) checkUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) error {
	return r.reads.CheckUnits(ctx, snap, readsOf(cfg))
}

// detachReferences removes from the plain entries of cfg each binding of a field that
// its ICD, read through snap, no longer holds.
func (r readResolver) detachReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) (bool, error) {
	return read.DetachEach(
		ctx,
		snap,
		r.reads,
		cfg.Entries,
		func(e ReadEntry) (icd.Key, []icd.ReadMessage, bool) {
			plain, ok := e.Variant.(PlainReadEntry)
			return plain.ICD, plain.Messages, ok
		},
		func(e ReadEntry, msgs []icd.ReadMessage) ReadEntry {
			plain, ok := e.Variant.(PlainReadEntry)
			if !ok {
				panic("mqtt: detached a read entry that is not plain")
			}
			plain.Messages = msgs
			e.Variant = plain
			return e
		},
	)
}

// check checks each enabled entry of cfg, in order, against its ICD, from icds or else
// read through snap, and its channels. enumerations holds the enumerations that a write
// has yet to create. It goes on past each error that keep, when not nil, keeps. It
// returns the Checker that holds the claims of cfg. A task save and a task configure
// both run it.
func check(
	ctx context.Context,
	snap gorp.Snapshot,
	resolver read.Resolver,
	cfg *ReadConfig,
	icds map[icd.Key]icd.ICD,
	enumerations []enumeration.Enumeration,
	keep config.Keep,
) (read.Checker, error) {
	c, err := resolver.NewChecker(
		ctx, snap, readsOf(cfg), tagsOf(cfg), icds, enumerations,
	)
	if err != nil {
		return read.Checker{}, err
	}
	for i, e := range cfg.Entries {
		switch entry := e.Variant.(type) {
		case PlainReadEntry:
			if !entry.Disabled {
				err = c.Read(readOf(i, entry), keep)
			}
		case SparkplugReadEntry:
			if !entry.Disabled && entry.Channel != 0 {
				if err = c.Tag(tagOf(i, entry), takesTags); keep != nil && keep(err) {
					err = nil
				}
			}
		}
		if err != nil {
			return read.Checker{}, err
		}
	}
	return c, nil
}

// readsOf returns the read of each enabled plain entry of cfg.
func readsOf(cfg *ReadConfig) []read.Read {
	var reads []read.Read
	for i, e := range cfg.Entries {
		if entry, ok := e.Variant.(PlainReadEntry); ok && !entry.Disabled {
			reads = append(reads, readOf(i, entry))
		}
	}
	return reads
}

// tagsOf returns the tag of each enabled Sparkplug B entry of cfg.
func tagsOf(cfg *ReadConfig) []read.Tag {
	var tags []read.Tag
	for i, e := range cfg.Entries {
		if entry, ok := e.Variant.(SparkplugReadEntry); ok && !entry.Disabled {
			tags = append(tags, tagOf(i, entry))
		}
	}
	return tags
}

// tagOf returns the tag of e, the Sparkplug B entry at i of a config.
func tagOf(i int, e SparkplugReadEntry) read.Tag {
	id := tagID{
		node:   sparkplug.NodeID{Group: e.Group, EdgeNode: e.EdgeNode},
		device: e.Device,
		name:   e.Tag,
	}
	return read.Tag{
		Path:    []string{"entries", strconv.Itoa(i)},
		Name:    id.String(),
		Channel: e.Channel,
		Scale:   e.Scale,
		Raw:     e.Raw,
	}
}

// tagScalesOf returns the scale of each enabled Sparkplug B entry of cfg that uses one.
func tagScalesOf(cfg *ReadConfig) []scale.Key {
	return lo.FilterMap(tagsOf(cfg), func(t read.Tag, _ int) (scale.Key, bool) {
		return lo.FromPtr(t.Scale), t.Scale != nil
	})
}

// readOf returns the read of e, the plain entry at i of a config.
func readOf(i int, e PlainReadEntry) read.Read {
	rd := read.Read{
		Path:     []string{"entries", strconv.Itoa(i)},
		ICD:      e.ICD,
		Messages: e.Messages,
	}
	if e.Topic != "" {
		rd.Name = fmt.Sprintf("topic %q", e.Topic)
	}
	return rd
}

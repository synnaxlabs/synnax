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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	icdv1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v3"
	"github.com/synnaxlabs/x/content"
)

// createICD returns the v2.CreateICD that lifts an ICD to the current shape and creates
// it with svc.
func createICD(svc *icd.Service) v2.CreateICD {
	return func(ctx context.Context, tx gorp.Tx, old icdv0.ICD) error {
		ic, err := icdv1.MigrateICD(ctx, old)
		if err != nil {
			return err
		}
		return svc.NewWriter(tx).Create(ctx, &ic)
	}
}

// readResolver resolves read configs against the ICDs and channels they read.
type readResolver struct {
	icds     *icd.Service
	channels icdv0.Channels
	reads    read.Resolver
	ins      alamos.Instrumentation
}

// resolve moves the inline entries of cfg into a new ICD named name, then checks each
// enabled entry of cfg against its ICD and its channels, read through snap. It returns
// the write that creates the ICD, or nil when cfg holds no inline entries.
func (r readResolver) resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	name string,
	cfg *ReadConfig,
) (func(context.Context, gorp.Tx) error, error) {
	staged, ok, err := v3.ResolveReadConfig(
		ctx, snap, r.channels, name, cfg, v2.NoteLift(r.ins, cfg.Key),
	)
	if err != nil {
		return nil, err
	}
	var (
		icds = make(map[icd.Key]icd.ICD)
		ic   icd.ICD
	)
	if ok {
		if ic, err = icdv1.MigrateICD(ctx, staged); err != nil {
			return nil, err
		}
		icds[ic.Key] = ic
	}
	if _, err = check(ctx, snap, r.reads, cfg, icds); err != nil || !ok {
		return nil, err
	}
	return func(ctx context.Context, tx gorp.Tx) error {
		return r.icds.NewWriter(tx).Create(ctx, &ic)
	}, nil
}

// hash writes to h the payload of each ICD message that an enabled plain entry of cfg
// reads, so an edit to the format of one changes the config hash of the task.
func (r readResolver) hash(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
	h *content.Hash,
) error {
	return r.reads.Hash(ctx, snap, h, readsOf(cfg))
}

// checkReferences checks each enabled entry of cfg against its ICD and its channels,
// read through snap, as resolve does for a config that lifts nothing. It also checks
// that each message of the entry with fields binds one.
func (r readResolver) checkReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) error {
	if _, err := check(ctx, snap, r.reads, cfg, nil); err != nil {
		return err
	}
	return r.reads.CheckBound(ctx, snap, readsOf(cfg))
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
// read through snap, and its channels. It returns the Checker that holds the claims of
// cfg. A task save and a task configure both run it.
func check(
	ctx context.Context,
	snap gorp.Snapshot,
	resolver read.Resolver,
	cfg *ReadConfig,
	icds map[icd.Key]icd.ICD,
) (read.Checker, error) {
	c, err := resolver.NewChecker(ctx, snap, readsOf(cfg), tagsOf(cfg), icds)
	if err != nil {
		return read.Checker{}, err
	}
	for i, e := range cfg.Entries {
		switch entry := e.Variant.(type) {
		case PlainReadEntry:
			if !entry.Disabled {
				err = c.Read(readOf(i, entry))
			}
		case SparkplugReadEntry:
			if !entry.Disabled && entry.Channel != 0 {
				path := []string{"entries", strconv.Itoa(i), "channel"}
				err = c.Tag(entry.Channel, path, takesTags)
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

// tagsOf returns the channel of each enabled Sparkplug B entry of cfg.
func tagsOf(cfg *ReadConfig) []channel.Key {
	var tags []channel.Key
	for _, e := range cfg.Entries {
		if entry, ok := e.Variant.(SparkplugReadEntry); ok && !entry.Disabled &&
			entry.Channel != 0 {
			tags = append(tags, entry.Channel)
		}
	}
	return tags
}

// readOf returns the read of e, the plain entry at i of a config.
func readOf(i int, e PlainReadEntry) read.Read {
	return read.Read{
		Path:     []string{"entries", strconv.Itoa(i)},
		ICD:      e.ICD,
		Messages: e.Messages,
	}
}

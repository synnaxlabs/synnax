// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/content"
)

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

// resolve moves the inline records of cfg into a new ICD named name, then checks each
// enabled record of cfg against its ICD and its channels, read through snap, with the
// Keep that config.Ratchet returns for stored. It returns the write that creates the
// ICD and the enumerations of its fields, or nil when cfg holds no inline records.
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
	ic, ok, err := v1.ResolveReadConfig(
		ctx, snap, r.imported, name, cfg, in.Intern, v1.NoteLift(r.ins, cfg.Key),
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

// hash writes to h the payload of each ICD message that an enabled record of cfg reads,
// and the data type of each channel that it binds, so an edit to the format of one or a
// change to the data type of a channel changes the config hash of the task.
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
	return r.reads.HashChannels(ctx, snap, h, reads)
}

// checkReferences checks each enabled record of cfg against its ICD and its channels,
// read through snap, as resolve does for a config that lifts nothing. It also checks
// that each message of the record binds a field.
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

// detachReferences removes from the records of cfg each binding of a field that its
// ICD, read through snap, no longer holds.
func (r readResolver) detachReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) (bool, error) {
	changed := false
	for _, topic := range cfg.Topics {
		detached, err := read.DetachEach(
			ctx,
			snap,
			r.reads,
			topic.Records,
			func(rec ReadRecord) (icd.Key, []icd.ReadMessage, bool) {
				return rec.ICD, rec.Messages, true
			},
			func(rec ReadRecord, msgs []icd.ReadMessage) ReadRecord {
				rec.Messages = msgs
				return rec
			},
		)
		if err != nil {
			return false, err
		}
		changed = changed || detached
	}
	return changed, nil
}

// check checks each enabled record of cfg against its ICD, from icds or else read
// through snap, and its channels. enumerations holds the enumerations that a write has
// yet to create. It goes on past each error that keep, when not nil, keeps. It returns
// the Checker that holds the claims of cfg. A task save and a task configure both run
// it.
func check(
	ctx context.Context,
	snap gorp.Snapshot,
	resolver read.Resolver,
	cfg *ReadConfig,
	icds map[icd.Key]icd.ICD,
	enumerations []enumeration.Enumeration,
	keep config.Keep,
) (read.Checker, error) {
	reads := readsOf(cfg)
	c, err := resolver.NewChecker(ctx, snap, reads, nil, icds, enumerations)
	if err != nil {
		return read.Checker{}, err
	}
	for _, rd := range reads {
		if err := c.Read(rd, keep); err != nil {
			return read.Checker{}, err
		}
	}
	return c, nil
}

// readsOf returns the read of each enabled record of cfg.
func readsOf(cfg *ReadConfig) []read.Read {
	var reads []read.Read
	for t, topic := range cfg.Topics {
		for i, rec := range topic.Records {
			if rec.Disabled {
				continue
			}
			reads = append(reads, readOf(t, i, topic.Name, rec))
		}
	}
	return reads
}

// readOf returns the read of rec, record i of topic t, which is named topic.
func readOf(t, i int, topic string, rec ReadRecord) read.Read {
	var names []string
	if topic != "" {
		names = append(names, fmt.Sprintf("topic %q", topic))
	}
	if rec.RecordKey != "" {
		names = append(names, fmt.Sprintf("record key %q", rec.RecordKey))
	}
	return read.Read{
		Path:     []string{"topics", strconv.Itoa(t), "records", strconv.Itoa(i)},
		Name:     strings.Join(names, ": "),
		ICD:      rec.ICD,
		Messages: rec.Messages,
		// The values of several records can stream to one virtual channel.
		VirtualShared: true,
	}
}

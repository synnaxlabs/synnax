// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// textFunctions reads the text of records by key. The arc and calculation services
// implement it.
type textFunctions interface {
	TextWritten(
		ctx context.Context,
		snap gorp.Snapshot,
		since uint64,
	) ([]uuid.UUID, uint64, error)
	ReadText(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
	) (resolver.Text, bool, error)
	AnalyzeText(
		ctx context.Context,
		snap gorp.Snapshot,
		lookups *resolver.Lookups,
		key uuid.UUID,
		src string,
	) (func(line, column int) *symbol.Symbol, bool, error)
	KeptChannels(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
	) ([]channel.Key, error)
}

// textRecords adapts textFunctions, which take keys, to tree.TextHolder, which takes
// resource IDs.
type textRecords struct {
	textFunctions
	// idOf returns the resource ID of a key.
	idOf func(uuid.UUID) resource.ID
	// edit applies edits to the text of the record with a key.
	edit func(context.Context, gorp.Tx, uuid.UUID, []text.Edit) error
}

// arcText returns the tree.TextHolder of text-mode Arcs.
func arcText(svc *arc.Service) tree.TextHolder {
	return textRecords{
		textFunctions: svc,
		idOf:          arc.ResourceID,
		edit: func(
			ctx context.Context,
			tx gorp.Tx,
			key uuid.UUID,
			edits []text.Edit,
		) error {
			return svc.NewWriter(tx).EditText(ctx, key, edits)
		},
	}.holder()
}

// calculationText returns the tree.TextHolder of calculations.
func calculationText(svc *calculation.Service) tree.TextHolder {
	return textRecords{
		textFunctions: svc,
		idOf:          calculation.ResourceID,
		edit: func(
			ctx context.Context,
			tx gorp.Tx,
			key uuid.UUID,
			edits []text.Edit,
		) error {
			return svc.NewWriter(tx).EditText(ctx, key, edits)
		},
	}.holder()
}

func (r textRecords) holder() tree.TextHolder {
	return tree.TextHolder{
		Written: r.written,
		Read:    r.read,
		Analyze: r.analyze,
		Kept:    r.kept,
		Edit:    r.editID,
	}
}

func (r textRecords) written(
	ctx context.Context,
	snap gorp.Snapshot,
	since uint64,
) ([]resource.ID, uint64, error) {
	keys, now, err := r.TextWritten(ctx, snap, since)
	if err != nil {
		return nil, 0, err
	}
	ids := make([]resource.ID, len(keys))
	for i, k := range keys {
		ids[i] = r.idOf(k)
	}
	return ids, now, nil
}

func (r textRecords) read(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (t resolver.Text, ok bool, err error) {
	err = withKey(id, func(key uuid.UUID) error {
		t, ok, err = r.ReadText(ctx, snap, key)
		return err
	})
	return t, ok, err
}

func (r textRecords) analyze(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	id resource.ID,
	src string,
) (scopeAt func(line, column int) *symbol.Symbol, parsed bool, err error) {
	err = withKey(id, func(key uuid.UUID) error {
		scopeAt, parsed, err = r.AnalyzeText(ctx, snap, lookups, key, src)
		return err
	})
	return scopeAt, parsed, err
}

func (r textRecords) kept(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (kept []channel.Key, err error) {
	err = withKey(id, func(key uuid.UUID) error {
		kept, err = r.KeptChannels(ctx, snap, key)
		return err
	})
	return kept, err
}

func (r textRecords) editID(
	ctx context.Context,
	tx gorp.Tx,
	id resource.ID,
	edits []text.Edit,
) error {
	return withKey(id, func(key uuid.UUID) error {
		return r.edit(ctx, tx, key, edits)
	})
}

// withKey calls f with the key of id. It returns a validation error, and does not call
// f, when the key of id is not a UUID.
func withKey(id resource.ID, f func(uuid.UUID) error) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	return f(key)
}

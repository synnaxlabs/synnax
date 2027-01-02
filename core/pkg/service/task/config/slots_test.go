// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	arcversions "github.com/synnaxlabs/synnax/pkg/service/arc/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service.Slots", func() {
	// open returns a store whose slots come from slots, with the key and the Arc key of
	// a config in it.
	open := func(
		ctx SpecContext,
		slots config.SlotsFunc[*arctask.Config],
	) (config.Store, uuid.UUID, uuid.UUID) {
		GinkgoHelper()
		store := MustOpen(config.OpenService(
			ctx,
			config.ServiceConfig[arctask.Config, *arctask.Config]{
				DB:            db,
				Type:          testType,
				Ladder:        arcversions.ConfigLadder,
				SetEntryKey:   (*arctask.Config).SetKey,
				PatchEntry:    (*arctask.Config).Patch,
				HashEntry:     (*arctask.Config).HashContent,
				ValidateEntry: (*arctask.Config).Validate,
				Slots:         slots,
			},
		))
		tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Stores: []config.Store{store},
		}))
		arcKey := uuid.New()
		key := MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
			"arc_key": arcKey,
		}))
		return store, key, arcKey
	}
	named := func(
		_ context.Context,
		_ gorp.Snapshot,
		c *arctask.Config,
	) ([]config.Slot, error) {
		return []config.Slot{{Name: c.ArcKey.String()}, {Name: "b"}}, nil
	}

	It("Should return the slots of the stored config", func(ctx SpecContext) {
		store, key, arcKey := open(ctx, named)
		Expect(store.Slots(ctx, db, key)).
			To(Equal([]config.Slot{{Name: arcKey.String()}, {Name: "b"}}))
	})

	It("Should return an error when no config has the key", func(ctx SpecContext) {
		store, _, _ := open(ctx, named)
		Expect(store.Slots(ctx, db, uuid.New())).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should return the error of the hook", func(ctx SpecContext) {
		errHook := errors.New("no device")
		store, key, _ := open(ctx, func(
			context.Context,
			gorp.Snapshot,
			*arctask.Config,
		) ([]config.Slot, error) {
			return nil, errHook
		})
		Expect(store.Slots(ctx, db, key)).Error().To(MatchError(errHook))
	})

	It("Should return no slots for a type that has none", func(ctx SpecContext) {
		store, key, _ := open(ctx, nil)
		Expect(store.Slots(ctx, db, key)).To(BeEmpty())
	})
})

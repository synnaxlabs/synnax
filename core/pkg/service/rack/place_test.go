// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Of", func() {
	var (
		db *gorp.DB
		r  rack.Rack
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		s := DeferClose(openStack(ctx, db, rack.ServiceConfig{}))
		MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    s.rack,
			Status:  s.status,
			ImEx:    imex.NewService(),
			Configs: MustSucceed(taskconfig.NewRegistry()),
		}))
		r = rack.Rack{Name: "placed"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return s.rack.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
	})

	It("Should return the rack that a record holds a place link to",
		func(ctx SpecContext) {
			t := task.Task{Key: uuid.New(), Name: "placed", Rack: new(r.Key)}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[task.Key, *task.Task](tx).Set(ctx, &t)
			})).To(Succeed())
			k, ok := MustSucceed2(rack.Of(ctx, db, gorp.Target{
				Table: "task",
				Key:   gorp.FormatKey(t.Key),
			}))
			Expect(ok).To(BeTrue())
			Expect(k).To(Equal(r.Key))
		},
	)

	It("Should return false for a record that holds no place link",
		func(ctx SpecContext) {
			k, ok := MustSucceed2(rack.Of(ctx, db, gorp.Target{
				Table: "rack",
				Key:   gorp.FormatKey(r.Key),
			}))
			Expect(ok).To(BeFalse())
			Expect(k).To(BeZero())
		},
	)

	It("Should return a not found error for a missing record", func(ctx SpecContext) {
		Expect(rack.Of(ctx, db, gorp.Target{
			Table: "task",
			Key:   gorp.FormatKey(uuid.New()),
		})).Error().To(MatchError(query.ErrNotFound))
	})
})

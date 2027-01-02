// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package report_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/report"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap/zapcore"
)

var _ = Describe("Write", func() {
	var (
		db       *gorp.DB
		statuses *status.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[rack.Key, *rack.Rack]{
			DB: db, Name: string(resource.TypeRack),
		}))
		statuses = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	})
	DescribeTable("Should store the status only for a person who may",
		func(
			ctx SpecContext,
			allows func(access.Action, resource.ID) bool,
			stored, logged int,
		) {
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			opts := imex.ImportOptions{Allows: allows}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return report.Write(ctx, tx, opts, statuses, ins, status.Status[any]{
					Variant:     status.VariantInfo,
					Name:        "Press",
					Message:     "Imported a part",
					Description: "Why",
				})
			})).To(Succeed())
			var all []status.Status[any]
			Expect(statuses.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).
				To(Succeed())
			Expect(all).To(HaveLen(stored))
			if stored > 0 {
				Expect(all[0].Name).To(Equal("Press"))
				Expect(all[0].Message).To(Equal("Imported a part"))
				Expect(all[0].Description).To(Equal("Why"))
				Expect(all[0].Variant).To(Equal(status.VariantInfo))
				Expect(all[0].Time).ToNot(BeZero())
			}
			entries := logs.FilterMessage("Imported a part").All()
			Expect(entries).To(HaveLen(logged))
			if logged > 0 {
				Expect(entries[0].ContextMap()).To(Equal(map[string]any{
					"name": "Press", "description": "Why",
				}))
			}
		},
		Entry("with the right", func(a access.Action, id resource.ID) bool {
			return a == access.ActionCreate && id.Type == resource.TypeStatus
		}, 1, 0),
		Entry("with no right on statuses", func(_ access.Action, id resource.ID) bool {
			return id.Type != resource.TypeStatus
		}, 0, 1),
		Entry("with no rights known", nil, 0, 1),
	)
})

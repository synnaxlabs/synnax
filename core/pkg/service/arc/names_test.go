// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("NumberDuplicateNames", func() {
	low := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	high := uuid.MustParse("00000000-0000-4000-8000-000000000002")
	var (
		tx   gorp.Tx
		root directory.Key
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(db.OpenTx())
		root = rootDirectory(ctx, tx).Key
	})
	// store writes Arcs as a migration does, with no check of their names.
	store := func(ctx SpecContext, arcs ...arc.Arc) {
		GinkgoHelper()
		for _, a := range arcs {
			Expect(gorp.WrapWriter[arc.Key, *arc.Arc](tx).Set(ctx, &a)).To(Succeed())
		}
	}
	base := func(key arc.Key, name string, p *project.Key) arc.Base {
		return arc.Base{
			Key:       key,
			Name:      name,
			Directory: &root,
			Project:   p,
			Source:    arc.Source{Variant: arc.TextSource{}},
		}
	}
	nameOf := func(ctx SpecContext, key arc.Key) string {
		GinkgoHelper()
		var a arc.Arc
		Expect(gorp.BindValue(gorp.NewRetrieve[arc.Key, *arc.Arc]().
			Where(gorp.MatchKeys[arc.Key, *arc.Arc](key)), &a).
			Exec(ctx, tx)).To(Succeed())
		return a.Base().Name
	}

	It("Should number the second of two automations, once", func(ctx SpecContext) {
		store(
			ctx,
			newAutomation(base(high, "Pump", nil)),
			newAutomation(base(low, "Pump", nil)),
		)
		Expect(svc.NumberDuplicateNames(ctx, tx)).To(ConsistOf(group.Rename{
			ID: arc.ResourceID(high), From: "Pump", To: "Pump (1)",
		}))
		Expect(nameOf(ctx, low)).To(Equal("Pump"))
		Expect(nameOf(ctx, high)).To(Equal("Pump (1)"))
		Expect(svc.NumberDuplicateNames(ctx, tx)).To(BeEmpty())
	})

	It("Should rename the task of an Arc that it numbers", func(ctx SpecContext) {
		store(ctx, newAutomation(base(high, "Pump", nil)))
		tsk := MustSucceed(svc.NewWriter(tx).UpdateTask(
			ctx, high, arc.TaskUpdate{Rack: new(testRack.Key)},
		))
		store(ctx, newAutomation(base(low, "Pump", nil)))
		MustSucceed(svc.NumberDuplicateNames(ctx, tx))
		Expect(retrieveTask(ctx, tx, tsk.Key).Name).To(Equal("Pump (1)"))
		var st task.Status
		Expect(statusSvc.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](task.ResourceID(tsk.Key))).
			Entry(&st).
			Exec(ctx, tx)).To(Succeed())
		Expect(st.Name).To(Equal("Pump (1)"))
	})

	It("Should skip a number that another Arc has", func(ctx SpecContext) {
		store(
			ctx,
			newAutomation(base(low, "Pump", nil)),
			newAutomation(base(high, "Pump", nil)),
			newAutomation(base(uuid.New(), "Pump (1)", nil)),
		)
		MustSucceed(svc.NumberDuplicateNames(ctx, tx))
		Expect(nameOf(ctx, high)).To(Equal("Pump (2)"))
	})

	It("Should keep the name of a module", func(ctx SpecContext) {
		store(
			ctx,
			newAutomation(base(low, "pump", nil)),
			newModule(base(high, "pump", nil)),
		)
		MustSucceed(svc.NumberDuplicateNames(ctx, tx))
		Expect(nameOf(ctx, low)).To(Equal("pump (1)"))
		Expect(nameOf(ctx, high)).To(Equal("pump"))
	})

	It("Should keep the name of a directory", func(ctx SpecContext) {
		d := directory.Directory{Key: uuid.New(), Name: "pumps", Parent: &root}
		Expect(gorp.WrapWriter[directory.Key, *directory.Directory](tx).Set(ctx, &d)).
			To(Succeed())
		store(ctx, newAutomation(base(low, "pumps", nil)))
		MustSucceed(svc.NumberDuplicateNames(ctx, tx))
		Expect(nameOf(ctx, low)).To(Equal("pumps (1)"))
	})

	It("Should let the Arcs of two projects share a name", func(ctx SpecContext) {
		store(
			ctx,
			newAutomation(base(low, "Pump", new(uuid.New()))),
			newAutomation(base(high, "Pump", new(uuid.New()))),
		)
		Expect(svc.NumberDuplicateNames(ctx, tx)).To(BeEmpty())
	})

	It("Should keep the name of a global Arc over one of a project", func(
		ctx SpecContext,
	) {
		store(
			ctx,
			newAutomation(base(low, "Pump", new(uuid.New()))),
			newAutomation(base(high, "Pump", nil)),
		)
		MustSucceed(svc.NumberDuplicateNames(ctx, tx))
		Expect(nameOf(ctx, low)).To(Equal("Pump (1)"))
		Expect(nameOf(ctx, high)).To(Equal("Pump"))
	})
})

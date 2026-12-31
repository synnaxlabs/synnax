// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Destination", func() {
	var tx gorp.Tx
	BeforeEach(func() { tx = DeferClose(core.DB.OpenTx()) })

	It("Should give the defaults for a link with nothing set", func(ctx SpecContext) {
		Expect(svc.Destination(ctx, tx, plant)).
			To(Equal(replication.Destination{Link: plant}))
	})

	It("Should store what holds for one link in place of what it had", func(
		ctx SpecContext,
	) {
		w := svc.NewWriter(tx)
		d := replication.Destination{
			Link:        plant,
			From:        10 * telem.SecondTS,
			KeepDeleted: true,
			Projects: []replication.ProjectPair{
				{Project: new(createProject(ctx, tx, "Engine")), There: uuid.New()},
				{There: uuid.New()},
			},
		}
		Expect(w.SetDestination(ctx, d)).To(Succeed())
		Expect(svc.Destination(ctx, tx, plant)).To(Equal(d))
		Expect(svc.Destination(ctx, tx, cloud)).
			To(Equal(replication.Destination{Link: cloud}))
		d = replication.Destination{Link: plant, From: 20 * telem.SecondTS}
		Expect(w.SetDestination(ctx, d)).To(Succeed())
		Expect(svc.Destination(ctx, tx, plant)).To(Equal(d))
	})

	It("Should keep the pair of a project that is deleted", func(ctx SpecContext) {
		p := createProject(ctx, tx, "Engine")
		d := replication.Destination{Link: plant, Projects: []replication.ProjectPair{
			{Project: &p, There: uuid.New()},
		}}
		w := svc.NewWriter(tx)
		Expect(w.SetDestination(ctx, d)).To(Succeed())
		Expect(core.Project.NewWriter(tx).Delete(ctx, p)).To(Succeed())
		Expect(svc.Destination(ctx, tx, plant)).To(Equal(d))
		d.KeepDeleted = true
		Expect(w.SetDestination(ctx, d)).To(Succeed())
	})

	DescribeTable("Should refuse",
		func(
			ctx SpecContext,
			d func(engine project.Key) replication.Destination,
			message string,
		) {
			Expect(svc.NewWriter(tx).SetDestination(
				ctx, d(createProject(ctx, tx, "Engine")),
			)).To(beInvalid(message))
		},
		Entry("a link that does not exist", func(
			project.Key,
		) replication.Destination {
			return replication.Destination{Link: uuid.New()}
		}, "link"),
		Entry("two entries of one project", func(
			p project.Key,
		) replication.Destination {
			return replication.Destination{
				Link: plant, Projects: []replication.ProjectPair{
					{Project: &p, There: uuid.New()}, {Project: &p, There: uuid.New()},
				},
			}
		}, "projects.1.project: another entry has the same project"),
		Entry("two entries of the Global tier", func(
			project.Key,
		) replication.Destination {
			return replication.Destination{
				Link: plant, Projects: []replication.ProjectPair{
					{There: uuid.New()}, {There: uuid.New()},
				},
			}
		}, "projects.1.project: another entry has the same project"),
		Entry("an entry with no project on the other Core", func(
			p project.Key,
		) replication.Destination {
			return replication.Destination{
				Link: plant, Projects: []replication.ProjectPair{{Project: &p}},
			}
		}, "projects.0.there"),
	)
})

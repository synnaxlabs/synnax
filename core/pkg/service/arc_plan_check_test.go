// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a delete plan over deployed Arc tasks", func() {
	var (
		n testutil.Node
		l *service.Layer
	)
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		l = MustOpenContext(svctestutil.OpenLayer(ctx, n))
	})
	create := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: name, Virtual: true, DataType: telem.Float64T}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// deploy creates an automation with raw text, binds it to a rack, and records the
	// rack's take of its program. It returns the automation's task.
	deploy := func(ctx SpecContext, name, raw string) task.Task {
		GinkgoHelper()
		rck := MustSucceed(l.Rack.RetrieveOrCreateEmbedded(ctx, name+"_rack"))
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:   name,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: raw}}},
		}}}
		var tsk *task.Task
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			w := l.Arc.NewWriter(tx)
			if err = w.Create(ctx, &a); err != nil {
				return err
			}
			tsk, err = w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: &rck.Key})
			return err
		})).To(Succeed())
		MustSucceed(l.Arc.DeployProgram(ctx, a.Base().Key, rck.Key))
		rec := MustSucceed(l.Arc.RetrieveDrift(ctx, n.DB, a.Base().Key))[a.Base().Key]
		Expect(rec.Task).To(Equal(tsk.Key))
		return *tsk
	}
	plan := func(ctx SpecContext, records ...resource.ID) impact.Plan {
		GinkgoHelper()
		return MustSucceed(l.Impact.Plan(ctx, n.DB, records, impact.PlanOptions{}))
	}

	It("Should count a deployed task as its record in the plan of a channel that "+
		"two tasks read", func(ctx SpecContext) {
		in := create(ctx, "pc_in")
		create(ctx, "pc_out_a")
		create(ctx, "pc_out_b")
		a := deploy(ctx, "pc_a", "pc_in * 2.0 -> pc_out_a")
		deploy(ctx, "pc_b", "pc_in * 3.0 -> pc_out_b")
		alone := plan(ctx, channel.ResourceID(in.Key()))
		Expect(alone.Entries).To(BeEmpty())
		Expect(alone.Kept).To(BeEquivalentTo(4))
		withTask := plan(ctx, channel.ResourceID(in.Key()), task.ResourceID(a.Key))
		Expect(withTask.Kept).To(BeEquivalentTo(3))
	})
})

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Deployed program reference changes", func() {
	type deployment struct {
		chs  []channel.Channel
		arc  arc.Arc
		rack rack.Rack
		task task.Task
	}
	var (
		references channel.Channel
		// mu guards got, the targets of each response since open.
		mu  sync.Mutex
		got []string
	)
	BeforeEach(func(ctx SpecContext) {
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames("sy_reference_change")).
			Entry(&references).
			Exec(ctx, db)).To(Succeed())
	})
	// create creates an automation that reads one new channel and writes another, and
	// its task on a new rack. It returns once the compile sets the automation's lists,
	// so a later commit changes only what that commit names.
	create := func(ctx SpecContext) deployment {
		GinkgoHelper()
		in, out := UniqueChannelName(), UniqueChannelName()
		d := deployment{
			chs: []channel.Channel{
				{Name: in, DataType: telem.Float64T, Virtual: true},
				{Name: out, DataType: telem.Float64T, Virtual: true},
			},
			arc: arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: UniqueChannelName(),
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: in + " * 2.0 -> " + out},
				}},
			}}},
			rack: rack.Rack{Name: "deployed_check"},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Channel.NewWriter(tx).CreateMany(ctx, &d.chs); err != nil {
				return err
			}
			if err := svc.Rack.NewWriter(tx).Create(ctx, &d.rack); err != nil {
				return err
			}
			return svc.Arc.NewWriter(tx).Create(ctx, &d.arc)
		})).To(Succeed())
		d.task = task.Task{
			Rack:   d.rack.Key,
			Name:   "deployed_check",
			Type:   arc.TaskType,
			Config: msgpack.EncodedJSON{"arc_key": d.arc.Base().Key.String()},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Create(ctx, &d.task)
		})).To(Succeed())
		Eventually(func(g Gomega) {
			var a arc.Arc
			g.Expect(svc.Arc.NewRetrieve().
				Where(arc.MatchKeys(d.arc.Base().Key)).
				Entry(&a).
				Exec(ctx, db)).To(Succeed())
			g.Expect(a.Base().Reads).To(Equal([]channel.Key{d.chs[0].Key()}))
			g.Expect(a.Base().Writes).To(Equal([]channel.Key{d.chs[1].Key()}))
		}).WithTimeout(10 * time.Second).Should(Succeed())
		return d
	}
	deploy := func(ctx SpecContext, d deployment) {
		GinkgoHelper()
		MustSucceed(svc.Arc.DeployProgram(ctx, d.arc.Base().Key, d.rack.Key))
	}
	// open opens a stream of the reference change channel as a new user that can
	// retrieve it and the granted records.
	open := func(ctx SpecContext, granted ...resource.ID) {
		GinkgoHelper()
		u := createUserGranted(ctx, append(
			svcframer.ResourceIDs(channel.Keys{references.Key()}),
			granted...,
		)...)
		client, server := freightertestutil.NewStreams[
			apiframer.StreamerRequest,
			apiframer.StreamerResponse,
		](ctx)
		done := make(chan error, 1)
		go func() { done <- apiSvc.Stream(subjectCtx(ctx, u.ResourceID()), server) }()
		DeferCleanup(func() {
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
		})
		Expect(client.Send(apiframer.StreamerRequest{
			Keys: channel.Keys{references.Key()},
		})).To(Succeed())
		Expect(MustSucceed(client.Receive()).Frame.Empty()).To(BeTrue())
		mu.Lock()
		got = nil
		mu.Unlock()
		key := references.Key()
		stopped := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(stopped)
			for {
				res, err := client.Receive()
				if err != nil {
					return
				}
				mu.Lock()
				for _, series := range res.Frame.Get(key).Series {
					for sample := range series.Samples() {
						got = append(got, string(sample))
					}
				}
				mu.Unlock()
			}
		}()
		// A late append would put the targets of this spec in the got of the next spec.
		// Receive returns when Ginkgo cancels ctx at the end of the It.
		DeferCleanup(func() {
			Eventually(stopped).WithTimeout(5 * time.Second).Should(BeClosed())
		})
	}
	// received returns the targets of each response since open.
	received := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
	// expectOnly waits until the user receives each of want, then checks that it
	// receives no target outside allowed.
	expectOnly := func(want, allowed []string) {
		GinkgoHelper()
		Eventually(received).WithTimeout(10 * time.Second).Should(ContainElements(want))
		Consistently(received).
			WithTimeout(300 * time.Millisecond).
			Should(HaveEach(BeElementOf(allowed)))
	}
	ids := func(d deployment, withTask bool) []string {
		out := []string{
			d.chs[0].ResourceID().String(),
			d.chs[1].ResourceID().String(),
		}
		if withTask {
			out = append(out, d.task.ResourceID().String())
		}
		return out
	}

	It("Should send the changes of a deployed program to a user granted only its "+
		"task", func(ctx SpecContext) {
		d := create(ctx)
		open(ctx, resource.ID{Type: resource.TypeChannel}, d.task.ResourceID())
		deploy(ctx, d)
		expectOnly(ids(d, false), ids(d, true))
	})

	It("Should send the changes of a deployed program to no user who can read its "+
		"automation but not its task", func(ctx SpecContext) {
		d := create(ctx)
		open(
			ctx,
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeArc},
		)
		deploy(ctx, d)
		// The control: the compile of a new automation reaches the user through it.
		control := create(ctx)
		expectOnly(ids(control, false), ids(control, false))
	})

	It("Should send the channels of a deployed program to a user granted only its "+
		"task when the task is deleted", func(ctx SpecContext) {
		d := create(ctx)
		deploy(ctx, d)
		open(ctx, resource.ID{Type: resource.TypeChannel}, d.task.ResourceID())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Delete(ctx, d.task.Key, false)
		})).To(Succeed())
		expectOnly(ids(d, false), ids(d, true))
	})

	It("Should send no change for a deployed program when its channels are renamed "+
		"or deleted", func(ctx SpecContext) {
		d := create(ctx)
		deploy(ctx, d)
		open(
			ctx,
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeTask},
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.Channel.NewWriter(tx)
			renamed := UniqueChannelName()
			if err := w.Rename(ctx, d.chs[1].Key(), renamed, false); err != nil {
				return err
			}
			return w.Delete(ctx, d.chs[0].Key(), false)
		})).To(Succeed())
		// The control: the deploy of a new program reaches the user through its task.
		control := create(ctx)
		deploy(ctx, control)
		expectOnly(ids(control, false), ids(control, true))
	})
})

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
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/http"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/streamer"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/kv"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	httpframer "github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// change makes a change to a readable and a denied record in one commit.
type change func(ctx SpecContext)

var _ = Describe("Change channels", func() {
	var (
		ch     channel.Channel
		client freighter.ClientStream[
			apiframer.StreamerRequest,
			apiframer.StreamerResponse,
		]
		// missedRequested sets whether open asks for missed markers.
		missedRequested bool
	)
	BeforeEach(func() { missedRequested = false })
	// find sets ch to the change channel with the given name.
	find := func(ctx SpecContext, name string) {
		GinkgoHelper()
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
	}
	// newUser creates a user that can retrieve ch and the granted records.
	newUser := func(ctx SpecContext, granted ...resource.ID) user.User {
		GinkgoHelper()
		return createUserGranted(
			ctx,
			append(svcframer.ResourceIDs(channel.Keys{ch.Key()}), granted...)...,
		)
	}
	// open opens a stream of ch as u.
	open := func(ctx SpecContext, u user.User) {
		GinkgoHelper()
		var server apiframer.StreamerStream
		client, server = freightertestutil.NewStreams[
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
			Keys:            channel.Keys{ch.Key()},
			MissedRequested: missedRequested,
		})).To(Succeed())
		Expect(MustSucceed(client.Receive()).Frame.Empty()).To(BeTrue())
	}
	// stream opens a stream of the change channel with the given name as a new user
	// that can retrieve the channel and the granted records.
	stream := func(ctx SpecContext, name string, granted ...resource.ID) user.User {
		GinkgoHelper()
		find(ctx, name)
		u := newUser(ctx, granted...)
		open(ctx, u)
		return u
	}
	// received returns the record of each sample in the next frame.
	received := func() []resource.ID {
		GinkgoHelper()
		res := MustSucceed(client.Receive())
		recordOf := svc.Signals.Records()[ch.Key()].Of
		var records []resource.ID
		for _, series := range res.Frame.Get(ch.Key()).Series {
			for sample := range series.Samples() {
				records = append(records, MustSucceed(recordOf(sample)))
			}
		}
		return records
	}
	createLabels := func(ctx SpecContext, labels ...label.Label) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Label.NewWriter(tx).CreateMany(ctx, &labels)
		})).To(Succeed())
	}
	newLabel := func() label.Label {
		return label.Label{Key: uuid.New(), Name: "change-channel", Color: labelColor}
	}
	createColors := func(ctx SpecContext, named ...color.Named) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Color.NewWriter(tx).CreateMany(ctx, named)
		})).To(Succeed())
	}
	newColor := func() color.Named {
		return color.Named{
			Key:   uuid.New(),
			Name:  "change-channel",
			Light: MustSucceed(xcolor.Parse("#ff0000")),
		}
	}
	createEnumerations := func(ctx SpecContext, enumerations ...enumeration.Enumeration) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Enumeration.NewWriter(tx).CreateMany(ctx, enumerations)
		})).To(Succeed())
	}
	newEnumeration := func() enumeration.Enumeration {
		return enumeration.Enumeration{Key: uuid.New(), Name: "change-channel"}
	}
	newRange := func(ctx SpecContext) ranger.Range {
		GinkgoHelper()
		r := ranger.Range{
			Key:  uuid.New(),
			Name: "change-channel",
			TimeRange: telem.TimeRange{
				Start: telem.SecondTS,
				End:   telem.SecondTS * 2,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Ranger.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return r
	}
	pairs := func(ranges ...ranger.Range) []kv.Pair {
		out := make([]kv.Pair, len(ranges))
		for i, r := range ranges {
			out[i] = kv.Pair{Range: r.Key, Key: "change-channel", Value: "value"}
		}
		return out
	}

	DescribeTable(
		"Should send a change only to a subject that can retrieve its record",
		func(
			ctx SpecContext,
			name string,
			prepare func(SpecContext) (resource.ID, change),
		) {
			readable, makeChange := prepare(ctx)
			stream(ctx, name, readable)
			makeChange(ctx)
			Expect(received()).To(Equal([]resource.ID{readable}))
		},
		Entry(
			"a label set",
			"sy_label_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newLabel(), newLabel()
				return label.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createLabels(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a label action",
			"sy_label_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newLabel(), newLabel()
				return label.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createLabels(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a label delete",
			"sy_label_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newLabel(), newLabel()
				createLabels(ctx, readable, denied)
				return label.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Label.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a named color set",
			"sy_color_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newColor(), newColor()
				return color.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createColors(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a named color action",
			"sy_color_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newColor(), newColor()
				return color.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createColors(ctx, readable, denied)
				}
			},
		),
		Entry(
			"a named color delete",
			"sy_color_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newColor(), newColor()
				createColors(ctx, readable, denied)
				return color.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Color.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"an enumeration set",
			"sy_enumeration_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newEnumeration(), newEnumeration()
				return enumeration.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createEnumerations(ctx, readable, denied)
				}
			},
		),
		Entry(
			"an enumeration action",
			"sy_enumeration_action_set",
			func(SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newEnumeration(), newEnumeration()
				return enumeration.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					createEnumerations(ctx, readable, denied)
				}
			},
		),
		Entry(
			"an enumeration delete",
			"sy_enumeration_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newEnumeration(), newEnumeration()
				createEnumerations(ctx, readable, denied)
				return enumeration.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Enumeration.NewWriter(tx).Delete(
							ctx,
							readable.Key,
							denied.Key,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a range KV set",
			"sy_range_kv_set",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newRange(ctx), newRange(ctx)
				return ranger.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.KV.NewWriter(tx).Create(
							ctx,
							pairs(readable, denied)...,
						)
					})).To(Succeed())
				}
			},
		),
		Entry(
			"a range KV delete",
			"sy_range_kv_delete",
			func(ctx SpecContext) (resource.ID, change) {
				GinkgoHelper()
				readable, denied := newRange(ctx), newRange(ctx)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.KV.NewWriter(tx).Create(
						ctx,
						pairs(readable, denied)...,
					)
				})).To(Succeed())
				return ranger.ResourceID(readable.Key), func(ctx SpecContext) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						w := svc.KV.NewWriter(tx)
						for _, p := range pairs(readable, denied) {
							if err := w.Delete(ctx, p.Range, p.Key); err != nil {
								return err
							}
						}
						return nil
					})).To(Succeed())
				}
			},
		),
	)

	It("Should send a reference change only through a holder a subject can read", func(
		ctx SpecContext,
	) {
		virtual := func(name string) channel.Channel {
			return channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
		}
		hidden, shown := virtual("reference_hidden"), virtual("reference_shown")
		proj := project.Project{Name: "reference-change"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			if err := svc.Channel.NewWriter(tx).Create(ctx, &hidden); err != nil {
				return err
			}
			return svc.Channel.NewWriter(tx).Create(ctx, &shown)
		})).To(Succeed())
		stream(
			ctx,
			"sy_reference_change",
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeSchematic},
		)
		// The subject cannot retrieve logs.
		var entry log.ChannelEntry
		entry.SetDefaults()
		entry.Channel = hidden.Key()
		var lg log.Log
		lg.SetDefaults()
		lg.Name, lg.Project = "hidden", &proj.Key
		lg.Channels = []log.ChannelEntry{entry}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Log.NewWriter(tx).Create(ctx, &lg)
		})).To(Succeed())
		var value schematic.ValueNodeConfig
		value.SetDefaults()
		value.Channel = shown.Key()
		sch := schematic.Schematic{
			Name:    "shown",
			Project: &proj.Key,
			Nodes: []schematic.Node{
				{Key: "value", Config: schematic.NodeConfig{Variant: value}},
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Schematic.NewWriter(tx).Create(ctx, &sch)
		})).To(Succeed())
		res := MustSucceed(client.Receive())
		var sent []string
		for _, series := range res.Frame.Get(ch.Key()).Series {
			for sample := range series.Samples() {
				sent = append(sent, string(sample))
			}
		}
		Expect(sent).To(Equal([]string{shown.ResourceID().String()}))
		// The frame comes once the commit is visible, so a read right after it sees the
		// schematic.
		var uses [][]channel.Use
		Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
			uses, err = svc.Channel.Uses(ctx, snap, channel.Keys{shown.Key()})
			return err
		})).To(Succeed())
		Expect(uses).To(HaveLen(1))
		Expect(uses[0]).To(ContainElement(HaveField("Holder", Equal(gorp.Target{
			Table: string(resource.TypeSchematic),
			Key:   sch.Key.String(),
		}))))
	})

	It("Should send the reference changes of a deployed program through its task", func(
		ctx SpecContext,
	) {
		chs := []channel.Channel{
			{Name: "deployed_in", DataType: telem.Float64T, Virtual: true},
			{Name: "deployed_out", DataType: telem.Float64T, Virtual: true},
		}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: "deployed",
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: "deployed_in * 2.0 -> deployed_out"},
			}},
		}}}
		rk := rack.Rack{Name: "deployed"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Channel.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
				return err
			}
			if err := svc.Rack.NewWriter(tx).Create(ctx, &rk); err != nil {
				return err
			}
			return svc.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		tsk := task.Task{
			Rack:   rk.Key,
			Name:   "deployed",
			Type:   arc.TaskType,
			Config: msgpack.EncodedJSON{"arc_key": a.Base().Key.String()},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
		// The subject can read channels and tasks, but not drift records or Arcs.
		stream(
			ctx,
			"sy_reference_change",
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeTask},
		)
		MustSucceed(svc.Arc.DeployProgram(ctx, a.Base().Key, rk.Key))
		in, out := chs[0].ResourceID().String(), chs[1].ResourceID().String()
		var sent []string
		for !slices.Contains(sent, in) || !slices.Contains(sent, out) {
			res := MustSucceed(client.Receive())
			for _, series := range res.Frame.Get(ch.Key()).Series {
				for sample := range series.Samples() {
					sent = append(sent, string(sample))
				}
			}
		}
		// The task's compile can write its drift record before the deploy, so the task
		// target comes in any frame or in none.
		Expect(sent).To(HaveEach(BeElementOf(in, out, tsk.ResourceID().String())))
	})

	Describe("reference changes on a stream", func() {
		valueSchematic := func(
			name string,
			proj project.Project,
			ch channel.Key,
		) schematic.Schematic {
			var value schematic.ValueNodeConfig
			value.SetDefaults()
			value.Channel = ch
			return schematic.Schematic{
				Name:    name,
				Project: &proj.Key,
				Nodes: []schematic.Node{
					{Key: "value", Config: schematic.NodeConfig{Variant: value}},
				},
			}
		}
		setup := func(ctx SpecContext) (channel.Channel, project.Project) {
			GinkgoHelper()
			shown := channel.Channel{
				Name:     "reference_" + uuid.New().String()[:8],
				DataType: telem.Float32T,
				Virtual:  true,
			}
			proj := project.Project{Name: "reference-stream"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
					return err
				}
				return svc.Channel.NewWriter(tx).Create(ctx, &shown)
			})).To(Succeed())
			return shown, proj
		}
		createSchematic := func(ctx SpecContext, sch schematic.Schematic) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Schematic.NewWriter(tx).Create(ctx, &sch)
			})).To(Succeed())
		}
		grants := []resource.ID{
			{Type: resource.TypeChannel},
			{Type: resource.TypeSchematic},
		}

		It("Should follow a keys update that removes and adds the channel", func(
			ctx SpecContext,
		) {
			shown, proj := setup(ctx)
			stream(ctx, "sy_reference_change", grants...)
			received := make(chan apiframer.StreamerResponse, 8)
			c := client
			go func() {
				defer GinkgoRecover()
				for {
					res, err := c.Receive()
					if err != nil {
						return
					}
					received <- res
				}
			}()
			// A keys update applies in the background, so each phase writes until a
			// commit shows the update.
			n := 0
			sendsAfterWrite := func() bool {
				n++
				createSchematic(ctx, valueSchematic(strconv.Itoa(n), proj, shown.Key()))
				select {
				case <-received:
					return true
				case <-time.After(300 * time.Millisecond):
					return false
				}
			}
			Expect(client.Send(apiframer.StreamerRequest{Keys: channel.Keys{}})).
				To(Succeed())
			Eventually(sendsAfterWrite, 10*time.Second).Should(BeFalse())
			keys := channel.Keys{ch.Key()}
			Expect(client.Send(apiframer.StreamerRequest{Keys: keys})).To(Succeed())
			Eventually(sendsAfterWrite, 10*time.Second).Should(BeTrue())
		})

		It("Should send the changes once a keys update first holds the channel", func(
			ctx SpecContext,
		) {
			shown, proj := setup(ctx)
			find(ctx, "sy_reference_change")
			readsShown := svcframer.ResourceIDs(channel.Keys{shown.Key()})
			u := newUser(ctx, append(readsShown, grants...)...)
			var server apiframer.StreamerStream
			client, server = freightertestutil.NewStreams[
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
				Keys: channel.Keys{shown.Key()},
			})).To(Succeed())
			Expect(MustSucceed(client.Receive()).Frame.Empty()).To(BeTrue())
			Expect(client.Send(apiframer.StreamerRequest{
				Keys:         channel.Keys{shown.Key(), ch.Key()},
				AckRequested: true,
			})).To(Succeed())
			Expect(MustSucceed(client.Receive()).Ack).To(BeTrue())
			createSchematic(ctx, valueSchematic("first-want", proj, shown.Key()))
			res := MustSucceed(client.Receive())
			var sent []string
			for _, series := range res.Frame.Get(ch.Key()).Series {
				for sample := range series.Samples() {
					sent = append(sent, string(sample))
				}
			}
			Expect(sent).To(Equal([]string{shown.ResourceID().String()}))
		})

		// wsOpen opens a stream of shown through the frame codecs of a WebSocket, as a
		// new user that can read shown and the granted records. It returns the stream,
		// which holds each response that hold picks, and the responses that reach the
		// client.
		wsOpen := func(
			ctx SpecContext,
			shown channel.Channel,
			hold func(apiframer.StreamerResponse) bool,
		) (*wsStream, <-chan apiframer.StreamerResponse) {
			GinkgoHelper()
			find(ctx, "sy_reference_change")
			u := newUser(ctx, append(
				svcframer.ResourceIDs(channel.Keys{shown.Key()}),
				grants...,
			)...)
			resolver := MustSucceed(apichannel.NewService(apichannel.ServiceConfig{
				DB:          db,
				RBAC:        svc.RBAC,
				Channel:     svc.Channel,
				Calculation: svc.Calculation,
				Status:      svc.Status,
				Holders:     svc.TaskHolders,
				Impact:      svc.Impact,
				Tree:        svc.Tree,
			}))
			var server apiframer.StreamerStream
			client, server = freightertestutil.NewStreams[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			](ctx)
			ws := newWSStream(ctx, server, resolver, hold)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Stream(subjectCtx(ctx, u.ResourceID()), ws) }()
			DeferCleanup(func() {
				ws.stop()
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
			})
			responses := make(chan apiframer.StreamerResponse, 8)
			c := client
			go func() {
				defer GinkgoRecover()
				for {
					res, err := c.Receive()
					if err != nil {
						return
					}
					select {
					case responses <- res:
					case <-ctx.Done():
						return
					}
				}
			}()
			Expect(client.Send(apiframer.StreamerRequest{
				Keys: channel.Keys{shown.Key()},
			})).To(Succeed())
			var opened apiframer.StreamerResponse
			Eventually(responses).Should(Receive(&opened))
			Expect(opened.Frame.Empty()).To(BeTrue())
			Eventually(ws.routed).Should(Receive())
			return ws, responses
		}
		// targets returns the targets of the reference changes in res.
		targets := func(res apiframer.StreamerResponse) []string {
			var out []string
			for _, series := range res.Frame.Get(ch.Key()).Series {
				for sample := range series.Samples() {
					out = append(out, string(sample))
				}
			}
			return out
		}
		// write writes a sample to shown.
		write := func(ctx SpecContext, shown channel.Channel, value float32) {
			GinkgoHelper()
			w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
				Start:          telem.Now(),
				Keys:           channel.Keys{shown.Key()},
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(
				shown.Key(),
				telem.NewSeriesV(value),
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}

		It("Should decode a channel after a keys update of only the reference change "+
			"channel", func(ctx SpecContext) {
			shown, _ := setup(ctx)
			ws, responses := wsOpen(ctx, shown, nil)
			Expect(client.Send(apiframer.StreamerRequest{
				Keys: channel.Keys{ch.Key()},
			})).To(Succeed())
			Eventually(ws.routed).Should(Receive())
			Expect(client.Send(apiframer.StreamerRequest{
				Keys:         channel.Keys{shown.Key()},
				AckRequested: true,
			})).To(Succeed())
			var res apiframer.StreamerResponse
			Eventually(responses).Should(Receive(&res))
			Expect(res.Ack).To(BeTrue())
			write(ctx, shown, 7)
			Eventually(responses).Should(Receive(&res))
			Expect(res.Frame.KeysSlice()).To(ConsistOf(shown.Key()))
			Expect(res.Frame.Get(shown.Key()).Series[0]).
				To(MatchSeriesData(telem.NewSeriesV[float32](7)))
		})

		It("Should send a change after a keys update adds the channel while the other "+
			"channels are idle", func(ctx SpecContext) {
			shown, proj := setup(ctx)
			ws, responses := wsOpen(ctx, shown, nil)
			Expect(client.Send(apiframer.StreamerRequest{
				Keys: channel.Keys{shown.Key(), ch.Key()},
			})).To(Succeed())
			Eventually(ws.routed).Should(Receive())
			createSchematic(ctx, valueSchematic("idle", proj, shown.Key()))
			var res apiframer.StreamerResponse
			Eventually(responses).Should(Receive(&res))
			Expect(res.Ack).To(BeFalse())
			Expect(targets(res)).To(Equal([]string{shown.ResourceID().String()}))
		})

		It("Should send a change committed before the stream counts the keys update "+
			"that adds the channel", func(ctx SpecContext) {
			shown, proj := setup(ctx)
			// The sender picks at random between the frame of the change and the
			// response that counts the update, so each round orders the two again.
			const rounds = 8
			hold := func(res apiframer.StreamerResponse) bool {
				return len(res.Frame.Get(shown.Key()).Series) > 0
			}
			ws, responses := wsOpen(ctx, shown, hold)
			for round := range rounds {
				write(ctx, shown, float32(round))
				Eventually(ws.held).Should(Receive())
				Expect(client.Send(apiframer.StreamerRequest{
					Keys: channel.Keys{shown.Key(), ch.Key()},
				})).To(Succeed())
				Eventually(ws.routed).Should(Receive())
				name := strconv.Itoa(round)
				createSchematic(ctx, valueSchematic(name, proj, shown.Key()))
				ws.release()
				var res apiframer.StreamerResponse
				Eventually(responses).Should(Receive(&res))
				Expect(res.Frame.Get(shown.Key()).Series[0]).
					To(MatchSeriesData(telem.NewSeriesV(float32(round))))
				Eventually(responses).Should(Receive(&res))
				Expect(targets(res)).To(Equal([]string{shown.ResourceID().String()}))
				Expect(client.Send(apiframer.StreamerRequest{
					Keys: channel.Keys{shown.Key()},
				})).To(Succeed())
				Eventually(ws.routed).Should(Receive())
			}
		})

		It("Should return the open error of a stream that holds the channel", func(
			ctx SpecContext,
		) {
			find(ctx, "sy_reference_change")
			u := newUser(ctx, grants...)
			c, server := freightertestutil.NewStreams[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Stream(subjectCtx(ctx, u.ResourceID()), server) }()
			// The keep-alive fails the open of the streamer after the stream starts to
			// read the reference changes.
			Expect(c.Send(apiframer.StreamerRequest{
				Keys:      channel.Keys{ch.Key()},
				KeepAlive: telem.Millisecond,
			})).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).
				Should(Receive(MatchError(validate.ErrValidation)))
		})

		It("Should fail a stream that falls behind the reference changes", func(
			ctx SpecContext,
		) {
			shown, proj := setup(ctx)
			slow := MustSucceed(apiframer.NewService(apiframer.ServiceConfig{
				DB:             db,
				Framer:         svc.Framer,
				Channel:        svc.Channel,
				Calculation:    svc.Calculation,
				RBAC:           svc.RBAC,
				Records:        svc.Signals.Records(),
				References:     svc.Signals.ReferenceChanges(),
				ReferenceQueue: 1,
				Errors:         errors.NewCodec(),
				Namer:          namer,
				User:           svc.User,
				APIKey:         svc.APIKey,
				Password:       svc.Password,
				Rack:           svc.Rack,
			}))
			find(ctx, "sy_reference_change")
			u := newUser(ctx, grants...)
			slowClient, server := freightertestutil.NewStreams[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			](ctx, 1, 1)
			var streamErr error
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				streamErr = slow.Stream(subjectCtx(ctx, u.ResourceID()), server)
			}()
			DeferCleanup(func() {
				Expect(slowClient.CloseSend()).To(Succeed())
				Eventually(finished).WithTimeout(5 * time.Second).Should(BeClosed())
			})
			keys := channel.Keys{ch.Key()}
			Expect(slowClient.Send(apiframer.StreamerRequest{Keys: keys})).To(Succeed())
			Expect(MustSucceed(slowClient.Receive()).Frame.Empty()).To(BeTrue())
			// The client reads nothing, so the frames back up into the queue of one.
			for i := range 8 {
				name := fmt.Sprintf("slow-%d", i)
				createSchematic(ctx, valueSchematic(name, proj, shown.Key()))
			}
			go func() {
				for {
					if _, err := slowClient.Receive(); err != nil {
						return
					}
				}
			}()
			Eventually(finished).WithTimeout(5 * time.Second).Should(BeClosed())
			Expect(streamErr).To(MatchError(
				"[framer] - the stream fell behind the reference changes",
			))
		})
	})

	It("Should not send a reference change for a target the subject cannot read", func(
		ctx SpecContext,
	) {
		virtual := func(name string) channel.Channel {
			return channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
		}
		hidden, shown := virtual(
			"reference_target_hidden",
		), virtual(
			"reference_target_shown",
		)
		proj := project.Project{Name: "reference-target"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			if err := svc.Channel.NewWriter(tx).Create(ctx, &hidden); err != nil {
				return err
			}
			return svc.Channel.NewWriter(tx).Create(ctx, &shown)
		})).To(Succeed())
		// The subject can retrieve schematics and only the shown channel.
		stream(
			ctx,
			"sy_reference_change",
			shown.ResourceID(),
			resource.ID{Type: resource.TypeSchematic},
		)
		createSchematic := func(name string, key channel.Key) {
			GinkgoHelper()
			var value schematic.ValueNodeConfig
			value.SetDefaults()
			value.Channel = key
			sch := schematic.Schematic{
				Name:    name,
				Project: &proj.Key,
				Nodes: []schematic.Node{
					{Key: "value", Config: schematic.NodeConfig{Variant: value}},
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Schematic.NewWriter(tx).Create(ctx, &sch)
			})).To(Succeed())
		}
		createSchematic("hidden target", hidden.Key())
		createSchematic("shown target", shown.Key())
		res := MustSucceed(client.Receive())
		var sent []string
		for _, series := range res.Frame.Get(ch.Key()).Series {
			for sample := range series.Samples() {
				sent = append(sent, string(sample))
			}
		}
		Expect(sent).To(Equal([]string{shown.ResourceID().String()}))
	})

	It(
		"Should send a reference change when a holder starts to write a channel it reads",
		func(
			ctx SpecContext,
		) {
			virtual := func(name string) channel.Channel {
				return channel.Channel{
					Name:     name,
					DataType: telem.Float32T,
					Virtual:  true,
				}
			}
			used, sentinel := virtual(
				"reference_direction_used",
			), virtual(
				"reference_direction_sentinel",
			)
			proj := project.Project{Name: "reference-direction"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
					return err
				}
				if err := svc.Channel.NewWriter(tx).Create(ctx, &used); err != nil {
					return err
				}
				return svc.Channel.NewWriter(tx).Create(ctx, &sentinel)
			})).To(Succeed())
			stream(
				ctx,
				"sy_reference_change",
				resource.ID{Type: resource.TypeChannel},
				resource.ID{Type: resource.TypeSchematic},
			)
			next := func() []string {
				GinkgoHelper()
				res := MustSucceed(client.Receive())
				var sent []string
				for _, series := range res.Frame.Get(ch.Key()).Series {
					for sample := range series.Samples() {
						sent = append(sent, string(sample))
					}
				}
				return sent
			}
			createReading := func(name string, key channel.Key) schematic.Schematic {
				GinkgoHelper()
				var value schematic.ValueNodeConfig
				value.SetDefaults()
				value.Channel = key
				sch := schematic.Schematic{
					Name:    name,
					Project: &proj.Key,
					Nodes: []schematic.Node{
						{Key: "value", Config: schematic.NodeConfig{Variant: value}},
					},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Schematic.NewWriter(tx).Create(ctx, &sch)
				})).To(Succeed())
				return sch
			}
			sch := createReading("direction", used.Key())
			Expect(next()).To(Equal([]string{used.ResourceID().String()}))
			var setpoint schematic.SetpointNodeConfig
			setpoint.SetDefaults()
			setpoint.CommandChannel = used.Key()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Schematic.NewWriter(tx).Apply(
					ctx,
					sch.Key,
					schematic.NewSetNodeAction(schematic.SetNodePayload{Node: schematic.Node{
						Key:    "setpoint",
						Config: schematic.NodeConfig{Variant: setpoint},
					}}),
				)
				return err
			})).To(Succeed())
			// The schematic now writes the channel as well as reading it.
			uses := MustSucceed(svc.Channel.Uses(ctx, db, []channel.Key{used.Key()}))[0]
			Expect(
				uses,
			).To(ContainElement(HaveField("Direction", channel.DirectionWrite)))
			createReading("sentinel", sentinel.Key())
			Expect(next()).To(Equal([]string{used.ResourceID().String()}))
		},
	)

	It("Should send a subject the changes to the policies of its role", func(
		ctx SpecContext,
	) {
		other := role.Role{Name: "change-channel"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		u := stream(ctx, "sy_policy_set")
		own := policy.Policy{
			Role:    u.Role,
			Name:    "change-channel",
			Objects: []resource.ID{{Type: resource.TypeLabel}},
			Actions: []access.Action{access.ActionUpdate},
		}
		denied := own
		denied.Role = other.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := rbacSvc.Policy.NewWriter(tx, false)
			if err := w.Create(ctx, &own); err != nil {
				return err
			}
			return w.Create(ctx, &denied)
		})).To(Succeed())
		// The policy that stream grants the user can reach the stream after it opens.
		var records []resource.ID
		Eventually(func() []resource.ID {
			records = received()
			return records
		}).WithTimeout(5 * time.Second).Should(ContainElement(own.ResourceID()))
		Expect(records).ToNot(ContainElement(denied.ResourceID()))
	}, SpecTimeout(10*time.Second))

	It("Should send a subject the deletes of the policies of its role", func(
		ctx SpecContext,
	) {
		find(ctx, "sy_policy_delete")
		u := newUser(ctx)
		other := role.Role{Name: "change-channel"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		own := policy.Policy{
			Role:    u.Role,
			Name:    "change-channel",
			Objects: []resource.ID{{Type: resource.TypeLabel}},
			Actions: []access.Action{access.ActionUpdate},
		}
		denied := own
		denied.Role = other.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := rbacSvc.Policy.NewWriter(tx, false)
			if err := w.Create(ctx, &own); err != nil {
				return err
			}
			return w.Create(ctx, &denied)
		})).To(Succeed())
		open(ctx, u)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, own.Key, denied.Key)
		})).To(Succeed())
		Expect(received()).To(Equal([]resource.ID{own.ResourceID()}))
	}, SpecTimeout(10*time.Second))

	It("Should send the delete of a policy that a role held at an earlier check", func(
		ctx SpecContext,
	) {
		find(ctx, "sy_policy_delete")
		u := newUser(ctx)
		other := role.Role{Name: "change-channel"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
		})).To(Succeed())
		held := policy.Policy{
			Role:    u.Role,
			Name:    "change-channel",
			Objects: []resource.ID{{Type: resource.TypeLabel}},
			Actions: []access.Action{access.ActionUpdate},
		}
		unrelated := held
		unrelated.Role = other.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := rbacSvc.Policy.NewWriter(tx, false)
			if err := w.Create(ctx, &held); err != nil {
				return err
			}
			return w.Create(ctx, &unrelated)
		})).To(Succeed())
		open(ctx, u)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return userSvc.NewWriter(tx).SetRole(ctx, other.Key, u.Key)
		})).To(Succeed())
		// The check of this delete no longer finds held among the policies of u.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, unrelated.Key)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, held.Key)
		})).To(Succeed())
		Expect(received()).To(Equal([]resource.ID{held.ResourceID()}))
	}, SpecTimeout(10*time.Second))

	It("Should carry a key update past a frame of records that it drops", func(
		ctx SpecContext,
	) {
		readable := newLabel()
		find(ctx, "sy_label_action_set")
		createLabels(ctx, readable)
		open(ctx, newUser(ctx, label.ResourceID(readable.Key)))
		// With no keys, no frame of ch passes until the next key update applies. The
		// ack shows that the relay applied the empty keys.
		Expect(client.Send(apiframer.StreamerRequest{AckRequested: true})).To(Succeed())
		Expect(MustSucceed(client.Receive()).Ack).To(BeTrue())
		Expect(client.Send(apiframer.StreamerRequest{Keys: channel.Keys{ch.Key()}})).
			To(Succeed())
		responses := make(chan apiframer.StreamerResponse, 16)
		c := client
		go func() {
			defer GinkgoRecover()
			for {
				res, err := c.Receive()
				if err != nil {
					close(responses)
					return
				}
				responses <- res
			}
		}()
		// The create of a label that the subject cannot retrieve leaves a frame with no
		// record, which Send drops. The first frame of ch after the key update carries
		// its Applied, so a dropped one passes it on.
		for range 10 {
			createLabels(ctx, newLabel())
		}
		var res apiframer.StreamerResponse
		Eventually(func(g Gomega) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Label.NewWriter(tx).Apply(
					ctx,
					readable.Key,
					label.NewSetAction(label.SetPayload{
						Path:  []string{"name"},
						Value: uuid.New().String(),
					}),
				)
			})).To(Succeed())
			g.Expect(responses).To(Receive(&res))
		}).WithTimeout(10 * time.Second).WithPolling(20 * time.Millisecond).
			Should(Succeed())
		Expect(res.Applied).To(Equal(1))
	}, SpecTimeout(15*time.Second))

	It("Should send the records of a channel that a key update adds", func(
		ctx SpecContext,
	) {
		find(ctx, "sy_label_delete")
		deletes := ch
		find(ctx, "sy_label_action_set")
		readable := newLabel()
		createLabels(ctx, readable)
		open(ctx, newUser(
			ctx,
			label.ResourceID(readable.Key),
			svcframer.ResourceIDs(channel.Keys{deletes.Key()})[0],
		))
		Expect(client.Send(apiframer.StreamerRequest{
			Keys:         channel.Keys{ch.Key(), deletes.Key()},
			AckRequested: true,
		})).To(Succeed())
		Expect(MustSucceed(client.Receive()).Ack).To(BeTrue())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Label.NewWriter(tx).Delete(ctx, readable.Key)
		})).To(Succeed())
		// The create of readable can reach the stream after the key update, so a frame
		// of ch can come before the delete.
		Eventually(func() []telem.Series {
			return MustSucceed(client.Receive()).Frame.Get(deletes.Key()).Series
		}).ShouldNot(BeEmpty())
	}, SpecTimeout(10*time.Second))

	It("Should stop sending a record once a policy no longer allows it", func(
		ctx SpecContext,
	) {
		u := stream(ctx, "sy_label_set")
		p := MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			rbacSvc,
			userSvc,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			resource.ID{Type: resource.TypeLabel},
		))
		first := newLabel()
		createLabels(ctx, first)
		Expect(received()).To(Equal([]resource.ID{label.ResourceID(first.Key)}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rbacSvc.Policy.NewWriter(tx, false).Delete(ctx, p.Key)
		})).To(Succeed())
		removed, granted := newLabel(), newLabel()
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			rbacSvc,
			userSvc,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			label.ResourceID(granted.Key),
		))
		createLabels(ctx, removed)
		createLabels(ctx, granted)
		Expect(received()).To(Equal([]resource.ID{label.ResourceID(granted.Key)}))
	})

	Describe("Calculations", func() {
		virtual := func(ctx SpecContext) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		calculate := func(ctx SpecContext, expression string) calculation.Calculation {
			GinkgoHelper()
			output := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: expression,
			}))
			return MustSucceed(creator.CalculationOf(ctx, output.Key()))
		}
		// edit sets the expression of c through an action.
		edit := func(ctx SpecContext, c calculation.Calculation, expression string) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Calculation.NewWriter(tx).Apply(
					ctx,
					c.Key,
					calculation.NewSetAction(calculation.SetPayload{
						Path:  []string{"expression"},
						Value: expression,
					}),
				)
				return err
			})).To(Succeed())
		}
		times := func(ch channel.Channel, n int) string {
			return fmt.Sprintf("return %s * %d", ch.Name, n)
		}
		// settle returns once the commits before it have passed the relay of the change
		// channel with the given name, so a stream that opens after it gets none of
		// their changes.
		settle := func(ctx SpecContext, name string) {
			GinkgoHelper()
			find(ctx, name)
			u := createUserGranted(
				ctx,
				resource.ID{Type: resource.TypeCalculation},
				resource.ID{Type: resource.TypeChannel},
				resource.ID{Type: resource.TypeFramer},
			)
			probe, server := freightertestutil.NewStreams[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- apiSvc.Stream(subjectCtx(ctx, u.ResourceID()), server) }()
			Expect(probe.Send(apiframer.StreamerRequest{
				Keys: channel.Keys{ch.Key()},
			})).To(Succeed())
			Expect(MustSucceed(probe.Receive()).Frame.Empty()).To(BeTrue())
			marker := calculation.ResourceID(calculate(ctx, "return 1").Key)
			recordOf := svc.Signals.Records()[ch.Key()].Of
			arrived := make(chan struct{})
			go func() {
				for {
					res, err := probe.Receive()
					if err != nil {
						return
					}
					for _, series := range res.Frame.Get(ch.Key()).Series {
						for sample := range series.Samples() {
							if record, err := recordOf(sample); err == nil &&
								record == marker {
								close(arrived)
								return
							}
						}
					}
				}
			}()
			Eventually(arrived).WithTimeout(10 * time.Second).Should(BeClosed())
			Expect(probe.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
		}
		// changeSample is one sample of a change channel.
		type changeSample struct {
			Record resource.ID
			Text   string
		}
		// changes returns each sample in the next frame.
		changes := func() []changeSample {
			GinkgoHelper()
			res := MustSucceed(client.Receive())
			recordOf := svc.Signals.Records()[ch.Key()].Of
			var out []changeSample
			for _, series := range res.Frame.Get(ch.Key()).Series {
				for sample := range series.Samples() {
					out = append(out, changeSample{
						Record: MustSucceed(recordOf(sample)),
						Text:   string(sample),
					})
				}
			}
			return out
		}
		// links returns every calculation and the channels that the calculations link,
		// except secret.
		links := func(
			secret channel.Channel,
			calcs ...calculation.Calculation,
		) []resource.ID {
			ids := []resource.ID{{Type: resource.TypeCalculation}}
			for _, c := range calcs {
				for _, id := range svc.Calculation.Channels(c) {
					if id != channel.ResourceID(secret.Key()) {
						ids = append(ids, id)
					}
				}
			}
			return ids
		}

		DescribeTable(
			"Should send a change to a calculation only to a subject that can read "+
				"every channel that it links",
			func(ctx SpecContext, name string) {
				open, secret := virtual(ctx), virtual(ctx)
				readable := calculate(ctx, times(open, 2))
				denied := calculate(ctx, times(secret, 2))
				settle(ctx, name)
				stream(ctx, name, links(secret, readable, denied)...)
				edit(ctx, denied, times(secret, 3))
				edit(ctx, readable, times(open, 3))
				Expect(received()).To(Equal(
					[]resource.ID{calculation.ResourceID(readable.Key)},
				))
			},
			Entry("a calculation set", "sy_calculation_set"),
			Entry("a calculation action", "sy_calculation_action_set"),
		)

		DescribeTable(
			"Should not send the change that makes a calculation read a channel "+
				"that the subject cannot read",
			func(ctx SpecContext, name string) {
				open, secret := virtual(ctx), virtual(ctx)
				c := calculate(ctx, times(open, 2))
				witness := calculate(ctx, times(open, 4))
				settle(ctx, name)
				stream(ctx, name, links(secret, c, witness)...)
				edit(ctx, c, times(secret, 2))
				edit(ctx, witness, times(open, 5))
				got := changes()
				// A sample of the edit of c leaks the hidden read. A sample of the
				// create of c means the create reached the stream.
				for _, s := range got {
					Expect(s.Text).ToNot(
						ContainSubstring(times(secret, 2)),
						"the sample of %s leaks the hidden read",
						s.Record,
					)
				}
				Expect(got).To(
					ConsistOf(HaveField("Record", calculation.ResourceID(witness.Key))),
					"samples: %v",
					got,
				)
			},
			Entry("a calculation set", "sy_calculation_set"),
			Entry("a calculation action", "sy_calculation_action_set"),
		)

		// A subject who can retrieve statuses gets every status, whatever its owner.
		It("Should send the status of a calculation to a subject who can retrieve "+
			"statuses but not the calculation", func(ctx SpecContext) {
			in := virtual(ctx)
			c := calculate(ctx, times(in, 2))
			var output channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchKeys(c.Output)).
				Entry(&output).
				Exec(ctx, db)).To(Succeed())
			stream(ctx, "sy_status_set", resource.ID{Type: resource.TypeStatus})
			st := calculation.StatusFromError(
				c.Key,
				output.Name,
				errors.New("undefined symbol: "+in.Name),
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, st)
			})).To(Succeed())
			Expect(received()).To(Equal([]resource.ID{status.ResourceID(st.Key)}))
		})

		It("Should send a missed marker to a stream that lags past the checks of its "+
			"changes, and keep the stream open", func(ctx SpecContext) {
			in, other := virtual(ctx), virtual(ctx)
			c := calculate(ctx, times(in, 2))
			find(ctx, "sy_calculation_action_set")
			u := newUser(ctx, links(other, c)...)
			lagging, server := freightertestutil.NewStreams[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			](ctx)
			var streamErr error
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				streamErr = apiSvc.Stream(subjectCtx(ctx, u.ResourceID()), server)
			}()
			Expect(lagging.Send(apiframer.StreamerRequest{
				Keys:            channel.Keys{ch.Key()},
				MissedRequested: true,
			})).To(Succeed())
			Expect(MustSucceed(lagging.Receive()).Frame.Empty()).To(BeTrue())
			// The stream reads nothing while more commits go by than its channel holds
			// checks for, so the frames that it buffered outlive their checks.
			edits := 2 * (relayBuffer + streamer.BufferSize)
			for i := range edits {
				edit(ctx, c, times(in, i+3))
			}
			// Each frame can bring a missed marker with it.
			responses := make(chan apiframer.StreamerResponse, 2*edits+2)
			go func() {
				defer close(responses)
				for {
					res, err := lagging.Receive()
					if err != nil {
						return
					}
					responses <- res
				}
			}()
			Eventually(responses).
				WithTimeout(10 * time.Second).
				Should(Receive(HaveField("Missed", BeTrue())))
			Expect(lagging.CloseSend()).To(Succeed())
			Eventually(finished).WithTimeout(5 * time.Second).Should(BeClosed())
			Expect(streamErr).ToNot(HaveOccurred())
		}, SpecTimeout(time.Minute))

		Describe("Channel actions", func() {
			type batch = actions.Scoped[channel.Key, channel.Action]
			// batches returns the channel action batches in the next frame.
			batches := func() []batch {
				GinkgoHelper()
				res := MustSucceed(client.Receive())
				var out []batch
				for _, series := range res.Frame.Get(ch.Key()).Series {
					for sample := range series.Samples() {
						var b batch
						Expect(json.Unmarshal(sample, &b)).To(Succeed())
						out = append(out, b)
					}
				}
				return out
			}
			setsExpression := func(b batch) bool {
				return slices.ContainsFunc(b.Actions, func(a channel.Action) bool {
					return a.Set != nil &&
						slices.Equal(a.Set.Path, []string{"expression"})
				})
			}
			createOn := func(ctx SpecContext, output, in channel.Channel) calculation.Key {
				GinkgoHelper()
				c := calculation.Calculation{
					Output:     output.Key(),
					Expression: times(in, 2),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Calculation.NewWriter(tx).Create(ctx, &c)
				})).To(Succeed())
				return c.Key
			}
			rename := func(ctx SpecContext, witness channel.Channel) {
				GinkgoHelper()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Channel.NewWriter(tx).
						Rename(ctx, witness.Key(), UniqueChannelName(), false)
				})).To(Succeed())
			}

			It(
				"Should send only the calculated flag of an existing output to a "+
					"subject that cannot read its calculation",
				func(ctx SpecContext) {
					in, output, witness := virtual(ctx), virtual(ctx), virtual(ctx)
					stream(
						ctx,
						"sy_channel_action_set",
						channel.ResourceID(in.Key()),
						channel.ResourceID(output.Key()),
						channel.ResourceID(witness.Key()),
					)
					key := createOn(ctx, output, in)
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.Calculation.NewWriter(tx).Delete(ctx, key)
					})).To(Succeed())
					rename(ctx, witness)
					var calculated []any
					for {
						received := batches()
						for _, b := range received {
							Expect(setsExpression(b)).To(BeFalse())
							if b.Key != output.Key() {
								continue
							}
							for _, a := range b.Actions {
								Expect(a.Set).ToNot(BeNil())
								Expect(a.Set.Path).To(Equal([]string{"calculated"}))
								calculated = append(calculated, a.Set.Value)
							}
						}
						if slices.ContainsFunc(received, func(b batch) bool {
							return b.Key == witness.Key()
						}) {
							break
						}
					}
					Expect(calculated).To(Equal([]any{true, false}))
				},
				SpecTimeout(30*time.Second),
			)

			It(
				"Should send the calculation of an existing output to a subject that "+
					"reads its calculation",
				func(ctx SpecContext) {
					in, output := virtual(ctx), virtual(ctx)
					stream(
						ctx,
						"sy_channel_action_set",
						resource.ID{Type: resource.TypeCalculation},
						channel.ResourceID(in.Key()),
						channel.ResourceID(output.Key()),
					)
					createOn(ctx, output, in)
					Expect(batches()).To(ContainElement(SatisfyAll(
						HaveField("Key", output.Key()),
						Satisfy(setsExpression),
					)))
				},
				SpecTimeout(30*time.Second),
			)

			It(
				"Should send the create of a new output with no expression to a subject "+
					"that cannot read its calculation",
				func(ctx SpecContext) {
					in := virtual(ctx)
					stream(
						ctx,
						"sy_channel_action_set",
						resource.ID{Type: resource.TypeChannel},
					)
					c := calculate(ctx, times(in, 2))
					received := batches()
					Expect(received).To(ContainElement(SatisfyAll(
						HaveField("Key", c.Output),
						HaveField("Actions", ContainElement(HaveField(
							"Create.Channel.Expression",
							BeEmpty(),
						))),
					)))
					Expect(received).ToNot(ContainElement(Satisfy(setsExpression)))
				},
				SpecTimeout(30*time.Second),
			)
		})
	})

	Describe("Access changes", func() {
		var (
			u user.User
			// labels is the policy that lets u retrieve every label.
			labels policy.Policy
		)
		BeforeEach(func(ctx SpecContext) {
			find(ctx, "sy_label_set")
			u = newUser(ctx)
			labels = MustSucceed(rbactestutil.Grant(
				ctx,
				db,
				rbacSvc,
				userSvc,
				u.Key,
				[]access.Action{access.ActionRetrieve},
				resource.ID{Type: resource.TypeLabel},
			))
		})
		// set sets the field at path of labels to value.
		set := func(ctx SpecContext, path string, value any) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rbacSvc.Policy.NewWriter(tx, false).Apply(
					ctx,
					labels.Key,
					policy.NewSetAction(
						policy.SetPayload{Path: []string{path}, Value: value},
					),
				)
			})).To(Succeed())
		}
		createLabel := func(ctx SpecContext) resource.ID {
			GinkgoHelper()
			l := newLabel()
			createLabels(ctx, l)
			return label.ResourceID(l.Key)
		}
		// missed expects the next response to be a missed marker that maps every record
		// channel to the zero range.
		missed := func() {
			GinkgoHelper()
			res := MustSucceed(client.Receive())
			Expect(res.Missed).To(BeTrue())
			Expect(res.Frame.Empty()).To(BeTrue())
			Expect(res.MissedRanges).To(HaveLen(len(svc.Signals.Records())))
			for key := range svc.Signals.Records() {
				Expect(res.MissedRanges).To(HaveKeyWithValue(key, telem.TimeRange{}))
			}
		}

		It("Should send no missed marker to a stream that did not ask for one", func(
			ctx SpecContext,
		) {
			open(ctx, u)
			first := createLabel(ctx)
			Expect(received()).To(Equal([]resource.ID{first}))
			next := newLabel()
			set(ctx, "objects", []resource.ID{first, label.ResourceID(next.Key)})
			createLabel(ctx)
			createLabels(ctx, next)
			Expect(received()).To(Equal([]resource.ID{label.ResourceID(next.Key)}))
		}, SpecTimeout(10*time.Second))

		Context("When the stream asks for missed markers", func() {
			BeforeEach(func() { missedRequested = true })

			It("Should send a missed marker after an access change", func(
				ctx SpecContext,
			) {
				open(ctx, u)
				first := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{first}))
				// The edit keeps the key of the policy.
				set(ctx, "objects", []resource.ID{first})
				createLabel(ctx)
				missed()
				set(ctx, "objects", []resource.ID{{Type: resource.TypeLabel}})
				back := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{back}))
				missed()
				again := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{again}))
			}, SpecTimeout(10*time.Second))

			It("Should send no missed marker for a change that keeps access", func(
				ctx SpecContext,
			) {
				open(ctx, u)
				set(ctx, "name", "renamed")
				first := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{first}))
				second := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{second}))
			}, SpecTimeout(10*time.Second))

			It("Should send a missed marker once the role of the subject changes", func(
				ctx SpecContext,
			) {
				open(ctx, u)
				other := role.Role{Name: "change-channel"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rbacSvc.Role.NewWriter(tx, false).Create(ctx, &other)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return userSvc.NewWriter(tx).SetRole(ctx, other.Key, u.Key)
				})).To(Succeed())
				createLabel(ctx)
				missed()
			}, SpecTimeout(10*time.Second))

			It("Should send no missed marker while a role holds many policies", func(
				ctx SpecContext,
			) {
				// The index returns the policies of a large role in no fixed order.
				for range 40 {
					MustSucceed(rbactestutil.Grant(
						ctx,
						db,
						rbacSvc,
						userSvc,
						u.Key,
						[]access.Action{access.ActionRetrieve},
						resource.ID{Type: resource.TypeLabel},
					))
				}
				open(ctx, u)
				first := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{first}))
				second := createLabel(ctx)
				Expect(received()).To(Equal([]resource.ID{second}))
			}, SpecTimeout(10*time.Second))
		})
	})
})

// labelColor is the color of the labels that the specs create.
var labelColor = color.Ref{Variant: color.FixedRef{}}

// wsStream passes the messages of a server stream through the frame codecs of a
// WebSocket: the codec of the Core decodes each request and encodes each response, and
// the codec of a client, which advances only on a request that names keys, decodes each
// response. Each Receive call after the first sends to routed, since the stream routes
// a request before it reads the next. Send holds each response that hold picks: it
// sends to held, then waits for release.
type wsStream struct {
	apiframer.StreamerStream
	ctx          context.Context
	core, client *httpframer.Codec
	frames       *codec.Codec
	hold         func(apiframer.StreamerResponse) bool
	receives     int
	routed, held chan struct{}
	releases     chan struct{}
	stopped      chan struct{}
	stop         func()
}

func newWSStream(
	ctx context.Context,
	server apiframer.StreamerStream,
	resolver codec.ChannelResolver,
	hold func(apiframer.StreamerResponse) bool,
) *wsStream {
	frames := codec.NewDynamic(resolver)
	stopped := make(chan struct{})
	return &wsStream{
		StreamerStream: server,
		ctx:            ctx,
		core:           httpframer.NewCodec(ctx, codec.NewDynamic(resolver)),
		client:         httpframer.NewCodec(ctx, frames),
		frames:         frames,
		hold:           hold,
		routed:         make(chan struct{}, 8),
		held:           make(chan struct{}, 1),
		releases:       make(chan struct{}),
		stopped:        stopped,
		stop:           sync.OnceFunc(func() { close(stopped) }),
	}
}

// release lets the held response go.
func (s *wsStream) release() {
	GinkgoHelper()
	Eventually(s.releases).Should(BeSent(struct{}{}))
}

func (s *wsStream) Receive() (apiframer.StreamerRequest, error) {
	if s.receives > 0 {
		s.routed <- struct{}{}
	}
	s.receives++
	req, err := s.StreamerStream.Receive()
	if err != nil {
		return req, err
	}
	if len(req.Keys) > 0 {
		if err = s.frames.Update(s.ctx, req.Keys); err != nil {
			return req, err
		}
	}
	encoded, err := s.core.Encode(http.WSMessage[apiframer.StreamerRequest]{
		Type:    http.WSMessageTypeData,
		Payload: req,
	})
	if err != nil {
		return req, err
	}
	var msg http.WSMessage[apiframer.StreamerRequest]
	return msg.Payload, s.core.Decode(encoded, &msg)
}

func (s *wsStream) Send(res apiframer.StreamerResponse) error {
	if s.hold != nil && s.hold(res) {
		s.held <- struct{}{}
		select {
		case <-s.releases:
		case <-s.stopped:
		}
	}
	encoded, err := s.core.Encode(http.WSMessage[apiframer.StreamerResponse]{
		Type:    http.WSMessageTypeData,
		Payload: res,
	})
	if err != nil {
		return err
	}
	var msg http.WSMessage[apiframer.StreamerResponse]
	if err = s.client.Decode(encoded, &msg); err != nil {
		return err
	}
	return s.StreamerStream.Send(msg.Payload)
}

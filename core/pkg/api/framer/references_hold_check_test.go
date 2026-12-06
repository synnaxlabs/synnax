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
	"strconv"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Reference change holds", func() {
	var (
		references, shown channel.Channel
		proj              project.Project
		client            freighter.ClientStream[
			apiframer.StreamerRequest,
			apiframer.StreamerResponse,
		]
		ws        *wsStream
		responses chan apiframer.StreamerResponse
		// end closes the stream from the client and returns the error that the
		// stream ends with. Calls after the first return the same error.
		end func() error
	)
	BeforeEach(func(ctx SpecContext) {
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames("sy_reference_change")).
			Entry(&references).
			Exec(ctx, db)).To(Succeed())
		shown = channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		proj = project.Project{Name: "reference-hold"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			return svc.Channel.NewWriter(tx).Create(ctx, &shown)
		})).To(Succeed())
	})

	// open opens a stream of shown through the frame codecs of a WebSocket, as a new
	// user that can read shown, the reference change channel, every channel, and every
	// schematic. The stream holds each response that hold picks.
	open := func(ctx SpecContext, hold func(apiframer.StreamerResponse) bool) {
		GinkgoHelper()
		u := createUserGranted(ctx, append(
			svcframer.ResourceIDs(channel.Keys{references.Key(), shown.Key()}),
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeSchematic},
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
		// The stream outlives the spec context, so that a close at cleanup ends it
		// with no error.
		life := GinkgoT().Context()
		var server apiframer.StreamerStream
		client, server = freightertestutil.NewStreams[
			apiframer.StreamerRequest,
			apiframer.StreamerResponse,
		](life)
		ws = newWSStream(life, server, resolver, hold)
		streamCtx := subjectCtx(ctx, u.ResourceID())
		streamCtx.Context = life
		done := make(chan error, 1)
		go func() { done <- apiSvc.Stream(streamCtx, ws) }()
		var (
			ended bool
			err   error
		)
		end = func() error {
			GinkgoHelper()
			if !ended {
				ended = true
				ws.stop()
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).Should(Receive(&err))
			}
			return err
		}
		DeferCleanup(func() { Expect(end()).To(Succeed()) })
		responses = make(chan apiframer.StreamerResponse, 16)
		// The goroutine can outlive the spec, so it holds its own stream and channel.
		stream, received := client, responses
		go func() {
			defer GinkgoRecover()
			for {
				res, err := stream.Receive()
				if err != nil {
					return
				}
				select {
				case received <- res:
				case <-life.Done():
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
	}
	// update sends a keys update that asks for an ack when acked is set, and returns
	// once the stream routes it.
	update := func(acked bool, keys ...channel.Key) {
		GinkgoHelper()
		Expect(client.Send(apiframer.StreamerRequest{
			Keys:         keys,
			AckRequested: acked,
		})).To(Succeed())
		Eventually(ws.routed).Should(Receive())
	}
	// next returns the next response that holds samples, is an ack, or is a missed
	// marker.
	next := func() apiframer.StreamerResponse {
		GinkgoHelper()
		for {
			var res apiframer.StreamerResponse
			Eventually(responses).Should(Receive(&res))
			if !res.Frame.Empty() || res.Ack || res.Missed {
				return res
			}
		}
	}
	// targets returns the targets of the reference changes in res.
	targets := func(res apiframer.StreamerResponse) []string {
		var out []string
		for _, series := range res.Frame.Get(references.Key()).Series {
			for sample := range series.Samples() {
				out = append(out, string(sample))
			}
		}
		return out
	}
	// nextShown returns the next response that holds samples of shown, after checking
	// that each response before it is a change of shown, and returns how many acks it
	// passed.
	nextShown := func() (apiframer.StreamerResponse, int) {
		GinkgoHelper()
		acks := 0
		for {
			res := next()
			if res.Ack {
				acks++
				continue
			}
			if len(res.Frame.Get(shown.Key()).Series) > 0 {
				return res, acks
			}
			Expect(targets(res)).To(Equal([]string{shown.ResourceID().String()}))
		}
	}
	write := func(ctx SpecContext, value float32) {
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
	expectShown := func(res apiframer.StreamerResponse, value float32) {
		GinkgoHelper()
		Expect(res.Frame.KeysSlice()).To(ConsistOf(shown.Key()))
		Expect(res.Frame.Get(shown.Key()).Series[0]).
			To(MatchSeriesData(telem.NewSeriesV(value)))
	}
	// show commits a schematic that shows shown, which changes the holders of shown.
	show := func(ctx SpecContext, name string) {
		GinkgoHelper()
		var value schematic.ValueNodeConfig
		value.SetDefaults()
		value.Channel = shown.Key()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Schematic.NewWriter(tx).Create(ctx, &schematic.Schematic{
				Name:    name,
				Project: &proj.Key,
				Nodes: []schematic.Node{
					{Key: "value", Config: schematic.NodeConfig{Variant: value}},
				},
			})
		})).To(Succeed())
	}
	// holdFirstShown picks the first response that holds samples of shown.
	holdFirstShown := func() func(apiframer.StreamerResponse) bool {
		var held atomic.Bool
		return func(res apiframer.StreamerResponse) bool {
			return len(res.Frame.Get(shown.Key()).Series) > 0 &&
				held.CompareAndSwap(false, true)
		}
	}

	It("Should decode each frame across key updates that add the channel, remove "+
		"it, and name no keys", func(ctx SpecContext) {
		open(ctx, nil)
		for round := range 3 {
			value := float32(round * 10)
			update(false, shown.Key(), references.Key())
			write(ctx, value)
			expectShown(next(), value)
			show(ctx, strconv.Itoa(round))
			Expect(targets(next())).To(Equal([]string{shown.ResourceID().String()}))
			update(false, references.Key())
			update(false)
			update(false, shown.Key())
			write(ctx, value+1)
			res, acks := nextShown()
			Expect(acks).To(BeZero())
			expectShown(res, value+1)
		}
	})

	It("Should keep a stream whose update removes the channel while a change waits "+
		"for the count of the update that added it", func(ctx SpecContext) {
		open(ctx, holdFirstShown())
		write(ctx, 1)
		Eventually(ws.held).Should(Receive())
		update(false, shown.Key(), references.Key())
		show(ctx, "held")
		update(true, shown.Key())
		ws.release()
		expectShown(next(), 1)
		write(ctx, 2)
		res, acks := nextShown()
		Expect(acks).To(Equal(1))
		expectShown(res, 2)
		update(false, shown.Key(), references.Key())
		show(ctx, "again")
		res = next()
		Expect(res.Ack).To(BeFalse())
		Expect(targets(res)).To(ContainElement(shown.ResourceID().String()))
	})

	It("Should end a stream that closes while a change waits for the count of the "+
		"update that added the channel", func(ctx SpecContext) {
		open(ctx, holdFirstShown())
		write(ctx, 1)
		Eventually(ws.held).Should(Receive())
		update(false, shown.Key(), references.Key())
		show(ctx, "closing")
		Expect(end()).To(Succeed())
	})

	It("Should send each ack that the client asks for, and none of those that the "+
		"stream asks for", func(ctx SpecContext) {
		open(ctx, nil)
		update(true, shown.Key(), references.Key())
		Expect(next().Ack).To(BeTrue())
		show(ctx, "asked")
		res := next()
		Expect(res.Ack).To(BeFalse())
		Expect(targets(res)).To(Equal([]string{shown.ResourceID().String()}))
		update(false, shown.Key())
		update(false, shown.Key(), references.Key())
		Consistently(responses).WithTimeout(300 * time.Millisecond).
			ShouldNot(Receive(HaveField("Ack", BeTrue())))
		update(true, shown.Key())
		Expect(next().Ack).To(BeTrue())
		write(ctx, 5)
		res, acks := nextShown()
		Expect(acks).To(BeZero())
		expectShown(res, 5)
	})
})

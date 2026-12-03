// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
)

// Each spec pins the answer of core/v0.62.0, where Cesium arbitrated control in
// cesium/internal/control and answered for the writer in cesium/writer_stream.go.
var _ = Describe("Check: control answers as core/v0.62.0", func() {
	var (
		db     *cesium.DB
		svc    *writer.Service
		idxA   = channel.NewKey(1, 1)
		dataA  = channel.NewKey(1, 2)
		dataA2 = channel.NewKey(1, 3)
		shared = channel.NewKey(1, 4)
		v      = channel.NewKey(1, 5)
		labels = map[channel.Key]string{
			idxA: "idxA", dataA: "dataA", dataA2: "dataA2", shared: "shared", v: "v",
		}
	)
	BeforeEach(func(ctx SpecContext) {
		db = MustOpen(cesium.Open(ctx, "db", cesium.WithFS(xfs.NewMem())))
		StartRun(db.Run)
		sharedIndex := indexChannel(shared)
		sharedIndex.Concurrency = cesium.Concurrency(control.ConcurrencyShared)
		exclusiveVirtual := virtualChannel(uint32(v))
		exclusiveVirtual.Concurrency = cesium.Concurrency(control.ConcurrencyExclusive)
		Expect(db.CreateChannel(
			ctx,
			indexChannel(idxA),
			dataChannel(dataA, idxA),
			dataChannel(dataA2, idxA),
			sharedIndex,
			exclusiveVirtual,
		)).To(Succeed())
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       confluence.NewStream[relay.Response](1000),
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
	})
	config := func(
		name string,
		keys channel.Keys,
		auths ...control.Authority,
	) writer.Config {
		return writer.Config{
			ControlSubject:   control.Subject{Key: name, Name: name},
			Keys:             keys,
			Start:            10 * telem.SecondTS,
			Authorities:      auths,
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}
	}
	openCfg := func(ctx SpecContext, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(svc.Open(context.WithoutCancel(ctx), cfg))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}
	open := func(
		ctx SpecContext,
		name string,
		keys channel.Keys,
		auths ...control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		return openCfg(ctx, config(name, keys, auths...))
	}
	// states returns the holder of each controlled channel as "name@authority".
	states := func() map[string]string {
		out := make(map[string]string)
		for _, s := range svc.ControlStates() {
			out[labels[s.Resource]] = fmt.Sprintf("%s@%d", s.Subject.Name, s.Authority)
		}
		return out
	}
	stamp := func(seconds ...telem.TimeStamp) frame.Frame {
		return frame.NewUnary(idxA, telem.NewSeriesSecondsTSV(seconds...))
	}

	Describe("Authority and ties", func() {
		It("Should keep control with the earlier writer at an equal authority on an "+
			"exclusive channel", func(ctx SpecContext) {
			a := open(ctx, "a", channel.Keys{idxA}, 5)
			b := open(ctx, "b", channel.Keys{idxA}, 5)
			Expect(a.Write(stamp(10))).To(BeTrue())
			Expect(b.Write(stamp(11))).To(BeFalse())
			Expect(states()).To(Equal(map[string]string{"idxA": "a@5"}))
		})

		It("Should give control of an exclusive channel to a higher authority",
			func(ctx SpecContext) {
				a := open(ctx, "a", channel.Keys{idxA}, 5)
				b := open(ctx, "b", channel.Keys{idxA}, 6)
				Expect(a.Write(stamp(10))).To(BeFalse())
				Expect(b.Write(stamp(10))).To(BeTrue())
				Expect(states()).To(Equal(map[string]string{"idxA": "b@6"}))
			})

		It("Should release control to the earliest of the next highest writers",
			func(ctx SpecContext) {
				a := open(ctx, "a", channel.Keys{idxA}, 9)
				b := open(ctx, "b", channel.Keys{idxA}, 5)
				c := open(ctx, "c", channel.Keys{idxA}, 5)
				d := open(ctx, "d", channel.Keys{idxA}, 4)
				Expect(a.Close()).To(Succeed())
				Expect(states()).To(Equal(map[string]string{"idxA": "b@5"}))
				Expect(b.Close()).To(Succeed())
				Expect(states()).To(Equal(map[string]string{"idxA": "c@5"}))
				Expect(c.Close()).To(Succeed())
				Expect(states()).To(Equal(map[string]string{"idxA": "d@4"}))
				Expect(d.Close()).To(Succeed())
				Expect(states()).To(BeEmpty())
			})

		It("Should give control to the earlier writer when a set authority makes a "+
			"tie", func(ctx SpecContext) {
			a := open(ctx, "a", channel.Keys{idxA}, 5)
			b := open(ctx, "b", channel.Keys{idxA}, 5)
			set := func(w *writer.Writer, auth control.Authority) {
				GinkgoHelper()
				Expect(w.SetAuthority(writer.Config{
					Authorities: []control.Authority{auth},
				})).To(Succeed())
			}
			set(a, 4)
			Expect(states()).To(Equal(map[string]string{"idxA": "b@5"}))
			set(a, 5)
			Expect(states()).To(Equal(map[string]string{"idxA": "a@5"}))
			set(b, 6)
			Expect(states()).To(Equal(map[string]string{"idxA": "b@6"}))
			set(b, 5)
			Expect(states()).To(Equal(map[string]string{"idxA": "a@5"}))
		})

		It("Should authorize every writer at or above the holder's authority on a "+
			"channel whose metadata makes it shared", func(ctx SpecContext) {
			keys := channel.Keys{shared}
			a := open(ctx, "a", keys, 5)
			b := open(ctx, "b", keys, 5)
			c := open(ctx, "c", keys, 4)
			write := func(w *writer.Writer, s telem.TimeStamp) bool {
				GinkgoHelper()
				return MustSucceed(w.Write(frame.NewUnary(
					shared,
					telem.NewSeriesSecondsTSV(s),
				)))
			}
			Expect(write(a, 10)).To(BeTrue())
			Expect(write(b, 11)).To(BeTrue())
			Expect(write(c, 12)).To(BeFalse())
			Expect(states()).To(Equal(map[string]string{"shared": "a@5"}))
		})

		It("Should share a virtual channel whose metadata says exclusive",
			func(ctx SpecContext) {
				keys := channel.Keys{v}
				a := open(ctx, "a", keys, 5)
				b := open(ctx, "b", keys, 5)
				c := open(ctx, "c", keys, 4)
				write := func(w *writer.Writer) bool {
					GinkgoHelper()
					return MustSucceed(
						w.Write(frame.NewUnary(v, telem.NewSeriesV[int64](1))),
					)
				}
				Expect(write(a)).To(BeTrue())
				Expect(write(b)).To(BeTrue())
				Expect(write(c)).To(BeFalse())
				Expect(states()).To(Equal(map[string]string{"v": "a@5"}))
			})

		It("Should open an index at its own authority", func(ctx SpecContext) {
			open(ctx, "a", channel.Keys{idxA, dataA}, 1, 5)
			Expect(states()).To(Equal(map[string]string{"idxA": "a@1", "dataA": "a@5"}))
			open(ctx, "b", channel.Keys{idxA}, 3)
			Expect(states()).To(Equal(map[string]string{"idxA": "b@3", "dataA": "a@5"}))
		})

		It("Should give an added index the highest authority of its data channels",
			func(ctx SpecContext) {
				cfg := config("a", channel.Keys{dataA, dataA2}, 3, 7)
				cfg.AutoIndex = new(true)
				openCfg(ctx, cfg)
				Expect(states()).To(Equal(map[string]string{
					"idxA": "a@7", "dataA": "a@3", "dataA2": "a@7",
				}))
			})

		It("Should give an added index the one authority of its writer",
			func(ctx SpecContext) {
				cfg := config("a", channel.Keys{dataA, dataA2}, 4)
				cfg.AutoIndex = new(true)
				openCfg(ctx, cfg)
				Expect(states()).To(Equal(map[string]string{
					"idxA": "a@4", "dataA": "a@4", "dataA2": "a@4",
				}))
			})

		It("Should move a written index to the highest authority of its data "+
			"channels on a keyed set authority, unless the call names the index",
			func(ctx SpecContext) {
				a := open(ctx, "a", channel.Keys{idxA, dataA, dataA2}, 1)
				set := func(keys channel.Keys, auths ...control.Authority) {
					GinkgoHelper()
					Expect(a.SetAuthority(writer.Config{
						Keys:        keys,
						Authorities: auths,
					})).To(Succeed())
				}
				set(channel.Keys{dataA}, 5)
				Expect(states()).To(Equal(map[string]string{
					"idxA": "a@5", "dataA": "a@5", "dataA2": "a@1",
				}))
				set(channel.Keys{dataA, idxA}, 6, 2)
				Expect(states()).To(Equal(map[string]string{
					"idxA": "a@2", "dataA": "a@6", "dataA2": "a@1",
				}))
				set(channel.Keys{dataA2}, 4)
				Expect(states()).To(Equal(map[string]string{
					"idxA": "a@6", "dataA": "a@6", "dataA2": "a@4",
				}))
				set(nil, 3)
				Expect(states()).To(Equal(map[string]string{
					"idxA": "a@3", "dataA": "a@3", "dataA2": "a@3",
				}))
				set(channel.Keys{dataA}, 1)
				Expect(states()).To(Equal(map[string]string{
					"idxA": "a@3", "dataA": "a@1", "dataA2": "a@3",
				}))
			})

		It("Should refuse an open with ErrOnUnauthorized below or at the holder of "+
			"an exclusive channel, and at the holder of a shared one",
			func(ctx SpecContext) {
				open(ctx, "a", channel.Keys{idxA, v}, 5)
				refuse := func(keys channel.Keys, auth control.Authority) error {
					cfg := config("b", keys, auth)
					cfg.ErrOnUnauthorized = new(true)
					w, err := svc.Open(context.WithoutCancel(ctx), cfg)
					if err == nil {
						Expect(w.Close()).To(Succeed())
					}
					return err
				}
				const held = "[b]<b> has no control authority - it is currently held by " +
					"[a]<a>"
				for _, auth := range []control.Authority{4, 5} {
					err := refuse(channel.Keys{idxA}, auth)
					Expect(err).To(MatchError(control.ErrUnauthorized))
					Expect(err).To(MatchError(ContainSubstring(held)))
				}
				Expect(refuse(channel.Keys{v}, 5)).To(Succeed())
				err := refuse(channel.Keys{v}, 4)
				Expect(err).To(MatchError(control.ErrUnauthorized))
				Expect(err).To(MatchError(ContainSubstring(held)))
			})
	})

	Describe("Answers without control", func() {
		It("Should refuse a write and answer the next commit with the session "+
			"start, unauthorized, and no error", func(ctx SpecContext) {
			open(ctx, "a", channel.Keys{idxA}, 5)
			b := open(ctx, "b", channel.Keys{idxA}, 4)
			Expect(b.Write(stamp(10))).To(BeFalse())
			end, authorized := MustSucceed2(b.Commit())
			Expect(end).To(Equal(10 * telem.SecondTS))
			Expect(authorized).To(BeFalse())
			end, authorized = MustSucceed2(b.Commit())
			Expect(end).To(Equal(10 * telem.SecondTS))
			Expect(authorized).To(BeTrue())
		})

		It("Should store nothing on the commit after a refused write, though the "+
			"writer took control back, and store the frame on the next commit",
			func(ctx SpecContext) {
				a := open(ctx, "a", channel.Keys{idxA}, 5)
				b := open(ctx, "b", channel.Keys{idxA}, 4)
				Expect(a.Write(stamp(10))).To(BeTrue())
				Expect(a.SetAuthority(writer.Config{
					Authorities: []control.Authority{3},
				})).To(Succeed())
				Expect(a.Write(stamp(11))).To(BeFalse())
				Expect(a.SetAuthority(writer.Config{
					Authorities: []control.Authority{5},
				})).To(Succeed())
				stored := func() int64 {
					GinkgoHelper()
					fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(idxA)))
					return fr.Get(uint32(idxA)).Len()
				}
				end, authorized := MustSucceed2(a.Commit())
				Expect(end).To(Equal(10 * telem.SecondTS))
				Expect(authorized).To(BeFalse())
				Expect(stored()).To(BeZero())
				end, authorized = MustSucceed2(a.Commit())
				Expect(end).To(Equal(10*telem.SecondTS + 1))
				Expect(authorized).To(BeTrue())
				Expect(stored()).To(BeEquivalentTo(1))
				Expect(b.Close()).To(Succeed())
			})

		It("Should answer a commit of samples on a channel that another writer took "+
			"with end 0, unauthorized, and no error", func(ctx SpecContext) {
			a := open(ctx, "a", channel.Keys{idxA}, 5)
			Expect(a.Write(stamp(10))).To(BeTrue())
			open(ctx, "b", channel.Keys{idxA}, 6)
			end, authorized := MustSucceed2(a.Commit())
			Expect(end).To(BeZero())
			Expect(authorized).To(BeFalse())
		})

		It("Should refuse to end the domain of an index while another writer holds "+
			"a data channel of it", func(ctx SpecContext) {
			a := open(ctx, "a", channel.Keys{idxA}, 5)
			Expect(a.Write(stamp(10))).To(BeTrue())
			MustSucceed2(a.Commit())
			b := open(ctx, "b", channel.Keys{dataA}, 1)
			Expect(a.EndDomain(channel.Keys{idxA})).To(BeFalse())
			Expect(b.Close()).To(Succeed())
			Expect(a.EndDomain(channel.Keys{idxA})).To(BeTrue())
		})

		It("Should authorize a set authority that leaves the writer without control",
			func(ctx SpecContext) {
				open(ctx, "a", channel.Keys{idxA}, 5)
				stream := MustSucceed(
					svc.NewStream(ctx, config("b", channel.Keys{idxA}, 4)),
				)
				sCtx, cancel := signal.Isolated()
				DeferCleanup(cancel)
				requests, responses := confluencetestutil.Attach(stream, 10)
				stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				requests.Inlet() <- writer.Request{
					Command: writer.CommandSetAuthority,
					Config:  writer.Config{Authorities: []control.Authority{3}},
				}
				var res writer.Response
				Eventually(responses.Outlet()).Should(Receive(&res))
				Expect(res.Command).To(Equal(writer.CommandSetAuthority))
				Expect(res.Authorized).To(BeTrue())
				Expect(res.Err).ToNot(HaveOccurred())
				Expect(states()).To(Equal(map[string]string{"idxA": "a@5"}))
				requests.Close()
				confluence.Drain(responses)
				Expect(sCtx.Wait()).To(Succeed())
			})
	})

	Describe("ControlStates", func() {
		It("Should hold the key and name of the subject without its group, the "+
			"channel, and the authority of each holder at each step",
			func(ctx SpecContext) {
				cfg := config("a", channel.Keys{idxA, dataA, v}, 1)
				cfg.ControlSubject.Group = 7
				a := openCfg(ctx, cfg)
				subject := control.Subject{Key: "a", Name: "a"}
				Expect(svc.ControlStates()).To(ConsistOf(
					writer.ControlState{
						Subject:   subject,
						Resource:  idxA,
						Authority: 1,
					},
					writer.ControlState{
						Subject:   subject,
						Resource:  dataA,
						Authority: 1,
					},
					writer.ControlState{
						Subject:   subject,
						Resource:  v,
						Authority: 1,
					},
				))
				b := open(ctx, "b", channel.Keys{v}, 2)
				Expect(states()).To(Equal(map[string]string{
					"idxA": "a@1", "dataA": "a@1", "v": "b@2",
				}))
				Expect(a.SetAuthority(writer.Config{
					Authorities: []control.Authority{3},
				})).To(Succeed())
				Expect(states()).To(Equal(map[string]string{
					"idxA": "a@3", "dataA": "a@3", "v": "a@3",
				}))
				Expect(b.Close()).To(Succeed())
				Expect(states()).To(Equal(map[string]string{
					"idxA": "a@3", "dataA": "a@3", "v": "a@3",
				}))
				Expect(a.Close()).To(Succeed())
				Expect(svc.ControlStates()).To(BeEmpty())
			})

		It("Should show no control for a persist only writer", func(ctx SpecContext) {
			cfg := config("p", channel.Keys{idxA, dataA})
			cfg.Mode = writer.ModePersistOnly
			p := openCfg(ctx, cfg)
			Expect(svc.ControlStates()).To(BeEmpty())
			live := config("l", channel.Keys{idxA, dataA}, 1)
			live.Start = 20 * telem.SecondTS
			openCfg(ctx, live)
			Expect(states()).To(Equal(map[string]string{"idxA": "l@1", "dataA": "l@1"}))
			Expect(p.Close()).To(Succeed())
			Expect(states()).To(Equal(map[string]string{"idxA": "l@1", "dataA": "l@1"}))
		})
	})
})

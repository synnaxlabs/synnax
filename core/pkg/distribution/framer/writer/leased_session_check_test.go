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
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// In core/v0.62.0 one Cesium writer held the stored and the virtual channels of a
// writer, so the specs pin the answers of that one writer for a writer that holds a
// stored index and a leased virtual channel.
var _ = Describe(
	"Check: a writer with stored and leased channels answers as core/v0.62.0",
	func() {
		var (
			db  *testDB
			idx channel.Key
			v   channel.Key
			rec *controlRecorder
		)
		BeforeEach(func(spec SpecContext) {
			ctx := context.WithoutCancel(spec)
			db = mustOpenDBOnFS(ctx, fs.NewMem())
			stored, virtual := GenerateChannelKey(), GenerateChannelKey()
			idx, v = channel.Key(stored), channel.Key(virtual)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: stored, IsIndex: true, DataType: telem.TimestampT},
				virtualChannel(virtual),
			)).To(Succeed())
			rec = &controlRecorder{}
			DeferCleanup(db.svc.OnControlUpdate(rec.record))
		})
		config := func(name string, auth control.Authority, keys ...channel.Key) writer.Config {
			return writer.Config{
				ControlSubject:   control.Subject{Key: name, Name: name},
				Keys:             keys,
				Start:            10 * telem.SecondTS,
				Authorities:      []control.Authority{auth},
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}
		}
		open := func(spec SpecContext, cfg writer.Config) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(db.svc.Open(context.WithoutCancel(spec), cfg))
		}
		// delivered returns each delivered transfer as "<subject from> -> <subject to>"
		// for idx or v.
		delivered := func() []string {
			var out []string
			name := func(s *writer.ControlState) string {
				if s == nil {
					return "none"
				}
				return s.Subject.Name
			}
			for _, u := range rec.batches() {
				for _, t := range u.Transfers {
					key := lo.Ternary(t.From != nil, t.From, t.To).Resource
					label := lo.Ternary(key == idx, "idx", "v")
					out = append(
						out,
						fmt.Sprintf("%s %s -> %s", label, name(t.From), name(t.To)),
					)
				}
			}
			return out
		}
		mixedFrame := func() frame.Frame {
			return frame.NewMulti(
				channel.Keys{idx, v},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](1),
				},
			)
		}

		It(
			"Should deliver nothing, close the Cesium writer, and release the hold when "+
				"a leased gate refuses the open",
			func(spec SpecContext) {
				holder := open(spec, config("holder", 9, v))
				cfg := config("mixed", 5, idx, v)
				cfg.ErrOnUnauthorized = new(true)
				Expect(db.svc.Open(context.WithoutCancel(spec), cfg)).Error().
					To(MatchError(control.ErrUnauthorized))
				Expect(delivered()).To(Equal([]string{"v none -> holder"}))
				Expect(db.svc.ControlStates()).To(ConsistOf(HaveField("Resource", v)))
				Expect(holder.Close()).To(Succeed())
				release := MustSucceed(db.svc.ClaimDelete(channel.Keys{v}))
				release()
				other := open(spec, config("other", 1, idx))
				Expect(other.Write(frame.NewUnary(idx, telem.NewSeriesSecondsTSV(10)))).
					To(BeTrue())
				_, authorized := MustSucceed2(other.Commit())
				Expect(authorized).To(BeTrue())
				Expect(other.Close()).To(Succeed())
			},
		)

		It("Should hold a leased channel against a delete until the writer closes",
			func(spec SpecContext) {
				mixed := open(spec, config("mixed", 5, idx, v))
				Expect(db.svc.ClaimDelete(channel.Keys{v})).Error().
					To(MatchError(cesium.ErrOpen))
				Expect(mixed.Close()).To(Succeed())
				release := MustSucceed(db.svc.ClaimDelete(channel.Keys{v}))
				release()
			})

		It("Should relay a write of stored and leased channels as one frame",
			func(spec SpecContext) {
				mixed := open(spec, config("mixed", 5, idx, v))
				Expect(mixed.Write(mixedFrame())).To(BeTrue())
				var res relay.Response
				Eventually(spec, db.writes.Outlet()).Should(Receive(&res))
				Expect(res.Frame.KeysSlice()).To(ConsistOf(idx, v))
				Consistently(db.writes.Outlet()).ShouldNot(Receive())
				Expect(mixed.Close()).To(Succeed())
			})

		It(
			"Should refuse a leased write without control, relay the stored series, and "+
				"make the next commit unauthorized",
			func(spec SpecContext) {
				holder := open(spec, config("holder", 9, v))
				mixed := open(spec, config("mixed", 5, idx, v))
				Expect(mixed.Write(mixedFrame())).To(BeFalse())
				var res relay.Response
				Eventually(spec, db.writes.Outlet()).Should(Receive(&res))
				Expect(res.Frame.KeysSlice()).To(ConsistOf(idx))
				end, authorized := MustSucceed2(mixed.Commit())
				Expect(end).To(Equal(10*telem.SecondTS + 1))
				Expect(authorized).To(BeFalse())
				end, authorized = MustSucceed2(mixed.Commit())
				Expect(end).To(Equal(10*telem.SecondTS + 1))
				Expect(authorized).To(BeTrue())
				Expect(mixed.Close()).To(Succeed())
				Expect(holder.Close()).To(Succeed())
			},
		)

		It("Should answer a leased write after a sticky error as authorized, with the "+
			"error, and relay nothing", func(spec SpecContext) {
			stream := MustSucceed(db.svc.NewStream(
				context.WithoutCancel(spec),
				config("mixed", 5, idx, v),
			))
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			requests, responses := confluencetestutil.Attach(stream, 10)
			stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			requests.Inlet() <- writer.Request{
				Command: writer.CommandWrite,
				Frame:   frame.NewUnary(idx, telem.NewSeriesV[float32](1)),
			}
			var res writer.Response
			Eventually(spec, responses.Outlet()).Should(Receive(&res))
			Expect(res.Authorized).To(BeFalse())
			Expect(res.Err).To(MatchError(validate.ErrValidation))
			requests.Inlet() <- writer.Request{
				Command: writer.CommandWrite,
				Frame:   frame.NewUnary(v, telem.NewSeriesV[int64](1)),
			}
			Eventually(spec, responses.Outlet()).Should(Receive(&res))
			Expect(res.Authorized).To(BeTrue())
			Expect(res.Err).To(MatchError(validate.ErrValidation))
			Consistently(db.writes.Outlet()).ShouldNot(Receive())
			requests.Close()
			confluence.Drain(responses)
			Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
		})
	},
)

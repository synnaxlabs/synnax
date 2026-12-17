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
	"fmt"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

type autoIndexClient = freighter.ClientStream[
	apiframer.WriterRequest,
	apiframer.WriterResponse,
]

var _ = Describe("Check: create access on the indexes that a writer stamps", func() {
	// createDenied matches the refusal of a create of ch for u.
	createDenied := func(u user.User, ch channel.Channel) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(fmt.Sprintf(
				"user:%s cannot create framer:%d: %s",
				u.Key,
				ch.Key(),
				access.ErrDenied,
			)),
		)
	}
	framerIDs := func(chs ...channel.Channel) []resource.ID {
		return svcframer.ResourceIDs(channel.KeysFromChannels(chs))
	}

	Describe("The shapes of a writer that auto indexes", func() {
		createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		createIndex := func(ctx SpecContext) channel.Channel {
			GinkgoHelper()
			return createChannel(ctx, channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			})
		}
		createData := func(ctx SpecContext, index channel.Channel) channel.Channel {
			GinkgoHelper()
			return createChannel(ctx, channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			})
		}
		createVirtual := func(ctx SpecContext) channel.Channel {
			GinkgoHelper()
			return createChannel(ctx, channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			})
		}
		type shape struct {
			keys channel.Keys
			// grants holds the objects of each create policy of the subject.
			grants [][]resource.ID
			mode   apiframer.WriterMode
			// refused is the index that the open must name.
			refused channel.Channel
		}

		DescribeTable(
			"Should refuse the open and name the index when the subject may not "+
				"create an index that the writer stamps",
			func(ctx SpecContext, newShape func(SpecContext) shape) {
				s := newShape(ctx)
				u := MustSucceed(rbactestutil.CreateUser(
					ctx, db, rbacSvc, userSvc,
					user.User{Name: "auto-index-check-" + uuid.New().String()},
				))
				for _, objects := range s.grants {
					MustSucceed(rbactestutil.Grant(
						ctx, db, rbacSvc, userSvc, u.Key,
						[]access.Action{access.ActionCreate},
						objects...,
					))
				}
				client, server := freightertestutil.NewStreams[
					apiframer.WriterRequest,
					apiframer.WriterResponse,
				](ctx)
				done := make(chan error, 1)
				go func() {
					done <- apiSvc.Write(subjectCtx(ctx, u.ResourceID()), server)
				}()
				Expect(client.Send(apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						ControlSubject: control.Subject{Name: "auto index check"},
						Keys:           s.keys,
						Start:          telem.SecondTS,
						AutoIndex:      true,
						Mode:           s.mode,
					},
				})).To(Succeed())
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(5 * time.Second).
					Should(Receive(createDenied(u, s.refused)))
			},
			Entry("for two data channels of one index", func(ctx SpecContext) shape {
				idx := createIndex(ctx)
				a, b := createData(ctx, idx), createData(ctx, idx)
				return shape{
					keys:    channel.Keys{a.Key(), b.Key()},
					grants:  [][]resource.ID{framerIDs(a, b)},
					refused: idx,
				}
			}, SpecTimeout(15*time.Second)),
			Entry(
				"for data channels of two indexes, when the subject may create only "+
					"the first index",
				func(ctx SpecContext) shape {
					first, second := createIndex(ctx), createIndex(ctx)
					a, b := createData(ctx, first), createData(ctx, second)
					return shape{
						keys:    channel.Keys{a.Key(), b.Key()},
						grants:  [][]resource.ID{framerIDs(a, b, first)},
						refused: second,
					}
				},
				SpecTimeout(15*time.Second),
			),
			Entry(
				"for data channels of two indexes, when the subject may create only "+
					"the second index",
				func(ctx SpecContext) shape {
					first, second := createIndex(ctx), createIndex(ctx)
					a, b := createData(ctx, first), createData(ctx, second)
					return shape{
						keys:    channel.Keys{a.Key(), b.Key()},
						grants:  [][]resource.ID{framerIDs(a, b, second)},
						refused: first,
					}
				},
				SpecTimeout(15*time.Second),
			),
			Entry("for the same data channel twice in the keys", func(
				ctx SpecContext,
			) shape {
				idx := createIndex(ctx)
				d := createData(ctx, idx)
				return shape{
					keys:    channel.Keys{d.Key(), d.Key()},
					grants:  [][]resource.ID{framerIDs(d)},
					refused: idx,
				}
			}, SpecTimeout(15*time.Second)),
			Entry("for a writer that only streams", func(ctx SpecContext) shape {
				idx := createIndex(ctx)
				d := createData(ctx, idx)
				return shape{
					keys:    channel.Keys{d.Key()},
					grants:  [][]resource.ID{framerIDs(d)},
					mode:    svcframer.WriterModeStreamOnly,
					refused: idx,
				}
			}, SpecTimeout(15*time.Second)),
			Entry("for a virtual channel beside the data channel", func(
				ctx SpecContext,
			) shape {
				idx := createIndex(ctx)
				d, v := createData(ctx, idx), createVirtual(ctx)
				return shape{
					keys:    channel.Keys{v.Key(), d.Key()},
					grants:  [][]resource.ID{framerIDs(d, v)},
					refused: idx,
				}
			}, SpecTimeout(15*time.Second)),
			Entry("for a calculated channel beside the data channel", func(
				ctx SpecContext,
			) shape {
				idx := createIndex(ctx)
				d := createData(ctx, idx)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: fmt.Sprintf("return %s * 2", createVirtual(ctx).Name),
				}))
				return shape{
					keys:    channel.Keys{calc.Key(), d.Key()},
					grants:  [][]resource.ID{framerIDs(d, calc)},
					refused: idx,
				}
			}, SpecTimeout(15*time.Second)),
			Entry(
				"for a grant on the channel type, which does not cover the index as "+
					"a framer object",
				func(ctx SpecContext) shape {
					idx := createIndex(ctx)
					d := createData(ctx, idx)
					return shape{
						keys: channel.Keys{d.Key()},
						grants: [][]resource.ID{
							framerIDs(d),
							{{Type: resource.TypeChannel}},
						},
						refused: idx,
					}
				},
				SpecTimeout(15*time.Second),
			),
		)
	})

	for _, pointerLog := range []bool{true, false} {
		Context(fmt.Sprintf("When the pointer log is %v", pointerLog), func() {
			var (
				st      storagetestutil.Layer
				nodeDB  *gorp.DB
				l       *service.Layer
				api     *apiframer.Service
				idx     channel.Channel
				indexed channel.Channel
			)
			createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
				GinkgoHelper()
				Expect(nodeDB.WithTx(ctx, func(tx gorp.Tx) error {
					return l.Channel.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				return ch
			}
			BeforeEach(func(ctx SpecContext) {
				st = DeferClose(storagetestutil.OpenLayer(
					GinkgoT().Context(),
					storage.LayerConfig{
						PointerLogEnabled: new(pointerLog),
						TSFS:              FileSystems["memFS"](),
					},
				))
				node := testutil.NewNode(
					ctx,
					distribution.LayerConfig{Storage: st.Layer},
				)
				nodeDB = node.DB
				l = MustOpenContext(layer.Open(ctx, node))
				StartRun(l.Framer.Run)
				api = MustSucceed(apiframer.NewService(apiframer.ServiceConfig{
					Namer: MustSucceed(apichannel.NewNamer(apichannel.NamerConfig{
						DB:      nodeDB,
						Channel: l.Channel,
						RBAC:    l.RBAC,
					})),
					DB:          nodeDB,
					Framer:      l.Framer,
					Channel:     l.Channel,
					RBAC:        l.RBAC,
					Records:     l.Signals.Records(),
					Errors:      errors.NewCodec(auth.ErrorProvider()),
					User:        l.User,
					APIKey:      l.APIKey,
					Password:    l.Password,
					Rack:        l.Rack,
					Task:        l.Task,
					Calculation: l.Calculation,
				}))
				idx = createChannel(ctx, channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				})
				indexed = createChannel(ctx, channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					LocalIndex: idx.LocalKey,
				})
			})
			// dataOnly creates a user that may create only the data channel.
			dataOnly := func(ctx SpecContext) user.User {
				GinkgoHelper()
				u := MustSucceed(rbactestutil.CreateUser(
					ctx, nodeDB, l.RBAC, l.User,
					user.User{Name: "auto-index-check-" + uuid.New().String()},
				))
				MustSucceed(rbactestutil.Grant(
					ctx, nodeDB, l.RBAC, l.User, u.Key,
					[]access.Action{access.ActionCreate},
					framerIDs(indexed)...,
				))
				return u
			}
			// dial opens a writer of the data channel at authority 200 with auto index
			// for u. It returns the client stream, the channel of the result of the
			// writer, and the error of the open, which is nil when the writer opened.
			dial := func(
				ctx SpecContext,
				u user.User,
			) (autoIndexClient, chan error, error) {
				GinkgoHelper()
				sCtx, cancel := context.WithCancel(ctx)
				DeferCleanup(cancel)
				client, server := freightertestutil.NewStreams[
					apiframer.WriterRequest,
					apiframer.WriterResponse,
				](sCtx)
				done := make(chan error, 1)
				go func() {
					done <- api.Write(subjectCtx(ctx, u.ResourceID()), server)
				}()
				Expect(client.Send(apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						ControlSubject:   control.Subject{Name: "data only"},
						Keys:             channel.Keys{indexed.Key()},
						Start:            10 * telem.SecondTS,
						Authorities:      []uint32{200},
						AutoIndex:        true,
						EnableAutoCommit: true,
					},
				})).To(Succeed())
				first := make(chan apiframer.WriterResponse, 1)
				go func() {
					if res, err := client.Receive(); err == nil {
						first <- res
					}
				}()
				var openErr error
				Eventually(func() bool {
					select {
					case res := <-first:
						if res.Command != svcframer.WriterCommandOpen {
							openErr = errors.Newf("first response %+v", res)
						}
						return true
					case openErr = <-done:
						if openErr == nil {
							openErr = errors.New("writer ended before it opened")
						}
						return true
					default:
						return false
					}
				}).WithTimeout(10 * time.Second).Should(BeTrue())
				return client, done, openErr
			}
			// finish closes the writer, and checks that it ends with no error.
			finish := func(client autoIndexClient, done chan error) {
				GinkgoHelper()
				Expect(client.CloseSend()).To(Succeed())
				Eventually(done).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
			}
			stored := func(ctx SpecContext, ch channel.Channel) []byte {
				GinkgoHelper()
				key := cesium.ChannelKey(ch.Key())
				return MustSucceed(
					st.TS.Read(ctx, telem.TimeRangeMax, key),
				).Get(key).Data()
			}

			It("Should refuse the open and store no stamp of the index for a "+
				"subject that may create only the data channel", func(ctx SpecContext) {
				u := dataOnly(ctx)
				client, done, openErr := dial(ctx, u)
				if openErr == nil {
					Expect(client.Send(apiframer.WriterRequest{
						Command: apiframer.WriterCommandWrite,
						Frame: frame.NewUnary(
							indexed.Key(),
							telem.NewSeriesV[int64](1, 2, 3),
						),
					})).To(Succeed())
					finish(client, done)
				}
				Expect(stored(ctx, idx)).To(BeEmpty())
				Expect(openErr).To(createDenied(u, idx))
			}, SpecTimeout(30*time.Second))

			It("Should leave control of the index to its holder for a subject that "+
				"may create only the data channel", func(ctx SpecContext) {
				holder := DeferClose(MustSucceed(l.Framer.OpenWriter(
					ctx,
					svcframer.WriterConfig{
						ControlSubject:   control.Subject{Name: "holder"},
						Keys:             channel.Keys{idx.Key()},
						Start:            10 * telem.SecondTS,
						Authorities:      []control.Authority{100},
						EnableAutoCommit: new(false),
						Sync:             new(true),
					},
				)))
				Expect(holder.Write(frame.NewUnary(
					idx.Key(),
					telem.NewSeriesSecondsTSV(10, 11),
				))).To(BeTrue())
				MustCommit(holder)
				u := dataOnly(ctx)
				client, done, openErr := dial(ctx, u)
				authorized := MustSucceed(holder.Write(frame.NewUnary(
					idx.Key(),
					telem.NewSeriesSecondsTSV(12),
				)))
				if openErr == nil {
					finish(client, done)
				}
				Expect(authorized).To(BeTrue())
				Expect(openErr).To(createDenied(u, idx))
			}, SpecTimeout(30*time.Second))
		})
	}
})

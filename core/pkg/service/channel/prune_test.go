// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
)

var _ = Describe("Untyped channel deletion", func() {
	It("Should delete each unreferenced channel with no data type and keep the rest",
		func(ctx SpecContext) {
			// The computing holder has no generated codec, so the store encodes with
			// msgpack.
			db := DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
			StartRun(db.Run)
			free := func(name string, local channel.LocalKey) channel.Channel {
				return channel.Channel{
					Name:        name,
					RawKey: distchannel.NewKey(node.KeyFree, local),
					Virtual:     true,
				}
			}
			unreferenced := free("unreferenced", 7101)
			typed := free("typed", 7102)
			typed.DataType = telem.Float64T
			calculated := free("calculated", 7103)
			restricted := free("restricted", 7104)
			restricted.IsIndex = true
			holder := free("holder", 7105)
			holder.DataType = telem.Float64T
			holder.LocalIndex = restricted.LocalKey
			createStored(ctx, db, unreferenced, typed, calculated, restricted, holder)
			core, logs := observer.New(zapcore.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			cfg, _ := serviceConfig(ctx, testutil.NewNode(ctx), db)
			svc := MustOpen(channel.OpenService(ctx, cfg, channel.ServiceConfig{
				Computes: func(u channel.Use) bool {
					return u.Holder.Table == "computing_holder" &&
						u.Direction == channel.DirectionWrite
				},
			}))
			computing := MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[string, *taggedHolder]{
					DB:   db,
					Name: "computing_holder",
					References: []gorp.Reference[string, *taggedHolder]{
						gorp.NewKeyReference(
							gorp.KeyReferenceConfig[string, *taggedHolder, channel.Key]{
								Name:     "channel",
								Table:    "channel",
								OnDelete: gorp.Cascade,
								Kind:     gorp.Use,
								Tag:      channel.DirectionWrite.Tag(),
								Targets: func(h *taggedHolder) []channel.Key {
									return []channel.Key{h.Channel}
								},
								Detach: func(h *taggedHolder, _ channel.Key) {
									h.Channel = 0
								},
							},
						),
					},
				}),
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return computing.NewCreate().
					Entry(&taggedHolder{Key: "calculation", Channel: calculated.Key()}).
					Exec(ctx, tx)
			})).To(Succeed())
			ins := alamos.New("test", alamos.WithLogger(logger))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.UntypedDeleteMigration().Run(ctx, tx, ins)
			})).To(Succeed())
			var stored []channel.Channel
			Expect(
				gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Channel](), &stored).
					Exec(ctx, db),
			).To(Succeed())
			keys := channel.KeysFromChannels(stored)
			Expect(keys).To(ContainElements(
				typed.Key(), calculated.Key(), restricted.Key(), holder.Key(),
			))
			Expect(keys).NotTo(ContainElement(unreferenced.Key()))
			deleted := logs.FilterMessage("deleted a channel with no data type").All()
			Expect(deleted).To(HaveLen(1))
			Expect(deleted[0].ContextMap()).To(HaveKeyWithValue("name", "unreferenced"))
			kept := logs.FilterMessage(
				"kept a channel with no data type that another entry references",
			).All()
			Expect(kept).To(HaveLen(1))
			Expect(kept[0].ContextMap()).To(HaveKeyWithValue("name", "restricted"))
			Expect(kept[0].ContextMap()).To(HaveKeyWithValue(
				"holder", "channel "+holder.Key().String(),
			))
		},
	)
})

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/ir"
	symboltestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// program returns a program of one node with the given key, type, and channels.
func program(key, nodeType string, channels types.Channels) arc.Program {
	return arc.Program{Nodes: []ir.Node{{Key: key, Type: nodeType, Channels: channels}}}
}

var _ = Describe("Dependencies", Ordered, func() {
	var (
		db         *gorp.DB
		channelSvc *channel.Service
	)

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: node.DB,
		}))
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: node.DB,
		}))
		groupSvc := channeltestutil.OpenGroups(ctx, node.DB)
		channelSvc = channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
	})

	// create creates ch and returns it with its key.
	create := func(ctx SpecContext, ch channel.Channel) *channel.Channel {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return &ch
	}
	// createVirtual creates a virtual channel with the given name and data type.
	createVirtual := func(
		ctx SpecContext,
		name string,
		dt telem.DataType,
	) *channel.Channel {
		GinkgoHelper()
		return create(ctx, channel.Channel{Name: name, Virtual: true, DataType: dt})
	}

	Describe("NewDependencies", func() {
		It("Should build dependencies with read node channels", func(ctx SpecContext) {
			ch := createVirtual(ctx, "sensor_1", telem.Float32T)

			prog := program("read_node", "on", types.Channels{
				Read: map[uint32]string{uint32(ch.Key()): "sensor_1"},
			})

			deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
			Expect(deps.Reads.Contains(ch.Key())).To(BeTrue())
			Expect(deps.Writes.Contains(ch.Key())).To(BeFalse())
			Expect(deps.ChannelDigests).To(HaveLen(1))
			Expect(deps.ChannelDigests[0].Key).To(Equal(uint32(ch.Key())))
			Expect(deps.ChannelDigests[0].DataType).To(Equal(telem.Float32T))
		})

		It("Should add channels from write nodes to writes set", func(ctx SpecContext) {
			ch := createVirtual(ctx, "actuator_1", telem.Float64T)

			prog := program("write_node", "write", types.Channels{
				Write: map[uint32]string{
					uint32(ch.Key()): "actuator_1",
				},
			})

			deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
			Expect(deps.Writes.Contains(ch.Key())).To(BeTrue())
			Expect(deps.Reads.Contains(ch.Key())).To(BeFalse())
		})

		It("Should add Channels.Write to writes set", func(ctx SpecContext) {
			ch := createVirtual(ctx, "output_1", telem.Int32T)

			prog := program("any_node", "constant", types.Channels{
				Write: map[uint32]string{uint32(ch.Key()): "output_1"},
			})

			deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
			Expect(deps.Writes.Contains(ch.Key())).To(BeTrue())
			Expect(deps.Reads.Contains(ch.Key())).To(BeFalse())
		})

		It(
			"Should name every channel the program touches, including index channels, "+
				"and mark the virtual ones as shared",
			func(ctx SpecContext) {
				indexCh := create(ctx, channel.Channel{
					Name:     "names_index",
					DataType: telem.TimestampT,
					IsIndex:  true,
				})
				cmdCh := &channel.Channel{
					Name:       "names_cmd",
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				}
				inputCh := &channel.Channel{
					Name:     "names_input",
					Virtual:  true,
					DataType: telem.Int32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := channelSvc.NewWriter(tx)
					if err := w.Create(ctx, cmdCh); err != nil {
						return err
					}
					return w.Create(ctx, inputCh)
				})).To(Succeed())
				prog := program("names_node", "on", types.Channels{
					Read: map[uint32]string{
						uint32(inputCh.Key()): "names_input",
					},
					Write: map[uint32]string{
						uint32(cmdCh.Key()): "names_cmd",
					},
				})
				deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
				Expect(deps.Names).To(Equal(map[channel.Key]string{
					indexCh.Key(): "names_index",
					cmdCh.Key():   "names_cmd",
					inputCh.Key(): "names_input",
				}))
				Expect(deps.Shared).To(Equal(set.New(inputCh.Key())))
			},
		)

		It("Should track index channels for reads", func(ctx SpecContext) {
			indexCh := create(ctx, channel.Channel{
				Name:     "time_index",
				DataType: telem.TimestampT,
				IsIndex:  true,
				Virtual:  false,
			})

			dataCh := create(ctx, channel.Channel{
				Name:       "data_with_index",
				Virtual:    false,
				DataType:   telem.Float32T,
				LocalIndex: indexCh.LocalKey,
			})

			prog := program("read_node", "on", types.Channels{
				Read: map[uint32]string{
					uint32(dataCh.Key()): "data_with_index",
				},
			})

			deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
			Expect(deps.Reads.Contains(dataCh.Key())).To(BeTrue())
			Expect(deps.Reads.Contains(indexCh.Key())).To(BeTrue())
			Expect(deps.ChannelDigests).To(HaveLen(2))
		})

		It("Should track index channels for writes", func(ctx SpecContext) {
			indexCh := create(ctx, channel.Channel{
				Name:     "write_time_index",
				DataType: telem.TimestampT,
				IsIndex:  true,
				Virtual:  false,
			})

			dataCh := create(ctx, channel.Channel{
				Name:       "write_data_with_index",
				Virtual:    false,
				DataType:   telem.Float32T,
				LocalIndex: indexCh.LocalKey,
			})

			prog := program("write_node", "write", types.Channels{
				Write: map[uint32]string{
					uint32(dataCh.Key()): "write_data_with_index",
				},
			})

			deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
			Expect(deps.Writes.Contains(dataCh.Key())).To(BeTrue())
			Expect(deps.Writes.Contains(indexCh.Key())).To(BeTrue())
		})

		It(
			"Should handle nodes with both read and write channels",
			func(ctx SpecContext) {
				readCh := createVirtual(ctx, "input_sensor", telem.Float32T)

				writeCh := createVirtual(ctx, "output_actuator", telem.Float32T)

				prog := program("mixed_node", "transform", types.Channels{
					Read: map[uint32]string{
						uint32(readCh.Key()): "input_sensor",
					},
					Write: map[uint32]string{
						uint32(writeCh.Key()): "output_actuator",
					},
				})

				deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
				Expect(deps.Reads.Contains(readCh.Key())).To(BeTrue())
				Expect(deps.Writes.Contains(writeCh.Key())).To(BeTrue())
				Expect(deps.ChannelDigests).To(HaveLen(2))
			},
		)

		It(
			"Should handle multiple nodes with overlapping channels",
			func(ctx SpecContext) {
				sharedCh := createVirtual(ctx, "shared_channel", telem.Float32T)

				prog := arc.Program{
					Nodes: []ir.Node{
						{
							Key:  "node_1",
							Type: "on",
							Channels: types.Channels{
								Read: map[uint32]string{
									uint32(sharedCh.Key()): "shared_channel",
								},
							},
						},
						{
							Key:  "node_2",
							Type: "on",
							Channels: types.Channels{
								Read: map[uint32]string{
									uint32(sharedCh.Key()): "shared_channel",
								},
							},
						},
					},
				}

				deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
				Expect(deps.Reads.Contains(sharedCh.Key())).To(BeTrue())
				Expect(deps.ChannelDigests).To(HaveLen(1))
			},
		)

		It("Should handle empty module", func(ctx SpecContext) {
			prog := arc.Program{
				Nodes: []ir.Node{},
			}
			deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
			Expect(deps.Reads).To(BeEmpty())
			Expect(deps.Writes).To(BeEmpty())
			Expect(deps.ChannelDigests).To(BeEmpty())
		})

		It(
			"Should handle module with nodes that have no channels",
			func(ctx SpecContext) {
				prog := arc.Program{
					Nodes: []ir.Node{
						{
							Key:      "constant_node",
							Type:     "constant",
							Channels: types.Channels{},
						},
					},
				}

				deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
				Expect(deps.Reads).To(BeEmpty())
				Expect(deps.Writes).To(BeEmpty())
				Expect(deps.ChannelDigests).To(BeEmpty())
			},
		)

		It("Should return error when channel retrieval fails", func(ctx SpecContext) {
			prog := program("invalid_node", "on", types.Channels{
				Read: map[uint32]string{999999: "nonexistent"},
			})

			Expect(runtime.NewDependencies(ctx, db, channelSvc, prog)).
				Error().To(MatchError(query.ErrNotFound))
		})

		It(
			"Should not add index channel to sets when channel is virtual",
			func(ctx SpecContext) {
				virtualCh := createVirtual(ctx, "virtual_no_index", telem.Float32T)

				prog := program("read_node", "on", types.Channels{
					Read: map[uint32]string{
						uint32(virtualCh.Key()): "virtual_no_index",
					},
				})

				deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
				Expect(deps.Reads.Contains(virtualCh.Key())).To(BeTrue())
				Expect(deps.ChannelDigests).To(HaveLen(1))
			},
		)

		It(
			"Should handle interval-triggered function with stateful variable writing to channel",
			func(ctx SpecContext) {
				virtCh := createVirtual(ctx, "virt_stateful_test", telem.Float32T)

				prog := arc.Text{
					Raw: fmt.Sprintf(`
					func cat() {
						counter f32 $= 1.0
						counter += 1.2
						%s = counter
					}
					interval(period=500ms) -> cat()
				`, virtCh.Name),
				}

				symbols := resolver.New(channelSvc, db)
				compiled := MustSucceed(
					arc.CompileText(ctx, prog, symboltestutil.NewRoot(symbols)),
				)

				deps := MustSucceed(
					runtime.NewDependencies(ctx, db, channelSvc, compiled),
				)
				Expect(deps.Reads).To(BeEmpty())
				Expect(deps.Writes.Contains(virtCh.Key())).To(BeTrue())
				Expect(deps.Writes).To(HaveLen(1))
				Expect(deps.ChannelDigests).To(HaveLen(1))
				Expect(deps.ChannelDigests[0].Key).To(Equal(uint32(virtCh.Key())))
				Expect(deps.ChannelDigests[0].DataType).To(Equal(telem.Float32T))
			},
		)

		It(
			"Should add dynamic set_authority channel to writes even if never written to",
			func(ctx SpecContext) {
				triggerCh := createVirtual(ctx, "dyn_auth_trigger", telem.Uint8T)

				valveCh := createVirtual(ctx, "dyn_auth_valve", telem.Uint8T)

				prog := arc.Text{
					Raw: fmt.Sprintf(`
					sequence seq() {
						stage claim {
							1 -> set_authority(value=100, channel=%s)
						}
					}
					%s => seq()
				`, valveCh.Name, triggerCh.Name),
				}

				symbols := resolver.New(channelSvc, db)
				compiled := MustSucceed(
					arc.CompileText(ctx, prog, symboltestutil.NewRoot(symbols)),
				)

				deps := MustSucceed(
					runtime.NewDependencies(ctx, db, channelSvc, compiled),
				)
				Expect(deps.Writes.Contains(valveCh.Key())).To(BeTrue(),
					"channel referenced only in set_authority config should be in writes")
			},
		)

		It(
			"Should add authority-declared channels to writes even if not in any node",
			func(ctx SpecContext) {
				authOnlyCh := createVirtual(ctx, "authority_only_ch", telem.Float64T)

				prog := arc.Program{
					Authorities: ir.Authorities{
						Channels: map[uint32]uint8{
							uint32(authOnlyCh.Key()): 100,
						},
					},
					Nodes: []ir.Node{},
				}

				deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
				Expect(deps.Writes.Contains(authOnlyCh.Key())).To(BeTrue())
				Expect(deps.ChannelDigests).To(HaveLen(1))
				Expect(deps.ChannelDigests[0].Key).To(Equal(uint32(authOnlyCh.Key())))
			},
		)

		It(
			"Should build complete dependencies with complex module",
			func(ctx SpecContext) {
				indexCh := create(ctx, channel.Channel{
					Name:     "complex_index",
					DataType: telem.TimestampT,
					IsIndex:  true,
					Virtual:  false,
				})

				readCh1 := create(ctx, channel.Channel{
					Name:       "complex_read_1",
					Virtual:    false,
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				})

				readCh2 := createVirtual(ctx, "complex_read_2", telem.Float64T)

				writeCh := create(ctx, channel.Channel{
					Name:       "complex_write",
					Virtual:    false,
					DataType:   telem.Int32T,
					LocalIndex: indexCh.LocalKey,
				})

				prog := arc.Program{
					Nodes: []ir.Node{
						{
							Key:  "read_node",
							Type: "on",
							Channels: types.Channels{
								Read: map[uint32]string{
									uint32(readCh1.Key()): "complex_read_1",
									uint32(readCh2.Key()): "complex_read_2",
								},
							},
						},
						{
							Key:  "write_node",
							Type: "write",
							Channels: types.Channels{
								Write: map[uint32]string{
									uint32(readCh1.Key()): "complex_read_1",
									uint32(writeCh.Key()): "complex_write",
								},
							},
						},
					},
				}

				deps := MustSucceed(runtime.NewDependencies(ctx, db, channelSvc, prog))
				Expect(deps.Reads.Contains(readCh1.Key())).To(BeTrue())
				Expect(deps.Reads.Contains(readCh2.Key())).To(BeTrue())
				Expect(deps.Reads.Contains(indexCh.Key())).To(BeTrue())
				Expect(deps.Writes.Contains(readCh1.Key())).To(BeTrue())
				Expect(deps.Writes.Contains(writeCh.Key())).To(BeTrue())
				Expect(deps.Writes.Contains(indexCh.Key())).To(BeTrue())
				Expect(deps.ChannelDigests).To(HaveLen(4))
			},
		)
	})
})

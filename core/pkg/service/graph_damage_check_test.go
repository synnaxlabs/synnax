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
	"bytes"
	"context"
	"os"
	"path"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs/errorfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	arcv4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/io/fs/testutil/pebblefs"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// graphInputs are the inputs of a graph node of function typ for ch.
func graphInputs(typ string, ch channelv1.Channel) msgpack.EncodedJSON {
	return msgpack.EncodedJSON{"type": typ, "channel": float64(ch.Key())}
}

// graphEdge is an edge from the output of the node from into param of the node to.
func graphEdge(from, to, param string) graph.Edge {
	return graph.Edge{
		Key:    from + "-" + to + "-" + param,
		Source: ir.Handle{Node: from, Param: ir.DefaultOutputParam},
		Target: ir.Handle{Node: to, Param: param},
	}
}

// graphWrite is a graph that writes the samples of from to to.
func graphWrite(from, to channelv1.Channel) graph.Graph {
	return graph.Graph{
		Nodes: graph.Nodes{{Key: "on"}, {Key: "write"}},
		Edges: graph.Edges{graphEdge("on", "write", ir.DefaultInputParam)},
		Inputs: map[string]msgpack.EncodedJSON{
			"on": graphInputs("on", from), "write": graphInputs("write", to),
		},
	}
}

// graphCompare is a graph that waits until a >= b. It has no text form, since two live
// channels feed one node.
func graphCompare(a, b channelv1.Channel) graph.Graph {
	return graph.Graph{
		Nodes: graph.Nodes{{Key: "a"}, {Key: "b"}, {Key: "ge"}, {Key: "hold"}},
		Edges: graph.Edges{
			graphEdge("a", "ge", ir.LHSInputParam),
			graphEdge("b", "ge", ir.RHSInputParam),
			graphEdge("ge", "hold", ir.DefaultInputParam),
		},
		Inputs: map[string]msgpack.EncodedJSON{
			"a": graphInputs("on", a), "b": graphInputs("on", b),
			"ge": {"type": "ge"}, "hold": {"type": "stable_for", "duration": 0.0},
		},
	}
}

// storedGraph is a graph Arc of v0.62 and its task, which have one key and start on
// their own.
type storedGraph struct {
	name  string
	key   uuid.UUID
	graph graph.Graph
}

// storeGraphs stores a graph Arc of v0.62 for each of graphs in n.
func storeGraphs(ctx context.Context, n testutil.Node, graphs ...*storedGraph) {
	GinkgoHelper()
	// The step takes the keys that n issued after its first open for unissued.
	markApplied(ctx, n.DB, "Composition", "v63_clear_unissued_channel_links")
	Expect(MustSucceed(arctask.OpenService(ctx, arctask.ServiceConfig{DB: n.DB})).
		Close()).To(Succeed())
	markTaskChain(ctx, n.DB, "v62_task_drop_snapshot")
	for _, g := range graphs {
		g.key = storeNamedArcV062(
			ctx, n, g.name, arcv4.Source{Variant: arcv4.GraphSource{Graph: g.graph}},
		)
		cfg := arctask.Config{ArcKey: g.key}
		cfg.Key, cfg.AutoStart = g.key, true
		Expect(gorp.WrapWriter[uuid.UUID, *arctask.Config](n.DB).Set(ctx, &cfg)).
			To(Succeed())
		Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](n.DB).Set(ctx, &taskv4.Task{
			Key: g.key, Name: g.name, Type: arctask.Type,
		})).To(Succeed())
	}
}

// expectGoesOn checks that the task of g starts on its own as before, and that the
// statuses with the name of g match told.
func expectGoesOn(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	g storedGraph,
	told gomegatypes.GomegaMatcher,
) {
	GinkgoHelper()
	var cfg arctask.Config
	Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *arctask.Config]().
		Where(gorp.MatchKeys[uuid.UUID, *arctask.Config](g.key)), &cfg).
		Exec(ctx, n.DB)).To(Succeed())
	Expect(cfg.ArcKey).To(Equal(g.key))
	Expect(cfg.AutoStart).To(BeTrue(), g.name)
	var all []status.Status[any]
	Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, n.DB)).To(Succeed())
	Expect(lo.Filter(all, func(s status.Status[any], _ int) bool {
		return s.Name == g.name
	})).To(told, g.name)
}

// graphSource returns the source of the stored Arc of g.
func graphSource(
	ctx context.Context,
	n testutil.Node,
	g storedGraph,
) svcarc.Source {
	GinkgoHelper()
	var a svcarc.Arc
	Expect(gorp.BindValue(gorp.NewRetrieve[svcarc.Key, *svcarc.Arc]().
		Where(gorp.MatchKeys[svcarc.Key, *svcarc.Arc](g.key)), &a).
		Exec(ctx, n.DB)).To(Succeed())
	Expect(a.Base().Name).To(Equal(g.name))
	return a.Base().Source
}

// expectText checks that g is the text want now, and goes on.
func expectText(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	g storedGraph,
	want string,
) {
	GinkgoHelper()
	src, ok := graphSource(ctx, n, g).Variant.(svcarc.TextSource)
	Expect(ok).To(BeTrue(), "%s is no text", g.name)
	Expect(strings.TrimSpace(src.Text.Materialize().Raw)).To(Equal(want))
	Expect(l.Arc.CompileProgram(ctx, g.key)).Error().To(Succeed())
	expectGoesOn(ctx, n, l, g, BeEmpty())
}

// expectGraph checks that g still is the graph want, and goes on.
func expectGraph(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	g storedGraph,
	want graph.Graph,
) {
	GinkgoHelper()
	src, ok := graphSource(ctx, n, g).Variant.(svcarc.GraphSource)
	Expect(ok).To(BeTrue(), "%s is no graph", g.name)
	Expect(src.Graph.Nodes).To(Equal(want.Nodes))
	Expect(src.Graph.Edges).To(Equal(want.Edges))
	Expect(src.Graph.Inputs).To(Equal(want.Inputs))
	Expect(src.Graph.Functions).To(HaveLen(len(want.Functions)))
	expectGoesOn(ctx, n, l, g, HaveExactElements(SatisfyAll(
		HaveField("Variant", status.VariantWarning),
		HaveField("Message", "Kept as a graph"),
	)))
}

var _ = Describe("Check: damage around the upgrade of graph Arcs", func() {
	Describe("a store on a disk", func() {
		const from, to, dir = "0.62.1", "0.63.0", "data"
		var (
			disk *fault.FS
			// valve has a text form. alarm has none, and neither has level, which sets
			// the level of the time channel of ai_0.
			valve, alarm, level storedGraph
			ai0                 channelv1.Channel
		)
		// core is a start of a Core.
		type core struct {
			testutil.Node
			layer *service.Layer
			stop  func()
		}
		// startNode starts the layers of a Core of version under its services.
		startNode := func(
			ctx context.Context,
			disk *fault.FS,
			version string,
			cfgs ...storage.LayerConfig,
		) (core, error) {
			GinkgoHelper()
			life := context.WithoutCancel(ctx)
			clocks := MustSucceed(
				distchannel.NewClockLease(distchannel.ClockLeaseConfig{
					ErrorHandler: func(err error) { panic(err) },
				}),
			)
			st, err := storage.OpenLayer(life, append([]storage.LayerConfig{{
				Dirname:     dir,
				Version:     version,
				KVFS:        pebblefs.New(disk),
				TSFS:        disk,
				LogFileSize: storagetestutil.LogFileSize,
				ClockKeys: func(
					ctx context.Context,
					n int,
				) ([]cesium.ChannelKey, error) {
					keys, err := clocks.Take(ctx, n)
					return keys.Uint32(), err
				},
			}}, cfgs...)...)
			if err != nil {
				return core{}, err
			}
			stopStorage := StartRun(st.Run)
			n := testutil.OpenNode(life, distribution.LayerConfig{Storage: st})
			clocks.Bind(n.Channel)
			return core{Node: n, stop: func() {
				GinkgoHelper()
				Expect(n.Close()).To(Succeed())
				stopStorage()
				Expect(st.Close(life)).To(Succeed())
			}}, nil
		}
		nothing := func() {}
		backups := func(disk *fault.FS) *storage.Backups {
			GinkgoHelper()
			return MustSucceed(storage.NewBackups(storage.BackupsConfig{
				Dirname: dir, FS: disk, KVFS: pebblefs.New(disk),
			}))
		}
		// records returns each pair of the key-value store. No Core has it open.
		records := func() map[string]string {
			GinkgoHelper()
			db := MustSucceed(pebble.Open(path.Join(dir, "kv"), &pebble.Options{
				FS: pebblefs.New(disk), Logger: pebblekv.NewNoopLogger(),
			}))
			defer func() { Expect(db.Close()).To(Succeed()) }()
			it := MustSucceed(db.NewIter(nil))
			defer func() { Expect(it.Close()).To(Succeed()) }()
			out := make(map[string]string)
			for ok := it.First(); ok; ok = it.Next() {
				out[string(it.Key())] = string(it.Value())
			}
			Expect(it.Error()).To(Succeed())
			return out
		}
		// expectUpgraded checks the three Arcs after the upgrade.
		expectUpgraded := func(ctx context.Context, c core) {
			GinkgoHelper()
			expectText(ctx, c.Node, c.layer, valve, "trig -> valve")
			expectGraph(ctx, c.Node, c.layer, alarm, alarm.graph)
			Expect(c.layer.Arc.CompileProgram(ctx, alarm.key)).Error().To(Succeed())
			// The index is gone, so the level is that of its data.
			want := level.graph
			want.Inputs = map[string]msgpack.EncodedJSON{
				"on": level.graph.Inputs["on"], "write": level.graph.Inputs["write"],
				"flag": level.graph.Inputs["flag"],
				"level": {
					"type": "set_authority", "value": 100.0,
					"channel": float64(ai0.Key()),
				},
			}
			expectGraph(ctx, c.Node, c.layer, level, want)
			Expect(c.layer.Arc.CompileProgram(ctx, level.key)).Error().To(Succeed())
		}
		// upgrade starts a whole Core of the new version on disk, calls opened before
		// it
		// commits the update, checks the Arcs, and stops the Core. It returns the error
		// of a start that storage refuses.
		upgrade := func(
			ctx context.Context,
			disk *fault.FS,
			opened func(),
			cfgs ...storage.LayerConfig,
		) error {
			GinkgoHelper()
			c, err := startNode(ctx, disk, to, cfgs...)
			if err != nil {
				return err
			}
			defer c.stop()
			c.layer = MustSucceed(layer.Open(ctx, c.Node))
			defer func() { Expect(c.layer.Close(ctx)).To(Succeed()) }()
			opened()
			if u := c.Storage.Update; u != nil {
				Expect(u.Commit()).To(Succeed())
			}
			expectUpgraded(ctx, c)
			return nil
		}

		BeforeEach(func(ctx SpecContext) {
			disk = MustSucceed(fault.New(fault.Config{}))
			c := MustSucceed(startNode(ctx, disk, from))
			if u := c.Storage.Update; u != nil {
				Expect(u.Commit()).To(Succeed())
			}
			free := storeV062(
				ctx,
				c.Node,
				[]string{"trig", "other", "valve", "flag"},
				func(cs []channelv1.Channel) { cs[3].DataType = telem.Uint8T },
			)
			clockKey, dataKey := hostKeyV062(c.Node, 1), hostKeyV062(c.Node, 2)
			daqTime := channelv1.Channel{
				Name: "daq_time", Leaseholder: clockKey.Lease(),
				LocalKey: clockKey.LocalKey(), LocalIndex: clockKey.LocalKey(),
				DataType: telem.TimestampT, IsIndex: true,
			}
			ai0 = channelv1.Channel{
				Name: "ai_0", Leaseholder: dataKey.Lease(),
				LocalKey: dataKey.LocalKey(), LocalIndex: clockKey.LocalKey(),
				DataType: telem.Float32T,
			}
			Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](c.DB).
				Set(ctx, &daqTime, &ai0)).To(Succeed())
			valve = storedGraph{name: "Valve", graph: graphWrite(free[0], free[2])}
			alarm = storedGraph{
				name: "Alarm", graph: graphCompare(free[0], free[1]),
			}
			level = storedGraph{name: "Level", graph: graphWrite(free[0], ai0)}
			level.graph.Nodes = append(
				level.graph.Nodes, graph.Node{Key: "flag"}, graph.Node{Key: "level"},
			)
			level.graph.Edges = append(
				level.graph.Edges, graphEdge("flag", "level", ir.DefaultOutputParam),
			)
			level.graph.Inputs["flag"] = graphInputs("on", free[3])
			level.graph.Inputs["level"] = graphInputs("set_authority", daqTime)
			level.graph.Inputs["level"]["value"] = 100.0
			storeGraphs(ctx, c.Node, &valve, &alarm, &level)
			// A v0.62 Core stores no identity of its time-series files, and only files
			// of the old layout.
			Expect(c.Storage.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
			c.stop()
			ts := MustSucceed(disk.Sub(path.Join(dir, "cesium")))
			for _, info := range MustSucceed(ts.List("")) {
				Expect(ts.Remove(info.Name())).To(Succeed())
			}
			oldKey := func(ch channelv1.Channel, data []byte) oldlayout.Key {
				return oldlayout.Key{
					Channel: oldlayout.Channel{
						Name: ch.Name, DataType: ch.DataType, IsIndex: ch.IsIndex,
						Key: uint32(ch.Key()), Index: uint32(daqTime.Key()), Version: 3,
					},
					Counter: 1,
					Files:   map[uint16][]byte{1: data},
					Pointers: []oldlayout.Pointer{{
						TimeRange: telem.SecondTS.Range(3*telem.SecondTS + 1),
						File:      1,
						Size:      uint32(len(data)),
					}},
				}
			}
			Expect(oldlayout.Write(
				ts,
				oldKey(daqTime, telem.NewSeriesSecondsTSV(1, 2, 3).Data),
				oldKey(ai0, telem.NewSeriesV[float32](10, 20, 30).Data),
			)).To(Succeed())
			disk.Writeback()
		})

		DescribeTable("Should upgrade each graph after a stop near its step",
			func(ctx SpecContext, backup bool) {
				// The steps commit together, and the record of the applied ones holds
				// this key.
				step := []byte("v63_retire_indexes")
				type image struct {
					name string
					disk *fault.FS
				}
				var (
					mu     sync.Mutex
					before []image
					after  []image
					ended  bool
				)
				// landed reports whether the key-value store wrote the steps.
				landed := func() bool {
					GinkgoHelper()
					kv := path.Join(dir, "kv")
					return lo.SomeBy(
						MustSucceed(disk.List(kv)),
						func(i os.FileInfo) bool {
							if !strings.HasSuffix(i.Name(), ".log") {
								return false
							}
							f, err := disk.Open(path.Join(kv, i.Name()), os.O_RDONLY)
							// The store removes old logs in the background.
							if errors.Is(err, os.ErrNotExist) {
								return false
							}
							Expect(err).ToNot(HaveOccurred())
							defer func() { Expect(f.Close()).To(Succeed()) }()
							b := make([]byte, MustSucceed(f.Stat()).Size())
							if len(b) > 0 {
								MustSucceed(f.ReadAt(b, 0))
							}
							return bytes.Contains(b, step)
						},
					)
				}
				crash := func(name string, kept float64) image {
					GinkgoHelper()
					return image{name: name, disk: MustSucceed(
						disk.Crash(fault.CrashConfig{
							DataSurvivalRate: kept, EntrySurvivalRate: 1,
						}),
					)}
				}
				// A stop of the process keeps each write, and a power loss only the
				// synced ones.
				stops := func(name string) []image {
					GinkgoHelper()
					return []image{
						crash("a killed Core "+name, 1), crash("a power loss "+name, 0),
					}
				}
				watch := errorfs.InjectorFunc(func(op errorfs.Op) error {
					defer GinkgoRecover()
					if op.Kind.ReadOrWrite() != errorfs.OpIsWrite {
						return nil
					}
					mu.Lock()
					defer mu.Unlock()
					if ended || len(after) >= 8 {
						return nil
					}
					if len(after) > 0 || landed() {
						after = append(after, stops("after the step")...)
						return nil
					}
					before = stops("before the step")
					return nil
				})
				cfg := storage.LayerConfig{UpdateBackupDisabled: new(!backup)}
				Expect(upgrade(
					ctx, disk,
					func() {
						mu.Lock()
						defer mu.Unlock()
						ended = true
						after = append(after, stops("before the end of the update")...)
					},
					cfg,
					storage.LayerConfig{
						KVFS: errorfs.Wrap(pebblefs.New(disk), watch),
					},
				)).To(Succeed())
				Expect(before).To(HaveLen(2))
				Expect(len(after)).To(BeNumerically(">=", 4))

				var refused int
				for _, i := range append(before, after...) {
					By(i.name)
					err := upgrade(ctx, i.disk, nothing, cfg)
					if errors.Is(err, storage.ErrRefused) {
						refused++
						Expect(MustSucceed(backups(i.disk).Retry())).To(Equal(to))
						err = upgrade(ctx, i.disk, nothing, cfg)
					}
					Expect(err).ToNot(HaveOccurred())
					Expect(upgrade(ctx, i.disk, nothing, cfg)).To(Succeed())
				}
				// Storage refuses data of an update that a stop cut off until a retry,
				// which puts the backup back.
				want := 0
				if backup {
					want = len(before) + len(after)
				}
				Expect(refused).To(Equal(want))
			},
			Entry("with the backup of the update", SpecTimeout(2*time.Minute), true),
			Entry("with that backup turned off", SpecTimeout(2*time.Minute), false),
		)

		It("Should give v0.62 its graphs back with an undo", func(ctx SpecContext) {
			old := records()
			for range 2 {
				Expect(upgrade(ctx, disk, nothing)).To(Succeed())
			}
			Expect(records()).ToNot(Equal(old))
			Expect(MustSucceed(backups(disk).Undo()).Backup.Version).To(Equal(from))
			Expect(records()).To(Equal(old))
			Expect(upgrade(ctx, disk, nothing)).To(Succeed())
		}, SpecTimeout(time.Minute))
	})

	Describe("a graph that is broken", func() {
		// channels of the store: trig and other are read, valve and out are written,
		// and gone was deleted.
		type channels struct{ trig, other, valve, out, gone channelv1.Channel }
		// with returns a graph from trig to out that edit changed.
		with := func(
			edit func(g *graph.Graph, c channels),
		) func(channels) graph.Graph {
			return func(c channels) graph.Graph {
				g := graphWrite(c.trig, c.out)
				edit(&g, c)
				return g
			}
		}
		value := func(v any) func(channels) graph.Graph {
			return with(func(g *graph.Graph, _ channels) {
				g.Inputs["on"]["channel"] = v
			})
		}
		// upgrade starts a store that holds the graph of makeGraph between two good
		// ones
		// twice. After each start, it calls check with the Arc of the graph and checks
		// that the good ones are text.
		upgrade := func(
			ctx context.Context,
			makeGraph func(channels) graph.Graph,
			check func(testutil.Node, *service.Layer, storedGraph),
		) {
			GinkgoHelper()
			n := testutil.NewNode(ctx)
			cs := storeV062(
				ctx, n, []string{"trig", "other", "valve", "out", "gone"},
				func([]channelv1.Channel) {},
			)
			c := channels{
				trig: cs[0], other: cs[1], valve: cs[2], out: cs[3], gone: cs[4],
			}
			Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
				Delete(ctx, c.gone.Key())).To(Succeed())
			odd := storedGraph{name: "Odd", graph: makeGraph(c)}
			valve := storedGraph{name: "Valve", graph: graphWrite(c.trig, c.valve)}
			last := storedGraph{name: "Last", graph: graphWrite(c.other, c.valve)}
			storeGraphs(ctx, n, &valve, &odd, &last)
			start := func() {
				GinkgoHelper()
				l := MustSucceed(layer.Open(ctx, n))
				defer func() { Expect(l.Close(ctx)).To(Succeed()) }()
				check(n, l, odd)
				expectText(ctx, n, l, valve, "trig -> valve")
				expectText(ctx, n, l, last, "other -> valve")
			}
			start()
			By("a second start")
			start()
		}
		alone := func(
			typ string,
			ch func(channels) channelv1.Channel,
		) func(channels) graph.Graph {
			return with(func(g *graph.Graph, c channels) {
				g.Nodes = append(g.Nodes, graph.Node{Key: "alone"})
				g.Inputs["alone"] = graphInputs(typ, ch(c))
			})
		}

		// v0.62 starts this Arc, and the node does nothing.
		It(
			"Should become text without a node with no edges that reads a deleted channel",
			func(ctx SpecContext) {
				upgrade(
					ctx,
					alone("on", func(c channels) channelv1.Channel { return c.gone }),
					func(n testutil.Node, l *service.Layer, g storedGraph) {
						GinkgoHelper()
						expectText(ctx, n, l, g, "trig -> out")
					},
				)
			},
		)

		// Each person who reads statuses reads the warning.
		It("Should name no channel in its warning that its function does not name",
			func(ctx SpecContext) {
				upgrade(
					ctx,
					with(func(g *graph.Graph, _ channels) {
						g.Functions = ir.Functions{{
							Key: "f",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
							Body: ir.Body{Raw: "{\n\treturn valv\n}"},
						}}
					}),
					func(n testutil.Node, l *service.Layer, g storedGraph) {
						GinkgoHelper()
						expectGoesOn(ctx, n, l, g, HaveExactElements(SatisfyAll(
							HaveField("Message", "Kept as a graph"),
							HaveField("Description", SatisfyAll(
								ContainSubstring("valv"),
								Not(ContainSubstring("valve")),
							)),
						)))
					},
				)
			})

		DescribeTable("Should stay as it is, beside one that becomes text",
			func(ctx SpecContext, makeGraph func(channels) graph.Graph) {
				upgrade(
					ctx,
					makeGraph,
					func(n testutil.Node, l *service.Layer, g storedGraph) {
						GinkgoHelper()
						expectGraph(ctx, n, l, g, g.graph)
					},
				)
			},
			Entry("when it reads a deleted channel", func(c channels) graph.Graph {
				return graphWrite(c.gone, c.out)
			}),
			Entry("when it writes a deleted channel", func(c channels) graph.Graph {
				return graphWrite(c.trig, c.gone)
			}),
			Entry("when a node with no edges writes a channel", alone(
				"write", func(c channels) channelv1.Channel { return c.valve },
			)),
			Entry("when a node has no channel", value(0.0)),
			Entry("when a channel is a name", value("trig")),
			Entry("when a channel is no key", value(-1.5)),
			Entry("when a channel is too large", value(1e30)),
			Entry("when a node has no inputs", with(func(g *graph.Graph, _ channels) {
				delete(g.Inputs, "on")
			})),
			Entry("when a node has an unknown type", with(
				func(g *graph.Graph, _ channels) { g.Inputs["on"]["type"] = "lost" },
			)),
			Entry("when an edge has no node", with(func(g *graph.Graph, _ channels) {
				g.Edges = append(g.Edges, graphEdge("on", "lost", ir.DefaultInputParam))
			})),
		)
	})
})

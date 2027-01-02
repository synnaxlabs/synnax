// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:ignore deesc perchan sauthority

package task_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	arctypes "github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	svcarc "github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/program"
	"github.com/synnaxlabs/synnax/pkg/service/arc/ranges"
	arcstatus "github.com/synnaxlabs/synnax/pkg/service/arc/status"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/validate"
	"github.com/tetratelabs/wazero/experimental"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// testRack is the rack that each task in these specs runs on.
const testRack rack.Key = 1

// graphNodeSpec describes a graph node along with its function type and configuration
// parameter values, which live in the graph's Inputs map keyed by node key.
type graphNodeSpec struct {
	key string
	typ string
	cfg map[string]any
}

// buildGraphNodes converts node specs into the graph's Nodes slice and Inputs map,
// storing each node's function type under the "type" key in its config entry.
func buildGraphNodes(
	specs ...graphNodeSpec,
) (graph.Nodes, map[string]msgpack.EncodedJSON) {
	nodes := make(graph.Nodes, len(specs))
	configs := make(map[string]msgpack.EncodedJSON, len(specs))
	for i, s := range specs {
		nodes[i] = graph.Node{Key: s.key}
		cfg := msgpack.EncodedJSON{"type": s.typ}
		maps.Copy(cfg, s.cfg)
		configs[s.key] = cfg
	}
	return nodes, configs
}

func moduleNotFoundGetter(
	context.Context,
	uuid.UUID,
	rack.Key,
) (svcarc.AutomationArc, error) {
	return svcarc.AutomationArc{}, query.ErrNotFound
}

var errCommit = errors.New("commit failed")

var (
	db         *gorp.DB
	statusSvc  *status.Service
	channelSvc *channel.Service
	calcSvc    *calculation.Service
	framerSvc  *framer.Service
	rangerSvc  *ranger.Service
	taskSvc    *task.Service
	// storageTS stores the samples of the channels in faultyFS, so a spec can drop
	// a channel from storage alone or fail its writes.
	storageTS *cesium.DB
	faultyFS  *fstestutil.FaultyFS
	// hookedKV stores every key of db, so a spec can fail the commit of one key.
	hookedKV *hookkv.DB
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	faultyFS = fstestutil.WrapFaultyFS(xfs.NewMem())
	// Each clock key that storage picks counts down from the last channel key of the
	// node, so it names no channel.
	var clockKeys atomic.Uint32
	storageTS = DeferCloseContext(MustSucceed(cesium.Open(
		ctx,
		"",
		cesium.WithFS(faultyFS),
		cesium.WithClockKeys(
			func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
				keys := make([]cesium.ChannelKey, n)
				for i := range keys {
					keys[i] = 1<<20 | (1<<20 - clockKeys.Add(1))
				}
				return keys, nil
			},
		),
	)))
	StartRun(storageTS.Run)
	hookedKV = DeferClose(hookkv.New())
	hookedDB := gorp.Wrap(hookedKV)
	StartRun(hookedDB.Run)
	node := testutil.NewNode(ctx, distribution.LayerConfig{
		Storage: &storage.Layer{
			KV:   hookedKV,
			TS:   storageTS,
			Gorp: hookedDB,
		},
	})
	db = node.DB
	groupSvc := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		NameRules: channeltestutil.NameRules(),
		DB:        node.DB,
	}))
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: node.DB,
	}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: node.DB,
	}))
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	}))
	calcSvc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      node.DB,
		Channel: channelSvc,
	}))
	channelGraph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          node.DB,
		Calculation: calcSvc,
		Channel:     channelSvc,
		Status:      statusSvc,
		Group:       groupSvc,
	}))
	StartRun(channelGraph.Run)
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           node.DB,
		Framer:       node.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: channelGraph,
	}))
	StartRun(framerSvc.Run)
	rangerSvc = MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
		DB:    node.DB,
		Group: groupSvc,
	}))
	roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{
		DB: node.DB,
	}))
	rackSvc := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         node.DB,
		HostKey:    node.Identity.HostKey,
		Status:     statusSvc,
		DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		// No Driver reports for the rack, so a check would overwrite task statuses.
		HealthCheckInterval: telem.Hour,
	}))
	arcTaskSvc := MustOpen(arctask.OpenService(ctx, arctask.ServiceConfig{
		DB: node.DB,
	}))
	taskSvc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
		DB:      node.DB,
		Rack:    rackSvc,
		Status:  statusSvc,
		Channel: channelSvc,
		ImEx:    imex.NewService(),
		Configs: MustSucceed(taskconfig.NewRegistry(arcTaskSvc.Stores()...)),
	}))
})

var _ = Describe("Task", func() {
	oneStatusRow := func(ctx context.Context, name string) func(Gomega) {
		return func(g Gomega) {
			GinkgoHelper()
			var rows []status.Status[struct{}]
			g.Expect(statusSvc.NewRetrieve[struct{}]().
				Where(status.Match(func(_ gorp.Context, _ status.Retrieve[struct{}], s *status.Status[struct{}]) (bool, error) {
					return s.Name == name, nil
				})).
				Entries(&rows).Exec(ctx, db)).To(Succeed())
			g.Expect(rows).To(HaveLen(1))
		}
	}

	// expectOneRowAfterFalsy waits for one status row named name, writes falsy samples
	// to the data channel, closes w, and checks the row count stays at one.
	expectOneRowAfterFalsy := func(
		ctx context.Context,
		w *framer.Writer,
		name string,
		data channel.Key,
	) {
		GinkgoHelper()
		oneRow := oneStatusRow(ctx, name)
		Eventually(oneRow).Should(Succeed())
		for range 3 {
			Expect(
				w.Write(frame.NewUnary(data, telem.NewSeriesV(false))),
			).To(BeTrue())
			time.Sleep(20 * time.Millisecond)
		}
		Expect(w.Close()).To(Succeed())
		Consistently(oneRow).Should(Succeed())
	}

	// createTask stores t so that it can own a status. It skips task.Writer, which
	// writes a status of its own, so a spec sees only the statuses the factory writes.
	createTask := func(ctx context.Context, t task.Task) {
		GinkgoHelper()
		Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
			To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskSvc.NewWriter(tx).Delete(ctx, t.Key, true)
			})).To(Succeed())
		})
	}

	newFactoryWith := func(
		getModule func(context.Context, uuid.UUID, rack.Key) (svcarc.AutomationArc, error),
		cfgs ...arctask.FactoryConfig,
	) driver.Factory {
		GinkgoHelper()
		return MustSucceed(arctask.NewFactory(append([]arctask.FactoryConfig{{
			DB:         db,
			Channel:    channelSvc,
			Framer:     framerSvc,
			Status:     statusSvc,
			GetProgram: getModule,
			Ranger:     rangerSvc,
		}}, cfgs...)...))
	}

	newGraphFactory := func(g graph.Graph) driver.Factory {
		GinkgoHelper()
		return newFactoryWith(
			func(
				ctx context.Context,
				key uuid.UUID,
				_ rack.Key,
			) (svcarc.AutomationArc, error) {
				symbols := resolver.New(channelSvc, db, nil)
				root := symbol.NewRoot(
					symbols,
					slices.Concat(stl.NewSymbols(), arcstatus.NewSymbols()),
				)
				module, err := arc.CompileGraph(ctx, g, root)
				if err != nil {
					return svcarc.AutomationArc{}, err
				}
				return svcarc.AutomationArc{
					Key:     key,
					Name:    "test-arc",
					Source:  svcarc.Source{Variant: svcarc.GraphSource{Graph: g}},
					Program: &module,
				}, nil
			},
		)
	}

	newTextFactory := func(
		ctx context.Context,
		prof arc.Text,
		cfgs ...arctask.FactoryConfig,
	) driver.Factory {
		GinkgoHelper()
		return newFactoryWith(
			func(
				_ context.Context,
				_ uuid.UUID,
				_ rack.Key,
			) (svcarc.AutomationArc, error) {
				symbols := resolver.New(channelSvc, db, nil)
				root := symbol.NewRoot(symbols, slices.Concat(
					stl.NewSymbols(),
					arcstatus.NewSymbols(),
					program.NewSymbols(),
					ranges.NewSymbols(),
				))
				module, err := arc.CompileText(ctx, prof, root)
				if err != nil {
					return svcarc.AutomationArc{}, err
				}
				return svcarc.AutomationArc{
					Key:     uuid.New(),
					Name:    "test-arc",
					Source:  svcarc.Source{Variant: svcarc.TextSource{Text: prof}},
					Program: &module,
				}, nil
			},
			cfgs...,
		)
	}

	configToMap := func(cfg arctask.Config) map[string]any {
		GinkgoHelper()
		cfg = defaults.Fill(cfg)
		cfgJSON := MustSucceed(json.Marshal(cfg))
		var cfgMap map[string]any
		Expect(json.Unmarshal(cfgJSON, &cfgMap)).To(Succeed())
		return cfgMap
	}

	// startWith stores a task named name, starts it with factory, and stops it on
	// cleanup.
	startWith := func(
		ctx context.Context,
		factory driver.Factory,
		name string,
	) task.Task {
		GinkgoHelper()
		svcTask := task.Task{
			Key:    uuid.New(),
			Name:   name,
			Type:   arctask.Type,
			Rack:   new(testRack),
			Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
		}
		createTask(ctx, svcTask)
		t := MustSucceed(factory.ConfigureTask(ctx, svcTask, "cmd-1"))
		Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
		return svcTask
	}

	// startText stores a task named name, runs prog in it, and stops it on cleanup.
	startText := func(ctx context.Context, prog arc.Text, name string) task.Task {
		GinkgoHelper()
		return startWith(ctx, newTextFactory(ctx, prog), name)
	}

	newTask := func(ctx context.Context, factory driver.Factory) driver.Task {
		GinkgoHelper()
		svcTask := task.Task{
			Key:    uuid.New(),
			Name:   "test-task",
			Type:   arctask.Type,
			Rack:   new(testRack),
			Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
		}
		createTask(ctx, svcTask)
		return MustSucceed(factory.ConfigureTask(ctx, svcTask, "cmd-1"))
	}

	simpleGraph := func(chKey channel.Key) graph.Graph {
		nodes, configs := buildGraphNodes(
			graphNodeSpec{key: "on", typ: "on", cfg: map[string]any{"channel": chKey}},
		)
		return graph.Graph{Nodes: nodes, Inputs: configs}
	}

	createVirtualCh := func(ctx context.Context, prefix string, dataType telem.DataType) *channel.Channel {
		GinkgoHelper()
		ch := &channel.Channel{
			Name:     prefix + "_" + uuid.New().String()[:8],
			Virtual:  true,
			DataType: dataType,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, ch)
		})).To(Succeed())
		return ch
	}

	openTestStreamer := func(ctx context.Context, keys channel.Keys, bufferSize int) (
		responses <-chan framer.StreamerResponse,
		stop func(),
	) {
		GinkgoHelper()
		streamer := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
			Keys:        keys,
			SendOpenAck: true,
		}))
		requests, res := confluencetestutil.Attach(streamer, bufferSize)
		sCtx, cancel := signal.Isolated()
		closer := signal.NewHardShutdown(sCtx, cancel)
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		Eventually(res.Outlet()).Should(Receive())
		return res.Outlet(), func() {
			requests.Close()
			confluence.Drain(res)
			Expect(closer.Close()).To(Succeed())
		}
	}

	createStored := func(ctx context.Context, prefix string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     prefix + "_" + uuid.New().String()[:8],
			DataType: telem.Uint8T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	// openTimed opens a writer whose frames hold the time of each stored channel of
	// cfg.Keys. Each channel has a time of its own when cfg sets no TimeGroups. It
	// returns the writer and the keys of a frame: each channel after the clock of its
	// time.
	openTimed := func(
		ctx context.Context,
		cfg framer.WriterConfig,
	) (w *framer.Writer, keys channel.Keys) {
		GinkgoHelper()
		cfg.ControlSubject = lo.CoalesceOrEmpty(cfg.ControlSubject, testSubject)
		if cfg.TimeGroups == nil {
			for _, key := range cfg.Keys {
				cfg.TimeGroups = append(cfg.TimeGroups, channel.Keys{key})
			}
		}
		w = MustSucceed(framerSvc.OpenWriter(ctx, cfg))
		for _, key := range cfg.Keys {
			clock := w.Clocks()[key]
			Expect(clock).ToNot(BeZero())
			keys = append(keys, clock, key)
		}
		return w, keys
	}

	// stampsOf returns the stamps of the samples of key in fr, from the time series of
	// their clock.
	stampsOf := func(fr framer.Frame, key channel.Key) (out []telem.TimeStamp) {
		GinkgoHelper()
		for _, s := range fr.Get(key).Series {
			bounds := s.AlignmentBounds()
			found := false
			for _, t := range fr.Get(channel.Key(s.Clock)).Series {
				if t.DataType != telem.TimestampT || t.Clock != s.Clock ||
					bounds.Lower < t.Alignment ||
					bounds.Upper > t.AlignmentBounds().Upper {
					continue
				}
				from := int(bounds.Lower - t.Alignment)
				out = append(
					out,
					t.Unmarshal[telem.TimeStamp]()[from:from+int(s.Len())]...,
				)
				found = true
				break
			}
			Expect(found).To(BeTrue(), "no time for a series of %d", key)
		}
		return out
	}

	readStored := func(
		ctx context.Context,
		ch channel.Channel,
	) (values []uint8, stamps []telem.TimeStamp) {
		GinkgoHelper()
		iter := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   []channel.Key{ch.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(iter.Close()).To(Succeed()) }()
		if !iter.SeekFirst() {
			return nil, nil
		}
		for iter.Next(iterator.AutoSpan) {
			fr := iter.Value()
			for _, ser := range fr.Get(ch.Key()).Series {
				values = append(values, ser.Unmarshal[uint8]()...)
			}
			stamps = append(stamps, stampsOf(fr, ch.Key())...)
		}
		return values, stamps
	}

	bangBangProg := func(ch1, ch2, stopSignal, startSignal *channel.Channel) arc.Text {
		return arc.Text{
			Raw: fmt.Sprintf(`
				authority (%s 210 %s 210)

				func high_bang() {
					%s = 1
				}

				func low_bang() {
					%s = 1
				}

				sequence bb() {
					stage start {
						set_authority(value=220, channel=%s)
						set_authority(value=220, channel=%s)
						interval(period=50ms) -> high_bang()
						interval(period=50ms) -> low_bang()
						%s => stop
					}
					stage stop {
						0 -> %s
						0 -> %s
						wait(duration=100ms) => yield
					}
					stage yield {
						set_authority(value=0, channel=%s)
						set_authority(value=0, channel=%s)
						%s => start
					}
				}

				%s => bb()
			`,
				ch1.Name, ch2.Name,
				ch1.Name,
				ch2.Name,
				ch1.Name, ch2.Name,
				stopSignal.Name,
				ch1.Name, ch2.Name,
				ch1.Name, ch2.Name,
				startSignal.Name,
				startSignal.Name,
			),
		}
	}

	Describe("Factory.ConfigureTask", func() {
		It(
			"Should return ErrTaskNotHandled for non-Arc task types",
			func(ctx SpecContext) {
				factory := MustSucceed(arctask.NewFactory(arctask.FactoryConfig{
					DB:      db,
					Channel: channelSvc,
					Framer:  framerSvc,
					Status:  statusSvc,
					Ranger:  rangerSvc,
					GetProgram: func(context.Context, uuid.UUID, rack.Key) (svcarc.AutomationArc, error) {
						return svcarc.AutomationArc{}, nil
					},
				}))
				svcTask := task.Task{
					Key:    uuid.New(),
					Type:   "not-arc",
					Config: map[string]any{},
				}
				createTask(ctx, svcTask)
				Expect(factory.ConfigureTask(ctx, svcTask, "cmd-1")).Error().
					To(MatchError(driver.ErrTaskNotHandled))
			},
		)

		It("Should create Task for Arc type", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     "factory_test_ch",
				Virtual:  true,
				DataType: telem.Float32T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			t := newTask(ctx, newGraphFactory(simpleGraph(ch.Key())))
			Expect(t).ToNot(BeNil())
		})

		It("Should return error for invalid config", func(ctx SpecContext) {
			factory := MustSucceed(arctask.NewFactory(arctask.FactoryConfig{
				DB:      db,
				Channel: channelSvc,
				Framer:  framerSvc,
				Status:  statusSvc,
				GetProgram: func(context.Context, uuid.UUID, rack.Key) (svcarc.AutomationArc, error) {
					return svcarc.AutomationArc{}, nil
				},
				Ranger: rangerSvc,
			}))
			svcTask := task.Task{
				Key:    uuid.New(),
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: map[string]any{"arc_key": "not-a-valid-uuid"},
			}
			createTask(ctx, svcTask)
			Expect(factory.ConfigureTask(ctx, svcTask, "cmd-1")).Error().
				To(MatchError(ContainSubstring(`"/arc_key": invalid uuid`)))
		})

		It("Should return error when CompileProgram fails", func(ctx SpecContext) {
			factory := MustSucceed(arctask.NewFactory(arctask.FactoryConfig{
				DB:         db,
				Channel:    channelSvc,
				Framer:     framerSvc,
				Status:     statusSvc,
				GetProgram: moduleNotFoundGetter,
				Ranger:     rangerSvc,
			}))
			svcTask := task.Task{
				Key:    uuid.New(),
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			Expect(factory.ConfigureTask(ctx, svcTask, "cmd-1")).Error().
				To(MatchError(query.ErrNotFound))
		})

		It(
			"Should reject a zero-period interval program at configure",
			func(ctx SpecContext) {
				out := createVirtualCh(ctx, "zero_period", telem.Uint8T)
				factory := newTextFactory(ctx, arc.Text{Raw: fmt.Sprintf(
					"interval(period=0ms) -> %s\n", out.Name,
				)})
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-zero-period",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				Expect(factory.ConfigureTask(ctx, svcTask, "cmd-1")).Error().
					To(MatchError(ContainSubstring(
						"period must be positive, got 0s",
					)))
			},
		)

		It("Should set error status when config is invalid", func(ctx SpecContext) {
			factory := MustSucceed(arctask.NewFactory(arctask.FactoryConfig{
				DB:      db,
				Channel: channelSvc,
				Framer:  framerSvc,
				Status:  statusSvc,
				GetProgram: func(context.Context, uuid.UUID, rack.Key) (svcarc.AutomationArc, error) {
					return svcarc.AutomationArc{}, nil
				},
				Ranger: rangerSvc,
			}))
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-invalid-config",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: map[string]any{"arc_key": "not-a-valid-uuid"},
			}
			createTask(ctx, svcTask)
			Expect(factory.ConfigureTask(ctx, svcTask, "cmd-1")).Error().
				To(MatchError(ContainSubstring(`"/arc_key": invalid uuid`)))
			var stat task.Status
			Expect(statusSvc.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
				Entry(&stat).Exec(ctx, db)).To(Succeed())
			Expect(stat.Variant).To(BeEquivalentTo("error"))
			Expect(stat.Message).To(Equal("Failed to configure task"))
			Expect(stat.Description).To(ContainSubstring("invalid uuid"))
			Expect(stat.Details.Running).To(BeFalse())
		})

		It("Should set error status when GetProgram fails", func(ctx SpecContext) {
			factory := MustSucceed(arctask.NewFactory(arctask.FactoryConfig{
				DB:         db,
				Channel:    channelSvc,
				Framer:     framerSvc,
				Status:     statusSvc,
				GetProgram: moduleNotFoundGetter,
				Ranger:     rangerSvc,
			}))
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-module-not-found",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			Expect(factory.ConfigureTask(ctx, svcTask, "cmd-1")).Error().
				To(MatchError(query.ErrNotFound))
			var stat task.Status
			Expect(statusSvc.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
				Entry(&stat).Exec(ctx, db)).To(Succeed())
			Expect(stat.Variant).To(BeEquivalentTo("error"))
			Expect(stat.Message).To(Equal("Failed to configure task"))
			Expect(stat.Description).To(HavePrefix("Not found"))
			Expect(stat.Details.Running).To(BeFalse())
		})

		Describe("resolver.ErrLookupsChanged", func() {
			// changingGetter returns resolver.ErrLookupsChanged for the first changes
			// calls, and counts each call in calls.
			changingGetter := func(changes int, calls *int) arctask.GetProgramFunc {
				return func(
					_ context.Context,
					key uuid.UUID,
					_ rack.Key,
				) (svcarc.AutomationArc, error) {
					*calls++
					if *calls <= changes {
						return svcarc.AutomationArc{}, resolver.ErrLookupsChanged
					}
					return svcarc.AutomationArc{Key: key}, nil
				}
			}

			It("Should fail the configure when the fetch's lookups changed", func(
				ctx SpecContext,
			) {
				var calls int
				factory := newFactoryWith(changingGetter(math.MaxInt, &calls))
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-lookups-changed",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				Expect(factory.ConfigureTask(ctx, svcTask, "cmd-1")).Error().
					To(MatchError(resolver.ErrLookupsChanged))
				// The program fetch compiles again itself, so the configure asks once.
				Expect(calls).To(Equal(1))
			})
		})

		It(
			"Should write no status for a successful configure driven by a command",
			func(ctx SpecContext) {
				ch := &channel.Channel{
					Name:     "config_status_test_ch_" + uuid.New().String()[:8],
					Virtual:  true,
					DataType: telem.Float32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-config-success",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(
					newGraphFactory(simpleGraph(ch.Key())).
						ConfigureTask(ctx, svcTask, "cmd-1"),
				)
				Expect(t).ToNot(BeNil())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)

		It(
			"Should attribute a start acknowledgment to the command and name it",
			func(ctx SpecContext) {
				ch := &channel.Channel{
					Name:     "start_ack_test_ch_" + uuid.New().String()[:8],
					Virtual:  true,
					DataType: telem.Float32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-start-ack",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(
					newGraphFactory(simpleGraph(ch.Key())).
						ConfigureTask(ctx, svcTask, "cmd-1"),
				)
				Expect(t).ToNot(BeNil())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				Expect(t.Exec(ctx, task.Command{
					Task: svcTask.Key,
					Type: "start",
					Key:  "cmd-start",
				})).To(Succeed())
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Name).To(Equal(svcTask.Name))
				Expect(stat.Details.Cmd).To(Equal("cmd-start"))
				Expect(stat.Details.Running).To(BeTrue())
			},
		)

		It(
			"Should auto-start a task at boot when auto_start is true",
			func(ctx SpecContext) {
				ch := &channel.Channel{
					Name:     "auto_start_test_ch_" + uuid.New().String()[:8],
					Virtual:  true,
					DataType: telem.Float32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				svcTask := task.Task{
					Key:  uuid.New(),
					Name: "test-auto-start",
					Type: arctask.Type,
					Rack: new(testRack),
					Config: configToMap(arctask.Config{
						AutoStart: true,
						ArcKey:    uuid.New(),
					}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(newGraphFactory(
					simpleGraph(ch.Key()),
				).
					ConfigureTask(ctx, svcTask, driver.NoCommand))
				Expect(t).ToNot(BeNil())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](task.ResourceID(svcTask.Key))).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Variant).To(BeEquivalentTo("success"))
				Expect(stat.Message).To(Equal("Started task"))
				Expect(stat.Details.Running).To(BeTrue())
			},
		)

		It(
			"Should report an auto-start that fails at boot",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "auto_start_fail", telem.Float32T)
				svcTask := task.Task{
					Key:  uuid.New(),
					Name: "test-auto-start-fail",
					Type: arctask.Type,
					Rack: new(testRack),
					Config: configToMap(arctask.Config{
						AutoStart:   true,
						ArcKey:      uuid.New(),
						Performance: "unknown",
					}),
				}
				createTask(ctx, svcTask)
				Expect(newGraphFactory(simpleGraph(ch.Key())).
					ConfigureTask(ctx, svcTask, driver.NoCommand)).Error().
					To(MatchError(`unknown performance "unknown"`))
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Details.Running).To(BeFalse())
			},
		)

		It("Should fail a start when the WASM of the program does not load", func(
			ctx SpecContext,
		) {
			factory := newFactoryWith(func(
				_ context.Context,
				key uuid.UUID,
				_ rack.Key,
			) (svcarc.AutomationArc, error) {
				return svcarc.AutomationArc{
					Key:     key,
					Name:    "test-arc",
					Program: &arc.Program{WASM: []byte("not a module")},
				}, nil
			})
			svcTask := task.Task{
				Key:  uuid.New(),
				Name: "test-broken-wasm",
				Type: arctask.Type,
				Rack: new(testRack),
				Config: configToMap(arctask.Config{
					AutoStart: true,
					ArcKey:    uuid.New(),
				}),
			}
			createTask(ctx, svcTask)
			Expect(factory.ConfigureTask(ctx, svcTask, driver.NoCommand)).Error().
				To(MatchError(ContainSubstring("invalid magic number")))
		})

		It(
			"Should leave the start to the start command of a deploy",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "auto_start_cmd", telem.Float32T)
				svcTask := task.Task{
					Key:  uuid.New(),
					Name: "test-auto-start-cmd",
					Type: arctask.Type,
					Rack: new(testRack),
					Config: configToMap(arctask.Config{
						AutoStart: true,
						ArcKey:    uuid.New(),
					}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(newGraphFactory(simpleGraph(ch.Key())).
					ConfigureTask(ctx, svcTask, "cmd-1"))
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&task.Status{}).
					Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)

		It(
			"Should not write a terminal status when stopped silently",
			func(ctx SpecContext) {
				ch := &channel.Channel{
					Name:     "silent_stop_test_ch_" + uuid.New().String()[:8],
					Virtual:  true,
					DataType: telem.Float32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				svcTask := task.Task{
					Key:  uuid.New(),
					Name: "test-silent-stop",
					Type: arctask.Type,
					Rack: new(testRack),
					Config: configToMap(arctask.Config{
						AutoStart: true,
						ArcKey:    uuid.New(),
					}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(newGraphFactory(
					simpleGraph(ch.Key()),
				).
					ConfigureTask(ctx, svcTask, driver.NoCommand))
				Expect(t).ToNot(BeNil())
				Expect(t.Stop(ctx)).To(Succeed())
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](task.ResourceID(svcTask.Key))).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Message).To(Equal("Started task"))
				Expect(stat.Details.Running).To(BeTrue())
			},
		)

		It(
			"Should write an error status when config is invalid at boot",
			func(ctx SpecContext) {
				factory := MustSucceed(arctask.NewFactory(arctask.FactoryConfig{
					DB:      db,
					Channel: channelSvc,
					Framer:  framerSvc,
					Status:  statusSvc,
					GetProgram: func(context.Context, uuid.UUID, rack.Key) (svcarc.AutomationArc, error) {
						return svcarc.AutomationArc{}, nil
					},
					Ranger: rangerSvc,
				}))
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-boot-invalid-config",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: map[string]any{"arc_key": "not-a-valid-uuid"},
				}
				createTask(ctx, svcTask)
				Expect(factory.ConfigureTask(ctx, svcTask, driver.NoCommand)).Error().
					To(MatchError(ContainSubstring(`"/arc_key": invalid uuid`)))
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](task.ResourceID(svcTask.Key))).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Variant).To(BeEquivalentTo("error"))
				Expect(stat.Message).To(Equal("Failed to configure task"))
				Expect(stat.Details.Running).To(BeFalse())
			},
		)

		It(
			"Should write an error status when GetProgram fails at boot",
			func(ctx SpecContext) {
				factory := MustSucceed(arctask.NewFactory(arctask.FactoryConfig{
					DB:         db,
					Channel:    channelSvc,
					Framer:     framerSvc,
					Status:     statusSvc,
					GetProgram: moduleNotFoundGetter,
					Ranger:     rangerSvc,
				}))
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-boot-module-not-found",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				Expect(factory.ConfigureTask(ctx, svcTask, driver.NoCommand)).Error().
					To(MatchError(query.ErrNotFound))
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](task.ResourceID(svcTask.Key))).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Variant).To(BeEquivalentTo("error"))
				Expect(stat.Message).To(Equal("Failed to configure task"))
				Expect(stat.Details.Running).To(BeFalse())
			},
		)

		It(
			"Should write an error status when GetProgram fails at boot with auto-start",
			func(ctx SpecContext) {
				factory := MustSucceed(arctask.NewFactory(arctask.FactoryConfig{
					DB:         db,
					Channel:    channelSvc,
					Framer:     framerSvc,
					Status:     statusSvc,
					GetProgram: moduleNotFoundGetter,
					Ranger:     rangerSvc,
				}))
				svcTask := task.Task{
					Key:  uuid.New(),
					Name: "test-boot-auto-start-failure",
					Type: arctask.Type,
					Rack: new(testRack),
					Config: configToMap(arctask.Config{
						AutoStart: true,
						ArcKey:    uuid.New(),
					}),
				}
				createTask(ctx, svcTask)
				Expect(factory.ConfigureTask(ctx, svcTask, driver.NoCommand)).Error().
					To(MatchError(query.ErrNotFound))
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](task.ResourceID(svcTask.Key))).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Variant).To(BeEquivalentTo("error"))
				Expect(stat.Message).To(Equal("Failed to configure task"))
				Expect(stat.Description).To(HavePrefix("Not found"))
				Expect(stat.Details.Running).To(BeFalse())
			},
		)

		It(
			"Should not write a status when configured successfully at boot",
			func(ctx SpecContext) {
				ch := &channel.Channel{
					Name:     "boot_silent_test_ch_" + uuid.New().String()[:8],
					Virtual:  true,
					DataType: telem.Float32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-boot-silent-success",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(newGraphFactory(
					simpleGraph(ch.Key()),
				).
					ConfigureTask(ctx, svcTask, driver.NoCommand))
				Expect(t).ToNot(BeNil())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](task.ResourceID(svcTask.Key))).
					Entry(&stat).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)

		It("Should auto-start at boot when auto_start is true", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     "boot_auto_start_test_ch_" + uuid.New().String()[:8],
				Virtual:  true,
				DataType: telem.Float32T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			svcTask := task.Task{
				Key:  uuid.New(),
				Name: "test-boot-auto-start",
				Type: arctask.Type,
				Rack: new(testRack),
				Config: configToMap(arctask.Config{
					AutoStart: true,
					ArcKey:    uuid.New(),
				}),
			}
			createTask(ctx, svcTask)
			t := MustSucceed(newGraphFactory(
				simpleGraph(ch.Key()),
			).
				ConfigureTask(ctx, svcTask, driver.NoCommand))
			Expect(t).ToNot(BeNil())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
			var stat task.Status
			Expect(statusSvc.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
				Entry(&stat).Exec(ctx, db)).To(Succeed())
			Expect(stat.Variant).To(BeEquivalentTo("success"))
			Expect(stat.Message).To(Equal("Started task"))
			Expect(stat.Details.Running).To(BeTrue())
		})
	})

	Describe("FactoryConfig", func() {
		full := func() arctask.FactoryConfig {
			return arctask.FactoryConfig{
				DB:      db,
				Channel: channelSvc,
				Framer:  framerSvc,
				Status:  statusSvc,
				GetProgram: func(context.Context, uuid.UUID, rack.Key) (svcarc.AutomationArc, error) {
					return svcarc.AutomationArc{}, nil
				},
				Ranger:        rangerSvc,
				Now:           telem.Now,
				LoopBudget:    1000,
				BatchCapacity: 4096,
				StatusWindow:  telem.Second,
			}
		}

		Describe("Validate", func() {
			It("Should succeed when all required fields are set", func() {
				Expect(full().Validate()).To(Succeed())
			})

			DescribeTable(
				"Should fail when a required field is missing",
				func(unset func(*arctask.FactoryConfig), field string) {
					cfg := full()
					unset(&cfg)
					Expect(cfg.Validate()).To(MatchError(ContainSubstring(field)))
				},
				Entry(
					"db",
					func(c *arctask.FactoryConfig) { c.DB = nil },
					"db",
				),
				Entry(
					"channel",
					func(c *arctask.FactoryConfig) { c.Channel = nil },
					"channel",
				),
				Entry(
					"framer",
					func(c *arctask.FactoryConfig) { c.Framer = nil },
					"framer",
				),
				Entry(
					"status",
					func(c *arctask.FactoryConfig) { c.Status = nil },
					"status",
				),
				Entry(
					"get_program",
					func(c *arctask.FactoryConfig) { c.GetProgram = nil },
					"get_program",
				),
				Entry(
					"ranger",
					func(c *arctask.FactoryConfig) { c.Ranger = nil },
					"ranger",
				),
				Entry(
					"loop_budget",
					func(c *arctask.FactoryConfig) { c.LoopBudget = 0 },
					"loop_budget",
				),
				Entry(
					"status_window",
					func(c *arctask.FactoryConfig) { c.StatusWindow = 0 },
					"status_window",
				),
			)
		})

		Describe("Override", func() {
			It("Should prefer the other config's fields when set", func() {
				src := full()
				merged := arctask.FactoryConfig{}.Override(src)
				Expect(merged.Channel).To(BeIdenticalTo(src.Channel))
				Expect(merged.Framer).To(BeIdenticalTo(src.Framer))
				Expect(merged.Status).To(BeIdenticalTo(src.Status))
				Expect(merged.Ranger).To(BeIdenticalTo(src.Ranger))
				Expect(merged.GetProgram).ToNot(BeNil())
				Expect(merged.Now).ToNot(BeNil())
				Expect(merged.LoopBudget).To(Equal(src.LoopBudget))
				Expect(merged.BatchCapacity).To(Equal(src.BatchCapacity))
				Expect(merged.StatusWindow).To(Equal(src.StatusWindow))
			})

			It("Should preserve the receiver's fields when other's are nil", func() {
				src := full()
				merged := src.Override(arctask.FactoryConfig{})
				Expect(merged.Channel).To(BeIdenticalTo(src.Channel))
				Expect(merged.Framer).To(BeIdenticalTo(src.Framer))
				Expect(merged.Status).To(BeIdenticalTo(src.Status))
				Expect(merged.Ranger).To(BeIdenticalTo(src.Ranger))
			})
		})
	})

	Describe("Task Lifecycle", func() {
		var arcTask driver.Task

		BeforeEach(func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     "lifecycle_test_ch_" + uuid.New().String()[:8],
				Virtual:  true,
				DataType: telem.Float32T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			arcTask = newTask(ctx, newGraphFactory(simpleGraph(ch.Key())))
		})

		AfterEach(func(ctx SpecContext) {
			if arcTask != nil {
				Expect(arcTask.Stop(ctx)).To(Succeed())
			}
		})

		It("Should start task with start command", func(ctx SpecContext) {
			Expect(arcTask.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
		})

		It("Should be idempotent on start", func(ctx SpecContext) {
			Expect(arcTask.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			Expect(arcTask.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
		})

		It("Should stop task with stop command", func(ctx SpecContext) {
			Expect(arcTask.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			Expect(arcTask.Exec(ctx, task.Command{Type: "stop"})).To(Succeed())
		})

		It("Should be idempotent on stop", func(ctx SpecContext) {
			Expect(arcTask.Stop(ctx)).To(Succeed())
			Expect(arcTask.Stop(ctx)).To(Succeed())
		})

		It("Should finish a stop whose ctx ended before Run returns", func(
			ctx SpecContext,
		) {
			stopRun := StartRun(arcTask.Run)
			Expect(arcTask.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			errLimit := errors.New("out of time")
			stopCtx, cancel := context.WithCancelCause(ctx)
			cancel(errLimit)
			// The stop can end before StopIn looks at the ctx.
			Expect(arcTask.Stop(stopCtx)).To(Or(Succeed(), MatchError(errLimit)))
			stopRun()
		})

		It("Should close the WASM guest when a start panics", func(ctx SpecContext) {
			in := createVirtualCh(ctx, "panic_in", telem.Float32T)
			prog := arc.Text{Raw: fmt.Sprintf(`
				func double(v f32) f32 {
					return v * 2
				}
				%[1]s -> double(%[1]s)
			`, in.Name)}
			t := newTask(ctx, newFactoryWith(
				func(
					ctx context.Context,
					key uuid.UUID,
					_ rack.Key,
				) (svcarc.AutomationArc, error) {
					module, err := arc.CompileText(ctx, prog, symbol.NewRoot(
						resolver.New(channelSvc, db, nil),
						stl.NewSymbols(),
					))
					if err != nil {
						return svcarc.AutomationArc{}, err
					}
					// A channel type has no density, so the creation of the node
					// panics.
					for _, f := range module.Functions {
						if f.Key == "double" {
							f.Outputs[0].Type = arctypes.Chan(arctypes.F32())
						}
					}
					return svcarc.AutomationArc{
						Key:     key,
						Name:    "test-arc",
						Source:  svcarc.Source{Variant: svcarc.TextSource{Text: prog}},
						Program: &module,
					}, nil
				},
			))
			var closed atomic.Int32
			startCtx := experimental.WithCloseNotifier(
				ctx,
				experimental.CloseNotifyFunc(func(context.Context, uint32) {
					closed.Add(1)
				}),
			)
			Expect(func() {
				Expect(t.Exec(startCtx, task.Command{Type: "start"})).To(Succeed())
			}).To(Panic())
			Expect(closed.Load()).To(BeNumerically(">", 0))
			Expect(t.Stop(ctx)).To(Succeed())
		})

		It("Should support restart after stop", func(ctx SpecContext) {
			Expect(arcTask.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			Expect(arcTask.Exec(ctx, task.Command{Type: "stop"})).To(Succeed())
			Expect(arcTask.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
		})

		It("Should return error for unknown command type", func(ctx SpecContext) {
			Expect(arcTask.Exec(ctx, task.Command{Type: "unknown"})).
				Error().To(MatchError(ContainSubstring("unsupported command")))
		})
	})

	Describe("ConfigureTask Error Paths", func() {
		It(
			"Should return error when graph has unknown node type",
			func(ctx SpecContext) {
				badNodes, badConfigs := buildGraphNodes(
					graphNodeSpec{key: "bad", typ: "nonexistent_type"},
				)
				badNodeGraph := graph.Graph{Nodes: badNodes, Inputs: badConfigs}
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-bad-node",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				Expect(
					newGraphFactory(badNodeGraph).ConfigureTask(ctx, svcTask, "cmd-1"),
				).
					Error().
					To(MatchError(ContainSubstring("undefined symbol")))
			},
		)
	})

	Describe("Write Error Paths", func() {
		// segmentFaultsOn returns the faults of ops on the segment files of out.
		segmentFaultsOn := func(
			ops ...fstestutil.FaultOp,
		) func(out channel.Channel) []fstestutil.FaultyFSOption {
			return func(out channel.Channel) []fstestutil.FaultyFSOption {
				segment := func(name string) bool {
					return strings.HasSuffix(name, ".seg") &&
						strings.HasPrefix(name, out.Key().String()+"/")
				}
				opts := make([]fstestutil.FaultyFSOption, len(ops))
				for i, op := range ops {
					opts[i] = fstestutil.WithFailWhere(op, segment)
				}
				return opts
			}
		}
		segmentFaults := segmentFaultsOn(
			fstestutil.FaultOpWriteAt,
			fstestutil.FaultOpSync,
		)
		// logFaults fails the writes of the log file, which a later write retries.
		logFaults := func(channel.Channel) []fstestutil.FaultyFSOption {
			return []fstestutil.FaultyFSOption{fstestutil.WithFailWhere(
				fstestutil.FaultOpWriteAt,
				func(name string) bool { return strings.HasSuffix(name, ".log") },
			)}
		}
		// startFailedWrite starts a task that runs src, then fails the writes of the
		// task in storage with the options that faults returns for the channel
		// that the task writes. src formats with the names of a virtual channel and of
		// the stored channel. It returns the task, its stored record, and the channel
		// that the task writes.
		startFailedWrite := func(
			ctx SpecContext,
			src string,
			faults func(out channel.Channel) []fstestutil.FaultyFSOption,
		) (driver.Task, task.Task, channel.Channel) {
			GinkgoHelper()
			out := createStored(ctx, "faulty_out")
			in := createVirtualCh(ctx, "faulty_src", telem.Uint8T)
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-write-storage-fail",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			prog := arc.Text{Raw: fmt.Sprintf(src, in.Name, out.Name)}
			t := MustSucceed(newTextFactory(ctx, prog).
				ConfigureTask(ctx, svcTask, "cmd-1"))
			Expect(t.Exec(ctx, task.Command{Type: "start", Key: "cmd-start"})).
				To(Succeed())
			// The first writer in the process reserves its segments in the log and does
			// not wait for it, so faults could fail that entry and the first write with
			// it. The log keeps its order, so a later durable entry proves the reserve.
			after := createStored(ctx, "after_open")
			durable := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: testSubject,
				Keys:           []channel.Key{after.Key()},
				ArrivalTimed:   new(true),
			}))
			Expect(durable.Write(frame.NewUnary(
				after.Key(),
				telem.NewSeriesV[uint8](1),
			))).To(BeTrue())
			Expect(durable.Close()).To(Succeed())
			faultyFS.SetOptions(faults(out)...)
			DeferCleanup(func() { faultyFS.SetOptions() })
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: testSubject,
				Keys:           []channel.Key{in.Key()},
				Start:          telem.Now(),
			}))
			Expect(w.Write(frame.NewUnary(in.Key(), telem.NewSeriesV[uint8](1)))).
				To(BeTrue())
			Expect(w.Close()).To(Succeed())
			return t, svcTask, out
		}
		// named matches the description of the errors that the writes or syncs of the
		// files of out returned, one line for each, which names out.
		named := func(out channel.Channel) types.GomegaMatcher {
			line := SatisfyAll(
				HavePrefix(fmt.Sprintf("channel %q: ", out.Name)),
				HaveSuffix(fstestutil.ErrFault.Error()),
			)
			return WithTransform(
				func(d string) []string { return strings.Split(d, "\n") },
				SatisfyAll(Not(BeEmpty()), HaveEach(line)),
			)
		}
		retrieve := func(ctx SpecContext, t task.Task) task.Status {
			GinkgoHelper()
			var stat task.Status
			Expect(statusSvc.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
				Entry(&stat).Exec(ctx, db)).To(Succeed())
			return stat
		}

		// copySrc copies the virtual channel into the stored channel.
		const copySrc = "%[1]s -> %[2]s\n"

		It("Should name the channel of a storage error that fails a write",
			func(ctx SpecContext) {
				t, svcTask, out := startFailedWrite(ctx, copySrc, segmentFaults)
				DeferCleanup(func(ctx SpecContext) {
					Expect(t.Stop(ctx)).To(MatchError(fstestutil.ErrFault))
				})
				Eventually(func(g Gomega) {
					stat := retrieve(ctx, svcTask)
					g.Expect(stat.Message).To(Equal("Failed to write channel data"))
					g.Expect(stat.Description).To(named(out))
				}).Should(Succeed())
			},
		)

		// stopWithFaults starts a copy with faults, waits until the copy is stored, and
		// stops the task, which syncs the writer. The writer streams the copy once it
		// is stored. A read of storage can miss it, since a sync 1 s after the start
		// also fails and takes it back. It returns the status of the stop and the
		// channel that the task writes.
		stopWithFaults := func(
			ctx SpecContext,
			faults func(out channel.Channel) []fstestutil.FaultyFSOption,
		) (task.Status, channel.Channel) {
			GinkgoHelper()
			var responses <-chan framer.StreamerResponse
			t, svcTask, out := startFailedWrite(
				ctx,
				copySrc,
				func(out channel.Channel) []fstestutil.FaultyFSOption {
					var stop func()
					responses, stop = openTestStreamer(ctx, channel.Keys{out.Key()}, 10)
					DeferCleanup(stop)
					return faults(out)
				},
			)
			var res framer.StreamerResponse
			Eventually(ctx, responses).Should(Receive(&res))
			Expect(res.Frame.Get(out.Key()).Series).To(HaveLen(1))
			Expect(t.Exec(ctx, task.Command{Type: "stop", Key: "cmd-stop"})).
				To(Succeed())
			stat := retrieve(ctx, svcTask)
			Expect(stat.Message).To(Equal("Failed to stop task"))
			return stat, out
		}

		It(
			"Should name the channel of a segment that fails its sync",
			func(ctx SpecContext) {
				stat, out := stopWithFaults(
					ctx,
					segmentFaultsOn(fstestutil.FaultOpSync),
				)
				Expect(stat.Description).To(named(out))
			},
		)

		It(
			"Should name no channel for a failed write of the log",
			func(ctx SpecContext) {
				stat, _ := stopWithFaults(ctx, logFaults)
				Expect(stat.Description).To(SatisfyAll(
					ContainSubstring("log append failed: %v", fstestutil.ErrFault),
					Not(ContainSubstring("channel ")),
				))
			},
		)

		It("Should name the channel of a storage error that a stop returns",
			func(ctx SpecContext) {
				t, svcTask, out := startFailedWrite(ctx, copySrc, segmentFaults)
				Eventually(func(g Gomega) {
					g.Expect(retrieve(ctx, svcTask).Message).
						To(Equal("Failed to write channel data"))
				}).Should(Succeed())
				Expect(t.Exec(ctx, task.Command{Type: "stop", Key: "cmd-stop"})).
					To(Succeed())
				stat := retrieve(ctx, svcTask)
				Expect(stat.Message).To(Equal("Failed to stop task"))
				Expect(stat.Description).To(named(out))
			},
		)

		// startProgram starts an Arc task that runs program, with each name of names
		// replaced by the name of its channel.
		startProgram := func(
			ctx SpecContext,
			program string,
			names map[string]channel.Channel,
		) {
			GinkgoHelper()
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-program",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			var pairs []string
			for _, name := range []string{
				"SRC", "OUT_A", "OUT_B",
			} {
				if ch, ok := names[name]; ok {
					pairs = append(pairs, name, ch.Name)
				}
			}
			prog := arc.Text{Raw: strings.NewReplacer(pairs...).Replace(program)}
			t := MustSucceed(newTextFactory(ctx, prog).
				ConfigureTask(ctx, svcTask, "cmd-1"))
			Expect(t.Exec(ctx, task.Command{Type: "start", Key: "cmd-start"})).
				To(Succeed())
			DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
		}
		// writeSrc writes value to src at stamp.
		writeSrc := func(
			ctx SpecContext,
			src channel.Channel,
			stamp telem.TimeStamp,
			value uint8,
		) {
			GinkgoHelper()
			w, keys := openTimed(ctx, framer.WriterConfig{
				Keys: channel.Keys{src.Key()}, Start: stamp,
			})
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesV(stamp),
				telem.NewSeriesV(value),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}

		DescribeTable("Should store two flows into two channels",
			func(ctx SpecContext, program string, a, b uint8, sourceTime bool) {
				src := createStored(ctx, "shared_src")
				outA := createStored(ctx, "shared_out_a")
				outB := createStored(ctx, "shared_out_b")
				startProgram(ctx, program, map[string]channel.Channel{
					"SRC": src, "OUT_A": outA, "OUT_B": outB,
				})
				stamp := telem.Now()
				writeSrc(ctx, src, stamp, 1)
				Eventually(func(g Gomega) {
					for ch, value := range map[*channel.Channel]uint8{
						&outA: a, &outB: b,
					} {
						values, stamps := readStored(ctx, *ch)
						g.Expect(values).To(Equal([]uint8{value}))
						g.Expect(stamps).To(HaveLen(1))
						if sourceTime {
							g.Expect(stamps[0]).To(Equal(stamp))
						}
					}
				}).Should(Succeed())
			},
			Entry("copies", "SRC -> OUT_A\nSRC -> OUT_B\n", uint8(1), uint8(1), true),
			// An expression stamps its output with its own time, not the time of SRC.
			Entry("expressions", "SRC * 2 -> OUT_A\nSRC * 3 -> OUT_B\n",
				uint8(2), uint8(3), false),
		)

		It("Should name the channel of a storage error that an exit returns",
			func(ctx SpecContext) {
				t, svcTask, out := startFailedWrite(
					ctx,
					"import program\n"+copySrc+`%[1]s => program.exit(message="Done")`,
					segmentFaults,
				)
				DeferCleanup(
					func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) },
				)
				Eventually(func(g Gomega) {
					stat := retrieve(ctx, svcTask)
					g.Expect(stat.Message).To(Equal("Failed to stop task"))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Details.Running).To(BeFalse())
					g.Expect(stat.Description).To(named(out))
				}).Should(Succeed())
			},
		)
	})

	Describe("Start Error Paths", func() {
		It(
			"Should name the channel of a storage error that fails a start",
			func(ctx SpecContext) {
				out := createStored(ctx, "lost_out")
				src := createVirtualCh(ctx, "lost_src", telem.Uint8T)
				clock, key := cesium.ChannelKey(900_000), uint32(out.Key())
				w := MustSucceed(storageTS.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{clock, key},
					Types: map[cesium.ChannelKey]telem.DataType{
						clock: telem.TimestampT,
						key:   telem.Uint8T,
					},
					Clock: clock,
					Start: telem.SecondTS,
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{clock, key},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1),
						telem.NewSeriesV[uint8](1),
					},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				// The open writer claims out, so the delete of out runs through the
				// start.
				Expect(storageTS.Delete([]cesium.ChannelKey{key})).To(Succeed())
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-start-storage-fail",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				prog := arc.Text{Raw: fmt.Sprintf("%s -> %s\n", src.Name, out.Name)}
				t := MustSucceed(newTextFactory(ctx, prog).
					ConfigureTask(ctx, svcTask, "cmd-1"))
				Expect(t.Exec(ctx, task.Command{Type: "start", Key: "cmd-start"})).
					To(Succeed())
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](
						svcTask.ResourceID(),
					)).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Description).To(Equal(fmt.Sprintf(
					"channel %q: %v",
					out.Name,
					cesium.ErrChannelNotFound,
				)))
				Expect(w.Close(ctx)).To(Succeed())
			},
		)

		It(
			"Should report a flow over a bytes channel as a failed configure",
			func(ctx SpecContext) {
				in := createVirtualCh(ctx, "bytes_flow_in", telem.BytesT)
				out := createVirtualCh(ctx, "bytes_flow_out", telem.BytesT)
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-bytes-flow",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				prog := arc.Text{Raw: in.Name + " -> " + out.Name}
				unreadable := SatisfyAll(
					ContainSubstring(string(codes.UnsupportedChannel.Code)),
					ContainSubstring("'"+in.Name+"'"),
				)
				Expect(newTextFactory(ctx, prog).ConfigureTask(ctx, svcTask, "cmd-1")).
					Error().To(MatchError(unreadable))
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](
						svcTask.ResourceID(),
					)).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to configure task"))
				Expect(stat.Description).To(unreadable)
				Expect(stat.Details.Running).To(BeFalse())
			},
		)

		It(
			"Should report a failed start with the cause in the description",
			func(ctx SpecContext) {
				ch := &channel.Channel{
					Name:     "start_fail_test_ch_" + uuid.New().String()[:8],
					Virtual:  true,
					DataType: telem.Float32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				svcTask := task.Task{
					Key:  uuid.New(),
					Name: "test-start-fail",
					Type: arctask.Type,
					Rack: new(testRack),
					Config: configToMap(arctask.Config{
						ArcKey:      uuid.New(),
						Performance: "unknown",
					}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(newGraphFactory(simpleGraph(ch.Key())).
					ConfigureTask(ctx, svcTask, "cmd-1"))
				Expect(t.Exec(ctx, task.Command{Type: "start", Key: "cmd-start"})).
					To(Succeed())
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](
						svcTask.ResourceID(),
					)).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Description).To(Equal(`unknown performance "unknown"`))
				Expect(stat.Details.Cmd).To(Equal("cmd-start"))
				Expect(stat.Details.Running).To(BeFalse())
			},
		)

		It("Should return the error from Exec for a start it could not answer",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "start_unanswered", telem.Float32T)
				t := newTask(ctx, newGraphFactory(simpleGraph(ch.Key())))
				DeferCleanup(
					func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) },
				)
				cmdCtx := hookkv.WithHook(
					ctx,
					func(func() error) error { return errCommit },
				)
				Expect(t.Exec(cmdCtx, task.Command{Type: "start", Key: "cmd-start"})).
					To(MatchError(errCommit))
			},
		)

		It("Should return no error from Exec for a start answered before ctx ended",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "start_canceled", telem.Float32T)
				svcTask := task.Task{
					Key:  uuid.New(),
					Name: "test-start-canceled",
					Type: arctask.Type,
					Rack: new(testRack),
					Config: configToMap(arctask.Config{
						ArcKey:      uuid.New(),
						Performance: "unknown",
					}),
				}
				createTask(ctx, svcTask)
				cmdCtx, cancel := context.WithCancel(ctx)
				cmdCtx = hookkv.WithHook(cmdCtx, func(commit func() error) error {
					err := commit()
					cancel()
					return err
				})
				t := MustSucceed(newGraphFactory(simpleGraph(ch.Key())).
					ConfigureTask(ctx, svcTask, "cmd-1"))
				Expect(t.Exec(cmdCtx, task.Command{Type: "start", Key: "cmd-start"})).
					To(Succeed())
				Expect(cmdCtx.Err()).To(MatchError(context.Canceled))
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Details.Cmd).To(Equal("cmd-start"))
			},
		)
	})

	It(
		"Should read every output of a calculation of two slow inputs in one frame",
		func(ctx SpecContext) {
			a, b := createStored(ctx, "slow_a"), createStored(ctx, "slow_b")
			creator := calctestutil.Creator{
				DB: db, Channel: channelSvc, Calculation: calcSvc,
			}
			sum := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "slow_sum_" + uuid.New().String()[:8],
				Expression: fmt.Sprintf("return %s + %s", a.Name, b.Name),
			}))
			out := createVirtualCh(ctx, "slow_out", telem.Uint8T)
			responses, closeStreamer := openTestStreamer(
				ctx,
				channel.Keys{out.Key()},
				10,
			)
			defer closeStreamer()
			t := newTask(ctx, newTextFactory(ctx, arc.Text{
				Raw: fmt.Sprintf("%s -> %s", sum.Name, out.Name),
			}))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
			start := telem.Now()
			w, keys := openTimed(ctx, framer.WriterConfig{
				Keys: channel.Keys{a.Key(), b.Key()}, Start: start,
			})
			DeferClose(w)
			var values []uint8
			receive := func() []uint8 {
				select {
				case res := <-responses:
					for _, s := range res.Frame.Get(out.Key()).Series {
						values = append(values, s.Unmarshal[uint8]()...)
					}
				default:
				}
				return values
			}
			send := func(first int) {
				GinkgoHelper()
				var stamps []telem.TimeStamp
				var ones, tens []uint8
				for i := first; i < first+3; i++ {
					stamps = append(stamps, start.Add(telem.TimeSpan(i)*telem.Second))
					ones, tens = append(ones, uint8(i)), append(tens, uint8(10*i))
				}
				Expect(w.Write(frame.NewMulti(
					keys,
					[]telem.Series{
						telem.NewSeries(stamps), telem.NewSeries(tens),
						telem.NewSeries(stamps), telem.NewSeries(ones),
					},
				))).To(BeTrue())
			}
			send(1)
			Eventually(receive).Should(Equal([]uint8{11, 22, 33}))
			send(4)
			Eventually(receive).Should(Equal([]uint8{11, 22, 33, 44, 55, 66}))
		},
	)

	Describe("Alarm Flow", func() {
		It("Should update alarm statuses based on telemetry", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     "ox_pt_1",
				Virtual:  true,
				DataType: telem.Float32T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())

			alarmNodes, alarmConfigs := buildGraphNodes(
				graphNodeSpec{
					key: "on",
					typ: "on",
					cfg: map[string]any{"channel": ch.Key()},
				},
				graphNodeSpec{
					key: "constant",
					typ: "constant",
					cfg: map[string]any{"value": 10},
				},
				graphNodeSpec{key: "ge", typ: "ge"},
				graphNodeSpec{
					key: "stable_for",
					typ: "stable_for",
					cfg: map[string]any{"duration": 0},
				},
				graphNodeSpec{key: "select", typ: "select"},
				graphNodeSpec{
					key: "status_success",
					typ: "status.set",
					cfg: map[string]any{
						"key_or_name": "ox_alarm",
						"message":     "OX Pressure Nominal",
						"variant":     "success",
					},
				},
				graphNodeSpec{
					key: "status_error",
					typ: "status.set",
					cfg: map[string]any{
						"key_or_name": "ox_alarm",
						"message":     "OX Pressure Exceed",
						"variant":     "error",
					},
				},
			)
			alarmGraph := graph.Graph{
				Nodes:  alarmNodes,
				Inputs: alarmConfigs,
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "ge", Param: ir.LHSInputParam},
					},
					{
						Source: ir.Handle{
							Node:  "constant",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "ge", Param: ir.RHSInputParam},
					},
					{
						Source: ir.Handle{Node: "ge", Param: ir.DefaultOutputParam},
						Target: ir.Handle{
							Node:  "stable_for",
							Param: ir.DefaultInputParam,
						},
					},
					{
						Source: ir.Handle{
							Node:  "stable_for",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "select", Param: ir.DefaultOutputParam},
					},
					// status_success/error fire on select outputs (edges below).
					{
						Source: ir.Handle{Node: "select", Param: "false"},
						Target: ir.Handle{
							Node:  "status_success",
							Param: ir.DefaultOutputParam,
						},
					},
					{
						Source: ir.Handle{Node: "select", Param: "true"},
						Target: ir.Handle{
							Node:  "status_error",
							Param: ir.DefaultOutputParam,
						},
					},
				},
			}

			t := newTask(ctx, newGraphFactory(alarmGraph))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

			time.Sleep(20 * time.Millisecond)

			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{ch.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(
				w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV[float32](20))),
			).To(BeTrue())
			time.Sleep(20 * time.Millisecond)
			Expect(
				w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV[float32](25))),
			).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			Eventually(func(g Gomega) {
				var stat status.Status[struct{}]
				g.Expect(statusSvc.NewRetrieve[struct{}]().
					Where(status.Match(func(_ gorp.Context, _ status.Retrieve[struct{}], s *status.Status[struct{}]) (bool, error) {
						return s.Name == "ox_alarm", nil
					})).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				g.Expect(stat.Variant).To(BeEquivalentTo("error"))
			}).Should(Succeed())
		})
	})

	Describe("Graph converted to text", func() {
		It("Should set the statuses that the graph of a comparison sets", func(
			ctx SpecContext,
		) {
			ch := createVirtualCh(ctx, "gt_status", telem.Float32T)
			// alarm returns a graph that sets the status name when ch is above 500.
			alarm := func(name string) graph.Graph {
				nodes, configs := buildGraphNodes(
					graphNodeSpec{
						key: "on",
						typ: "on",
						cfg: map[string]any{"channel": ch.Key()},
					},
					graphNodeSpec{
						key: "constant",
						typ: "constant",
						cfg: map[string]any{"value": 500},
					},
					graphNodeSpec{key: "gt", typ: "gt"},
					graphNodeSpec{
						key: "set",
						typ: "status.set",
						cfg: map[string]any{
							"key_or_name": name,
							"message":     "Pressure high",
							"variant":     "error",
						},
					},
				)
				return graph.Graph{
					Nodes:  nodes,
					Inputs: configs,
					Edges: graph.Edges{
						{
							Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
							Target: ir.Handle{Node: "gt", Param: ir.LHSInputParam},
						},
						{
							Source: ir.Handle{
								Node:  "constant",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "gt", Param: ir.RHSInputParam},
						},
						{
							Source: ir.Handle{Node: "gt", Param: ir.DefaultOutputParam},
							Target: ir.Handle{Node: "set", Param: ir.DefaultInputParam},
						},
					},
				}
			}
			// run runs factory on samples below and above 500, and returns the
			// status named name that it sets.
			run := func(factory driver.Factory, name string) status.Status[struct{}] {
				GinkgoHelper()
				t := newTask(ctx, factory)
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{ch.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV[float32](100, 400, 600),
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				var stat status.Status[struct{}]
				Eventually(func(g Gomega) {
					g.Expect(statusSvc.NewRetrieve[struct{}]().
						Where(status.Match(func(
							_ gorp.Context,
							_ status.Retrieve[struct{}],
							s *status.Status[struct{}],
						) (bool, error) {
							return s.Name == name, nil
						})).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
				}).Should(Succeed())
				return stat
			}
			fromName := "graph_" + uuid.New().String()[:8]
			textName := "text_" + uuid.New().String()[:8]
			root := symbol.NewRoot(
				resolver.New(channelSvc, db, nil),
				slices.Concat(stl.NewSymbols(), arcstatus.NewSymbols()),
			)
			text := MustSucceed(graph.ToText(ctx, alarm(textName), root))
			Expect(text).To(Equal("import ( status )\n\n" + ch.Name +
				" -> gt(b=500) -> status.set(key_or_name=\"" + textName +
				"\", message=\"Pressure high\", variant=\"error\")\n"))
			fromGraph := run(newGraphFactory(alarm(fromName)), fromName)
			fromText := run(newTextFactory(ctx, arc.Text{Raw: text}), textName)
			Expect(fromText.Variant).To(Equal(fromGraph.Variant))
			Expect(fromText.Message).To(Equal(fromGraph.Message))
			Expect(fromText.Description).To(Equal(fromGraph.Description))
		})
	})

	Describe("Time of a calculation", func() {
		// reading is what an Arc that a time channel fired read in one cycle.
		type reading struct {
			value uint8
			stamp telem.TimeStamp
		}
		var (
			a, b channel.Channel
			// besideA has the time of a.
			besideA channel.Channel
			creator calctestutil.Creator
		)
		create := func(
			ctx context.Context,
			name, expression string,
			ops ...calculation.Operation,
		) channel.Channel {
			GinkgoHelper()
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       name + "_" + uuid.New().String()[:8],
				Expression: expression,
				Operations: ops,
			}))
		}
		// textOf returns the name of ch as Arc reads it, in quotes when it needs them.
		textOf := func(ch channel.Channel) string {
			return parser.ChannelText(ch.Name, func(string) bool { return false })
		}
		timeOf := func(ctx context.Context, ch channel.Channel) channel.Channel {
			GinkgoHelper()
			return create(ctx, "temp_f_time", "return time.of("+textOf(ch)+")")
		}
		// createTimed creates a calculation of a, and the calculation of its time.
		createTimed := func(
			ctx context.Context,
			name string,
		) (value, stamp channel.Channel) {
			GinkgoHelper()
			value = create(ctx, name, "return "+a.Name+" * 2")
			return value, timeOf(ctx, value)
		}
		stampsFrom := func(start telem.TimeStamp, n int) []telem.TimeStamp {
			out := make([]telem.TimeStamp, n)
			for i := range out {
				out[i] = start.Add(telem.TimeSpan(i) * 100 * telem.Millisecond)
			}
			return out
		}
		// write writes the samples of a, besideA, and b from position from on to w, in
		// a frame for each of sizes. The value of a sample is its position plus 1, and
		// a sample of b is 1 ms before that of a.
		write := func(
			w *framer.Writer,
			stamps []telem.TimeStamp,
			from int,
			sizes ...int,
		) {
			GinkgoHelper()
			for _, n := range sizes {
				var (
					values  = make([]uint8, n)
					earlier = make([]telem.TimeStamp, n)
				)
				for i := range n {
					values[i] = uint8(from + i + 1)
					earlier[i] = stamps[from+i].Add(-telem.Millisecond)
				}
				clocks := w.Clocks()
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{
						clocks[a.Key()], a.Key(), clocks[b.Key()], b.Key(),
						besideA.Key(),
					},
					[]telem.Series{
						telem.NewSeries(stamps[from : from+n]), telem.NewSeries(values),
						telem.NewSeries(earlier), telem.NewSeries(values),
						telem.NewSeries(values),
					},
				))).To(BeTrue())
				from += n
			}
		}
		openWriter := func(ctx context.Context, start telem.TimeStamp) *framer.Writer {
			GinkgoHelper()
			return MustOpen(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys: channel.Keys{a.Key(), b.Key(), besideA.Key()},
				TimeGroups: []channel.Keys{
					{a.Key(), besideA.Key()}, {b.Key()},
				},
				Start:            start.Add(-telem.Second),
				ControlSubject:   testSubject,
				EnableAutoCommit: new(true),
				Sync:             new(true),
			}))
		}
		// expectSameSample starts t and expects each reading of kept and keptTime that
		// it writes to be of one sample of a, up to the last one written.
		expectSameSample := func(
			ctx context.Context,
			t driver.Task,
			kept, keptTime *channel.Channel,
		) {
			GinkgoHelper()
			responses, stop := openTestStreamer(
				ctx,
				channel.Keys{kept.Key(), keptTime.Key()},
				10,
			)
			defer stop()
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
			stamps := stampsFrom(telem.Now(), 6)
			w := openWriter(ctx, stamps[0])
			var got []reading
			receive := func(last telem.TimeStamp) {
				GinkgoHelper()
				for len(got) == 0 || got[len(got)-1].stamp != last {
					var res framer.StreamerResponse
					Eventually(responses).Should(Receive(&res))
					values := res.Frame.Get(kept.Key()).Series
					times := res.Frame.Get(keptTime.Key()).Series
					Expect(values).To(HaveLen(1))
					Expect(times).To(HaveLen(1))
					Expect(values[0].Len()).To(Equal(times[0].Len()))
					for i := range int(values[0].Len()) {
						got = append(got, reading{
							value: values[0].ValueAt[uint8](i),
							stamp: times[0].ValueAt[telem.TimeStamp](i),
						})
					}
				}
			}
			write(w, stamps, 0, 1)
			receive(stamps[0])
			write(w, stamps, 1, 1)
			receive(stamps[1])
			write(w, stamps, 2, 1)
			receive(stamps[2])
			Expect(got).To(Equal([]reading{
				{value: 2, stamp: stamps[0]},
				{value: 4, stamp: stamps[1]},
				{value: 6, stamp: stamps[2]},
			}))
			// One frame of several samples: the Arc sees the newest of both.
			write(w, stamps, 3, 3)
			receive(stamps[5])
			Expect(got[len(got)-1]).To(Equal(reading{value: 12, stamp: stamps[5]}))
			for _, r := range got[3:] {
				Expect(r.value).To(Equal(uint8(2*slices.Index(stamps, r.stamp) + 2)))
			}
		}

		BeforeEach(func(ctx SpecContext) {
			creator = calctestutil.Creator{
				DB:          db,
				Channel:     channelSvc,
				Calculation: calcSvc,
			}
			a, b = createStored(ctx, "temp_a"), createStored(ctx, "temp_b")
			besideA = createStored(ctx, "beside_a")
		})

		// keepText returns an Arc that start starts, and that keeps value and stamp.
		keepText := func(
			start, value, stamp channel.Channel,
			kept, keptTime string,
		) arc.Text {
			return arc.Text{Raw: fmt.Sprintf(`
				func keep() {
				    %[3]s = %[1]s
				    %[4]s = %[2]s
				}

				%[5]s -> keep()
			`, textOf(value), stamp.Name, kept, keptTime, textOf(start))}
		}

		DescribeTable("Should fire an Arc that reads the value of the same sample",
			func(ctx SpecContext, name string) {
				value, stamp := createTimed(ctx, name)
				kept := createVirtualCh(ctx, "kept", telem.Uint8T)
				keptTime := createVirtualCh(ctx, "kept_time", telem.TimestampT)
				expectSameSample(
					ctx,
					newTask(ctx, newTextFactory(
						ctx,
						keepText(stamp, value, stamp, kept.Name, keptTime.Name),
					)),
					kept,
					keptTime,
				)
			},
			Entry("of a calculation with a bare name", "temp_f"),
			Entry("of a calculation with a name in quotes", "temp f"),
		)

		It("Should fire an Arc by a value that reads the time of the same sample", func(
			ctx SpecContext,
		) {
			value, stamp := createTimed(ctx, "temp_f")
			kept := createVirtualCh(ctx, "kept", telem.Uint8T)
			keptTime := createVirtualCh(ctx, "kept_time", telem.TimestampT)
			expectSameSample(
				ctx,
				newTask(ctx, newTextFactory(
					ctx,
					keepText(value, value, stamp, kept.Name, keptTime.Name),
				)),
				kept,
				keptTime,
			)
		})

		DescribeTable("Should act on a sample of a value and its time",
			func(ctx SpecContext, source string, want ...uint8) {
				value, stamp := createTimed(ctx, "temp_f")
				kept := createVirtualCh(ctx, "kept", telem.Uint8T)
				t := newTask(ctx, newTextFactory(ctx, arc.Text{Raw: strings.NewReplacer(
					"STAMP", stamp.Name, "VALUE", value.Name, "KEPT", kept.Name,
				).Replace(source)}))
				responses, stop := openTestStreamer(ctx, channel.Keys{kept.Key()}, 10)
				defer stop()
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				stamps := stampsFrom(telem.Now(), 3)
				write(openWriter(ctx, stamps[0]), stamps, 0, 1, 1, 1)
				var got []uint8
				for len(got) < len(want) {
					var res framer.StreamerResponse
					Eventually(responses).Should(Receive(&res))
					for _, s := range res.Frame.Get(kept.Key()).Series {
						got = append(got, s.Unmarshal[uint8]()...)
					}
				}
				Expect(got).To(Equal(want))
			},
			Entry("once for each statement that one of them starts", `
				func keep() {
				    KEPT = VALUE
				}

				STAMP -> keep()
				VALUE -> keep()
			`, uint8(2), uint8(2), uint8(4), uint8(4), uint8(6), uint8(6)),
			Entry("once for a statement that waits for both",
				"u8(i64(STAMP) * 0) + VALUE -> KEPT", uint8(2), uint8(4), uint8(6)),
		)

		It("Should fire a graph that reads the value of the same sample", func(
			ctx SpecContext,
		) {
			value, stamp := createTimed(ctx, "temp_f")
			kept := createVirtualCh(ctx, "kept", telem.Uint8T)
			keptTime := createVirtualCh(ctx, "kept_time", telem.TimestampT)
			nodes, configs := buildGraphNodes(
				graphNodeSpec{
					key: "on",
					typ: "on",
					cfg: map[string]any{"channel": stamp.Key()},
				},
				graphNodeSpec{key: "call", typ: "keep"},
			)
			expectSameSample(
				ctx,
				newTask(ctx, newGraphFactory(graph.Graph{
					Functions: ir.Functions{{
						Key: "keep",
						Inputs: arctypes.Params{{
							Name: ir.DefaultInputParam,
							Type: arctypes.TimeStamp(),
						}},
						Body: ir.Body{Raw: fmt.Sprintf(
							"{\n\t%s = %s\n\t%s = %s\n}",
							kept.Name,
							value.Name,
							keptTime.Name,
							stamp.Name,
						)},
					}},
					Nodes:  nodes,
					Inputs: configs,
					Edges: graph.Edges{{
						Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "call", Param: ir.DefaultInputParam},
					}},
				})),
				kept,
				keptTime,
			)
		})

		It("Should fire such an Arc in a store with a channel named time", func(
			ctx SpecContext,
		) {
			// Only a channel from an earlier version has this name.
			named := createVirtualCh(ctx, "named", telem.TimestampT)
			named.Name = "time"
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, named)).
				To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, named.Key(), true)
				})).To(Succeed())
			})
			value, stamp := createTimed(ctx, "temp_f")
			kept := createVirtualCh(ctx, "kept", telem.Uint8T)
			keptTime := createVirtualCh(ctx, "kept_time", telem.TimestampT)
			expectSameSample(
				ctx,
				newTask(ctx, newTextFactory(
					ctx,
					keepText(stamp, value, stamp, kept.Name, keptTime.Name),
				)),
				kept,
				keptTime,
			)
		})

		// stampsIn returns the samples of key in fr.
		stampsIn := func(fr framer.Frame, key channel.Key) (out []telem.TimeStamp) {
			for _, s := range fr.Get(key).Series {
				out = append(out, s.Unmarshal[telem.TimeStamp]()...)
			}
			return out
		}
		// An average gives a value at the end of each live frame, and a calculation of
		// two clocks can wait live for a sample that history has, so live is not always
		// equal to history.
		DescribeTable(
			"Should give the stamps of the samples of a calculation, live and in history",
			func(
				ctx SpecContext,
				create func(ctx context.Context) channel.Channel,
				sameInHistory bool,
			) {
				value := create(ctx)
				stamp := timeOf(ctx, value)
				responses, stop := openTestStreamer(
					ctx,
					channel.Keys{value.Key(), stamp.Key()},
					20,
				)
				defer stop()
				// A whole second starts the windows of an average.
				start := telem.Now().Add(telem.Second)
				start -= start % telem.SecondTS
				stamps := stampsFrom(start, 40)
				w := openWriter(ctx, start)
				write(w, stamps, 0, slices.Repeat([]int{1, 3}, 10)...)
				var live, liveTime []telem.TimeStamp
				for len(live) == 0 || live[len(live)-1] != stamps[len(stamps)-1] {
					var res framer.StreamerResponse
					Eventually(responses).Should(Receive(&res))
					// Both come in one frame, or an Arc could read an old value.
					got := stampsIn(res.Frame, stamp.Key())
					Expect(
						res.Frame.Get(value.Key()).Len(),
					).To(BeEquivalentTo(len(got)))
					live = append(live, got...)
					liveTime = append(liveTime, stampsOf(res.Frame, value.Key())...)
				}
				Expect(live).To(Equal(liveTime))

				iter := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
					Keys:   []channel.Key{value.Key(), stamp.Key()},
					Bounds: stamps[0].Range(stamps[len(stamps)-1] + 1),
				}))
				defer func() { Expect(iter.Close()).To(Succeed()) }()
				var history, historyTime []telem.TimeStamp
				Expect(iter.SeekFirst()).To(BeTrue())
				for iter.Next(iterator.AutoSpan) {
					fr := iter.Value()
					history = append(history, stampsIn(fr, stamp.Key())...)
					historyTime = append(historyTime, stampsOf(fr, value.Key())...)
				}
				Expect(history).To(Equal(historyTime))
				Expect(history).ToNot(BeEmpty())
				if sameInHistory {
					Expect(live).To(Equal(history))
				}
			},
			Entry("of one input", func(ctx context.Context) channel.Channel {
				return create(ctx, "temp_f", "return "+a.Name+" * 2")
			}, true),
			Entry("of two inputs on one clock", func(
				ctx context.Context,
			) channel.Channel {
				return create(
					ctx, "temp_f", "return "+a.Name+" + "+besideA.Name,
				)
			}, true),
			Entry("of two inputs on two clocks", func(
				ctx context.Context,
			) channel.Channel {
				return create(
					ctx, "temp_f", "return "+a.Name+" + "+b.Name,
				)
			}, false),
			Entry("of an average", func(ctx context.Context) channel.Channel {
				return create(
					ctx,
					"temp_f",
					"return "+a.Name,
					calculation.Operation{Variant: calculation.AvgOperation{
						Window: calculation.Window{Duration: new(telem.Second)},
					}},
				)
			}, false),
			Entry("of a calculation of a calculation", func(
				ctx context.Context,
			) channel.Channel {
				inner := create(ctx, "inner", "return "+a.Name+" * 2")
				return create(ctx, "temp_f", "return "+inner.Name+" + 1")
			}, true),
		)
	})

	Describe("User function named like a module member", func() {
		It("Should run the user function and the module member", func(ctx SpecContext) {
			trig := createVirtualCh(ctx, "user_set_trig", telem.Uint8T)
			out := createVirtualCh(ctx, "user_set_out", telem.Uint8T)
			name := "user_set_" + uuid.New().String()[:8]
			responses, closeStreamer := openTestStreamer(
				ctx,
				channel.Keys{out.Key()},
				2,
			)
			defer closeStreamer()
			prog := arc.Text{Raw: fmt.Sprintf(`
				import status

				func set() {x u8} u8 {
				    return x * 2
				}

				%[1]s -> set() -> %[2]s
				%[1]s == 3 => status.set(key_or_name="%[3]s", message="m", variant="info")
			`, trig.Name, out.Name, name)}
			t := newTask(ctx, newTextFactory(ctx, prog))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
			time.Sleep(20 * time.Millisecond)
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{trig.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(
				w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](3))),
			).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			var res framer.StreamerResponse
			Eventually(responses).Should(Receive(&res))
			Expect(res.Frame.Get(out.Key()).Series[0].ValueAt[uint8](0)).
				To(Equal(uint8(6)))
			Eventually(func(g Gomega) {
				var stat status.Status[struct{}]
				g.Expect(statusSvc.NewRetrieve[struct{}]().
					Where(status.Match(func(_ gorp.Context, _ status.Retrieve[struct{}], s *status.Status[struct{}]) (bool, error) {
						return s.Name == name, nil
					})).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				g.Expect(stat.Variant).To(Equal(status.VariantInfo))
			}).Should(Succeed())
		})
	})

	Describe("Sequence with consecutive status.set steps", func() {
		It("Should advance through every status.set step", func(ctx SpecContext) {
			trig := createVirtualCh(ctx, "seq_status_trig", telem.Uint8T)
			base := "seq_status_" + uuid.New().String()[:8]
			prog := arc.Text{Raw: fmt.Sprintf(`
				import status

				sequence main() {
				    status.set(key_or_name="%[1]s_a", message="m", variant="info")
				    status.set(key_or_name="%[1]s_b", message="m", variant="error")
				    status.set(key_or_name="%[1]s_c", message="m", variant="warning")
				    status.set(key_or_name="%[1]s_d", message="m", variant="loading")
				}

				%[2]s => main()
			`, base, trig.Name)}

			startText(ctx, prog, "test-status-sequence")

			time.Sleep(20 * time.Millisecond)
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{trig.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(
				w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
			).To(BeTrue())
			Expect(w.Close()).To(Succeed())

			byName := func(name string) status.Status[struct{}] {
				GinkgoHelper()
				var stat status.Status[struct{}]
				Expect(statusSvc.NewRetrieve[struct{}]().
					Where(status.Match(func(_ gorp.Context, _ status.Retrieve[struct{}], s *status.Status[struct{}]) (bool, error) {
						return s.Name == name, nil
					})).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				return stat
			}

			Eventually(func(g Gomega) {
				g.Expect(statusSvc.NewRetrieve[struct{}]().
					Where(status.Match(func(_ gorp.Context, _ status.Retrieve[struct{}], s *status.Status[struct{}]) (bool, error) {
						return s.Name == base+"_d", nil
					})).
					Entry(&status.Status[struct{}]{}).Exec(ctx, db)).To(Succeed())
			}).Should(Succeed())

			Expect(byName(base + "_b").Variant).To(BeEquivalentTo("error"))
			Expect(byName(base + "_c").Variant).To(BeEquivalentTo("warning"))
			Expect(byName(base + "_d").Variant).To(BeEquivalentTo("loading"))
		})
	})

	Describe("Exit", func() {
		type exitTask struct {
			driver.Task
			key task.Key
		}

		startExitTask := func(ctx SpecContext, src string) exitTask {
			GinkgoHelper()
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-exit",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			t := MustSucceed(newTextFactory(
				ctx,
				arc.Text{Raw: "import program\n" + src},
				arctask.FactoryConfig{StatusWindow: telem.Millisecond},
			).ConfigureTask(ctx, svcTask, "cmd-1"))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
			return exitTask{Task: t, key: svcTask.Key}
		}

		write := func(ctx SpecContext, ch *channel.Channel, v uint8) {
			GinkgoHelper()
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{ch.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV(v)))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}

		retrieveStatus := func(ctx SpecContext, key task.Key, stat *task.Status) error {
			return statusSvc.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](task.ResourceID(key))).
				Entry(stat).Exec(ctx, db)
		}

		matchExited := func(
			ctx SpecContext,
			key task.Key,
			variant status.Variant,
			message string,
		) func(g Gomega) {
			return func(g Gomega) {
				var stat task.Status
				g.Expect(retrieveStatus(ctx, key, &stat)).To(Succeed())
				g.Expect(stat.Details.Running).To(BeFalse())
				g.Expect(stat.Variant).To(Equal(variant))
				g.Expect(stat.Message).To(Equal(message))
				g.Expect(stat.Description).To(Equal("The program stopped the task."))
			}
		}

		It("Should stop the task from a stage", func(ctx SpecContext) {
			trig := createVirtualCh(ctx, "exit_trig", telem.Uint8T)
			done := createVirtualCh(ctx, "exit_done", telem.Uint8T)
			t := startExitTask(ctx, fmt.Sprintf(`
				sequence main() {
				    stage burn {
				        %[2]s => program.exit(message="Burn complete", variant="info")
				    }
				}
				%[1]s => main()
			`, trig.Name, done.Name))
			write(ctx, trig, 1)
			Eventually(func(g Gomega) {
				var stat task.Status
				g.Expect(retrieveStatus(ctx, t.key, &stat)).To(Succeed())
				g.Expect(stat.Message).To(Equal("Running main › burn"))
			}).Should(Succeed())
			write(ctx, done, 1)
			Eventually(matchExited(ctx, t.key, status.VariantInfo, "Burn complete")).
				Should(Succeed())
		})

		It("Should stop the task from a sequence step", func(ctx SpecContext) {
			trig := createVirtualCh(ctx, "exit_seq_trig", telem.Uint8T)
			step := createVirtualCh(ctx, "exit_seq_step", telem.Uint8T)
			t := startExitTask(ctx, fmt.Sprintf(`
				sequence main() {
				    stage hold {
				        %[2]s == 1 => next
				    }
				    program.exit(message="Sequence done", variant="warning")
				}
				%[1]s => main()
			`, trig.Name, step.Name))
			write(ctx, trig, 1)
			Eventually(func(g Gomega) {
				var stat task.Status
				g.Expect(retrieveStatus(ctx, t.key, &stat)).To(Succeed())
				g.Expect(stat.Message).To(Equal("Running main › hold"))
			}).Should(Succeed())
			write(ctx, step, 1)
			Eventually(matchExited(
				ctx,
				t.key,
				status.VariantWarning,
				"Sequence done",
			)).Should(Succeed())
		})

		It(
			"Should not stop on a falsy value, and stop with the default status on "+
				"a truthy one",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "exit_flow_trig", telem.Uint8T)
				t := startExitTask(ctx, trig.Name+" => program.exit()")
				write(ctx, trig, 0)
				Consistently(func(g Gomega) {
					var stat task.Status
					g.Expect(retrieveStatus(ctx, t.key, &stat)).To(Succeed())
					g.Expect(stat.Details.Running).To(BeTrue())
				}).WithTimeout(200 * time.Millisecond).Should(Succeed())
				write(ctx, trig, 1)
				Eventually(matchExited(
					ctx,
					t.key,
					status.VariantSuccess,
					"Stopped task",
				)).Should(Succeed())
				Expect(t.Exec(ctx, task.Command{Type: "start", Key: "cmd-restart"})).
					To(Succeed())
				var stat task.Status
				Expect(retrieveStatus(ctx, t.key, &stat)).To(Succeed())
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Message).To(Equal("Started task"))
			},
		)

		It(
			"Should deliver the writes of the exiting cycle, then release control",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "exit_write_trig", telem.Uint8T)
				out := createVirtualCh(ctx, "exit_write_out", telem.Uint8T)
				responses, closeStreamer := openTestStreamer(
					ctx,
					channel.Keys{out.Key()},
					2,
				)
				defer closeStreamer()
				t := startExitTask(ctx, fmt.Sprintf(`
					%[1]s -> %[2]s
					%[1]s => program.exit(message="Done")
				`, trig.Name, out.Name))
				write(ctx, trig, 7)
				var res framer.StreamerResponse
				Eventually(responses).Should(Receive(&res))
				Expect(res.Frame.Get(out.Key()).Series[0].ValueAt[uint8](0)).
					To(Equal(uint8(7)))
				Eventually(matchExited(ctx, t.key, status.VariantSuccess, "Done")).
					Should(Succeed())
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{out.Key()},
					Start:          telem.Now(),
					Authorities:    []control.Authority{1},
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewUnary(out.Key(), telem.NewSeriesV[uint8](9)))).
					To(BeTrue())
				Expect(w.Close()).To(Succeed())
			},
		)

		It("Should run a user function named exit", func(ctx SpecContext) {
			trig := createVirtualCh(ctx, "exit_func_trig", telem.Uint8T)
			out := createVirtualCh(ctx, "exit_func_out", telem.Uint8T)
			responses, closeStreamer := openTestStreamer(
				ctx,
				channel.Keys{out.Key()},
				2,
			)
			defer closeStreamer()
			t := startExitTask(ctx, fmt.Sprintf(`
				func exit() {x u8} u8 {
				    return x * 2
				}
				%[1]s -> exit() -> %[2]s
			`, trig.Name, out.Name))
			write(ctx, trig, 3)
			var res framer.StreamerResponse
			Eventually(responses).Should(Receive(&res))
			Expect(res.Frame.Get(out.Key()).Series[0].ValueAt[uint8](0)).
				To(Equal(uint8(6)))
			var stat task.Status
			Expect(retrieveStatus(ctx, t.key, &stat)).To(Succeed())
			Expect(stat.Details.Running).To(BeTrue())
		})

		It(
			"Should run a user function named exit next to program.exit",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "exit_both_trig", telem.Uint8T)
				out := createVirtualCh(ctx, "exit_both_out", telem.Uint8T)
				responses, closeStreamer := openTestStreamer(
					ctx,
					channel.Keys{out.Key()},
					2,
				)
				defer closeStreamer()
				t := startExitTask(ctx, fmt.Sprintf(`
				func exit() {x u8} u8 {
				    return x * 2
				}
				%[1]s -> exit() -> %[2]s
				%[1]s == 9 => program.exit(message="Done")
			`, trig.Name, out.Name))
				write(ctx, trig, 3)
				var res framer.StreamerResponse
				Eventually(responses).Should(Receive(&res))
				Expect(res.Frame.Get(out.Key()).Series[0].ValueAt[uint8](0)).
					To(Equal(uint8(6)))
				var stat task.Status
				Expect(retrieveStatus(ctx, t.key, &stat)).To(Succeed())
				Expect(stat.Details.Running).To(BeTrue())
				write(ctx, trig, 9)
				Eventually(func(g Gomega) {
					g.Expect(retrieveStatus(ctx, t.key, &stat)).To(Succeed())
					g.Expect(stat.Details.Running).To(BeFalse())
					g.Expect(stat.Message).To(Equal("Done"))
				}).Should(Succeed())
			},
		)

		It("Should report an unknown variant as an error", func(ctx SpecContext) {
			trig := createVirtualCh(ctx, "exit_variant_trig", telem.Uint8T)
			t := startExitTask(ctx, fmt.Sprintf(`
				variant := "bogus"
				%s => program.exit(variant=variant)
			`, trig.Name))
			write(ctx, trig, 1)
			Eventually(func(g Gomega) {
				var stat task.Status
				g.Expect(retrieveStatus(ctx, t.key, &stat)).To(Succeed())
				g.Expect(stat.Details.Running).To(BeFalse())
				g.Expect(stat.Variant).To(Equal(status.VariantError))
				g.Expect(stat.Message).To(Equal("Stopped task"))
				g.Expect(stat.Description).To(Equal(
					`The program stopped the task with the unknown variant "bogus".`,
				))
			}).Should(Succeed())
		})
	})

	Describe("Scope status", func() {
		type scopeTask struct {
			driver.Task
			trig, step *channel.Channel
			key        task.Key
		}

		// startScopeTask starts a task whose sequence main has the stages first and
		// second, then a last write. trig starts main, and step 1 and 2 leave the
		// stages.
		startScopeTask := func(ctx SpecContext, window telem.TimeSpan) scopeTask {
			GinkgoHelper()
			trig := createVirtualCh(ctx, "scope_trig", telem.Uint8T)
			step := createVirtualCh(ctx, "scope_step", telem.Uint8T)
			out := createVirtualCh(ctx, "scope_out", telem.Uint8T)
			prog := arc.Text{Raw: fmt.Sprintf(`
				sequence main() {
				    stage first {
				        %[2]s == 1 => next
				    }
				    stage second {
				        %[2]s == 2 => next
				    }
				    1 -> %[3]s
				}

				%[1]s => main()
			`, trig.Name, step.Name, out.Name)}
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-scope-status",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			t := MustSucceed(newTextFactory(
				ctx,
				prog,
				arctask.FactoryConfig{StatusWindow: window},
			).ConfigureTask(ctx, svcTask, "cmd-1"))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
			return scopeTask{Task: t, trig: trig, step: step, key: svcTask.Key}
		}

		write := func(ctx SpecContext, ch *channel.Channel, v uint8) {
			GinkgoHelper()
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{ch.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV(v)))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}

		retrieveStatus := func(
			ctx context.Context,
			key task.Key,
			stat *task.Status,
		) error {
			return statusSvc.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](task.ResourceID(key))).
				Entry(stat).Exec(ctx, db)
		}

		matchScopes := func(
			ctx SpecContext,
			key task.Key,
			message string,
			description string,
			paths ...[]string,
		) func(g Gomega) {
			return func(g Gomega) {
				var stat task.Status
				g.Expect(retrieveStatus(ctx, key, &stat)).To(Succeed())
				g.Expect(stat.Message).To(Equal(message))
				g.Expect(stat.Description).To(Equal(description))
				g.Expect(stat.Variant).To(BeEquivalentTo("success"))
				g.Expect(stat.Details.Running).To(BeTrue())
				var data arctask.StatusData
				g.Expect(stat.Details.Data.Unmarshal(&data)).To(Succeed())
				g.Expect(data.Scopes).To(HaveLen(len(paths)))
				for i, p := range paths {
					g.Expect(data.Scopes[i].Path).To(Equal(p))
				}
			}
		}

		matchIdle := func(ctx SpecContext, key task.Key) func(g Gomega) {
			return matchScopes(
				ctx,
				key,
				"Idle",
				"No sequence or stage runs. A trigger can start one.",
			)
		}

		It(
			"Should show each start, stage change, and end of a sequence",
			func(ctx SpecContext) {
				t := startScopeTask(ctx, telem.Millisecond)
				Eventually(matchIdle(ctx, t.key)).Should(Succeed())
				write(ctx, t.trig, 1)
				Eventually(matchScopes(
					ctx,
					t.key,
					"Running main › first",
					"",
					[]string{"main", "first"},
				)).Should(Succeed())
				write(ctx, t.step, 1)
				Eventually(matchScopes(
					ctx,
					t.key,
					"Running main › second",
					"",
					[]string{"main", "second"},
				)).Should(Succeed())
				write(ctx, t.step, 2)
				Eventually(matchIdle(ctx, t.key)).Should(Succeed())
			},
		)

		It(
			"Should clear the scopes on a stop and show them again on a restart",
			func(ctx SpecContext) {
				t := startScopeTask(ctx, telem.Millisecond)
				Eventually(matchIdle(ctx, t.key)).Should(Succeed())
				Expect(t.Exec(ctx, task.Command{Type: "stop", Key: "cmd-stop"})).
					To(Succeed())
				var stat task.Status
				Expect(retrieveStatus(ctx, t.key, &stat)).To(Succeed())
				Expect(stat.Message).To(Equal("Stopped task"))
				Expect(stat.Details.Data).To(BeNil())
				Expect(t.Exec(ctx, task.Command{Type: "start", Key: "cmd-start"})).
					To(Succeed())
				Eventually(matchIdle(ctx, t.key)).Should(Succeed())
			},
		)

		It(
			"Should merge the scope changes inside a window into the newest one",
			func(ctx SpecContext) {
				t := startScopeTask(ctx, 2*telem.Second)
				Eventually(matchIdle(ctx, t.key)).Should(Succeed())
				write(ctx, t.trig, 1)
				write(ctx, t.step, 1)
				Consistently(matchIdle(ctx, t.key)).
					WithTimeout(300 * time.Millisecond).
					Should(Succeed())
				Eventually(matchScopes(
					ctx,
					t.key,
					"Running main › second",
					"",
					[]string{"main", "second"},
				)).WithTimeout(5 * time.Second).Should(Succeed())
			},
		)

		It("Should keep the scopes in a node failure warning", func(ctx SpecContext) {
			trig := createVirtualCh(ctx, "scope_fail_trig", telem.Uint8T)
			in := createVirtualCh(ctx, "scope_fail_in", telem.Int32T)
			out := createVirtualCh(ctx, "scope_fail_out", telem.Int32T)
			prog := arc.Text{Raw: fmt.Sprintf(`
				func divide() {
				    %[3]s = 10 / %[2]s
				}

				sequence main() {
				    stage hold {
				        %[2]s -> divide()
				    }
				}

				%[1]s => main()
			`, trig.Name, in.Name, out.Name)}
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-scope-fail",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			t := MustSucceed(newTextFactory(
				ctx,
				prog,
				arctask.FactoryConfig{StatusWindow: telem.Millisecond},
			).ConfigureTask(ctx, svcTask, "cmd-1"))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
			Eventually(matchIdle(ctx, svcTask.Key)).Should(Succeed())
			write(ctx, trig, 1)
			Eventually(matchScopes(
				ctx, svcTask.Key, "Running main › hold", "", []string{"main", "hold"},
			)).Should(Succeed())
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{in.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(in.Key(), telem.NewSeriesV[int32](0)))).
				To(BeTrue())
			Expect(w.Close()).To(Succeed())
			Eventually(func(g Gomega) {
				var stat task.Status
				g.Expect(retrieveStatus(ctx, svcTask.Key, &stat)).To(Succeed())
				g.Expect(stat.Variant).To(BeEquivalentTo("warning"))
				g.Expect(stat.Message).To(Equal("Node failed"))
				var data arctask.StatusData
				g.Expect(stat.Details.Data.Unmarshal(&data)).To(Succeed())
				g.Expect(data.Scopes).To(HaveLen(1))
				g.Expect(data.Scopes[0].Path).To(Equal([]string{"main", "hold"}))
			}).Should(Succeed())
		})
		It("Should not show scopes for a program with none", func(ctx SpecContext) {
			ch := createVirtualCh(ctx, "scope_none", telem.Float32T)
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-scope-none",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			t := MustSucceed(newGraphFactory(simpleGraph(ch.Key())).
				ConfigureTask(ctx, svcTask, "cmd-1"))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
			Consistently(func(g Gomega) {
				var stat task.Status
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				g.Expect(stat.Message).To(Equal("Started task"))
			}).WithTimeout(200 * time.Millisecond).Should(Succeed())
		})
	})
	Describe("Blocked writes", func() {
		const advice = "Release these channels or raise the authority of the task."

		retrieveStatus := func(ctx context.Context, key task.Key) (task.Status, error) {
			var stat task.Status
			err := statusSvc.NewRetrieve[task.StatusDetails]().
				Where(status.MatchOwners[task.StatusDetails](task.ResourceID(key))).
				Entry(&stat).Exec(ctx, db)
			return stat, err
		}

		// openHolder opens a writer that controls ch at authority a.
		openHolder := func(
			ctx context.Context,
			ch *channel.Channel,
			subject control.Subject,
			a control.Authority,
		) *framer.Writer {
			GinkgoHelper()
			return MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{ch.Key()},
				Start:          telem.Now(),
				Authorities:    []control.Authority{a},
				ControlSubject: subject,
			}))
		}

		named := func(name string) control.Subject {
			return control.Subject{Name: name}
		}

		// startProgram starts a task that runs raw, and stops it at cleanup.
		startProgram := func(
			ctx SpecContext,
			raw string,
			cfgs ...arctask.FactoryConfig,
		) (task.Key, driver.Task) {
			GinkgoHelper()
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-blocked-writes",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			t := MustSucceed(
				newTextFactory(ctx, arc.Text{Raw: raw}, cfgs...).
					ConfigureTask(ctx, svcTask, "cmd-1"),
			)
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
			return svcTask.Key, t
		}

		// startTask starts a task whose program writes ch once, at authority a.
		startTask := func(
			ctx SpecContext,
			ch *channel.Channel,
			a control.Authority,
		) task.Key {
			GinkgoHelper()
			key, _ := startProgram(ctx, fmt.Sprintf(`
				authority %d
				42 -> %s
			`, a, ch.Name))
			return key
		}

		// startIdle starts a task at authority a that writes chs only when trig gets a
		// sample, which no spec sends. imports go before the authority, and body after.
		startIdle := func(
			ctx SpecContext,
			a control.Authority,
			imports string,
			body string,
			chs ...*channel.Channel,
		) (task.Key, driver.Task) {
			GinkgoHelper()
			trig := createVirtualCh(ctx, "blocked_trig", telem.Uint8T)
			var raw strings.Builder
			fmt.Fprintf(&raw, "%sauthority %d\n%s", imports, a, body)
			for _, ch := range chs {
				fmt.Fprintf(&raw, "%s -> %s\n", trig.Name, ch.Name)
			}
			return startProgram(ctx, raw.String())
		}

		matchBlocked := func(
			ctx SpecContext,
			key task.Key,
			description string,
		) func(g Gomega) {
			return func(g Gomega) {
				stat, err := retrieveStatus(ctx, key)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("Writes blocked"))
				g.Expect(stat.Description).To(Equal(description))
				g.Expect(stat.Details.Running).To(BeTrue())
			}
		}

		matchClear := func(ctx SpecContext, key task.Key) func(g Gomega) {
			return func(g Gomega) {
				stat, err := retrieveStatus(ctx, key)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(stat.Variant).To(Equal(status.VariantSuccess))
				g.Expect(stat.Details.Running).To(BeTrue())
			}
		}

		It(
			"Should warn while a writer at equal authority holds an exclusive channel, "+
				"and clear when it releases",
			func(ctx SpecContext) {
				data := createStored(ctx, "blocked_cmd")
				holder := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{data.Key()},
					Start:          telem.Now(),
					Authorities:    []control.Authority{100},
					ControlSubject: named("Schematic 1"),
				}))
				key := startTask(ctx, &data, 100)
				Eventually(matchBlocked(ctx, key, fmt.Sprintf(
					"Schematic 1 controls %s[100]. %s", data.Name, advice,
				))).Should(Succeed())
				Expect(holder.Close()).To(Succeed())
				Eventually(matchClear(ctx, key)).Should(Succeed())
			},
		)

		It(
			"Should not warn when a task at equal authority holds a virtual channel",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "blocked_cmd", telem.Uint8T)
				first, _ := startIdle(ctx, 100, "", "", ch)
				Eventually(framerSvc.ControlStates).Should(ContainElement(SatisfyAll(
					HaveField("Resource", ch.Key()),
					HaveField("Subject.Source", HaveValue(Equal(
						control.Reference{Type: "task", Key: first.String()},
					))),
				)))
				second, _ := startIdle(ctx, 100, "", "", ch)
				Eventually(matchClear(ctx, second)).Should(Succeed())
				Consistently(matchClear(ctx, second), 200*time.Millisecond).
					Should(Succeed())
				Consistently(matchClear(ctx, first), 50*time.Millisecond).
					Should(Succeed())
			},
		)

		It(
			"Should clear the warning when the task raises its authority to that of "+
				"the holder of a virtual channel",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "blocked_cmd", telem.Uint8T)
				holder := openHolder(ctx, ch, named("Schematic 1"), 150)
				defer func() { Expect(holder.Close()).To(Succeed()) }()
				key, _ := startIdle(
					ctx,
					100,
					"import ( time control )\n",
					"time.wait(duration=500ms) -> control.set_authority(value=150)\n",
					ch,
				)
				Eventually(matchBlocked(ctx, key, fmt.Sprintf(
					"Schematic 1 controls %s[150]. %s", ch.Name, advice,
				))).Should(Succeed())
				Eventually(matchClear(ctx, key)).Should(Succeed())
			},
		)

		// startAboveHolder starts a task at 200 on an exclusive channel that a
		// writer at 100 waits on, with imports and body as in startIdle. It returns
		// the task and a count of its status commits.
		startAboveHolder := func(
			ctx SpecContext,
			imports string,
			body string,
		) (task.Key, driver.Task, *atomic.Int32) {
			GinkgoHelper()
			data := createStored(ctx, "blocked_cmd")
			holder := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{data.Key()},
				Start:          telem.Now(),
				Authorities:    []control.Authority{100},
				ControlSubject: named("Schematic 1"),
			}))
			DeferCleanup(func() { Expect(holder.Close()).To(Succeed()) })
			key, t := startIdle(ctx, 200, imports, body, &data)
			Eventually(matchClear(ctx, key)).Should(Succeed())
			Consistently(matchClear(ctx, key), 100*time.Millisecond).Should(Succeed())
			stat := MustSucceed(retrieveStatus(ctx, key))
			var commits atomic.Int32
			DeferCleanup(hookedKV.HookKey(
				[]byte(stat.Key),
				func(commit func() error) error {
					commits.Add(1)
					return commit()
				},
			))
			return key, t, &commits
		}

		It(
			"Should write no status on a Stop while another writer waits on a channel",
			func(ctx SpecContext) {
				key, t, commits := startAboveHolder(ctx, "", "")
				Expect(t.Stop(ctx)).To(Succeed())
				Consistently(commits.Load, 200*time.Millisecond).Should(BeZero())
				Expect(MustSucceed(retrieveStatus(ctx, key)).Message).
					To(Equal("Started task"))
			},
		)

		It(
			"Should write only the stop status on a stop while another writer waits "+
				"on a channel",
			func(ctx SpecContext) {
				key, t, commits := startAboveHolder(ctx, "", "")
				Expect(t.Exec(ctx, task.Command{Type: "stop"})).To(Succeed())
				Consistently(commits.Load, 200*time.Millisecond).
					Should(BeEquivalentTo(1))
				Expect(MustSucceed(retrieveStatus(ctx, key)).Message).
					To(Equal("Stopped task"))
			},
		)

		It(
			"Should write only the exit status on an exit while another writer waits "+
				"on a channel",
			func(ctx SpecContext) {
				exit := createVirtualCh(ctx, "blocked_exit", telem.Uint8T)
				key, _, commits := startAboveHolder(
					ctx,
					"import program\n",
					exit.Name+" => program.exit(message=\"Done\")\n",
				)
				w := openHolder(ctx, exit, named("Trigger"), 255)
				Expect(w.Write(frame.NewUnary(exit.Key(), telem.NewSeriesV[uint8](1)))).
					To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Eventually(func(g Gomega) {
					stat, err := retrieveStatus(ctx, key)
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(stat.Message).To(Equal("Done"))
					g.Expect(stat.Details.Running).To(BeFalse())
				}).Should(Succeed())
				Consistently(commits.Load, 200*time.Millisecond).
					Should(BeEquivalentTo(1))
			},
		)

		It(
			"Should show a warning whose write failed after the status window",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "blocked_cmd", telem.Uint8T)
				trig := createVirtualCh(ctx, "blocked_trig", telem.Uint8T)
				key, _ := startProgram(
					ctx,
					fmt.Sprintf("authority 100\n%s -> %s\n", trig.Name, ch.Name),
					arctask.FactoryConfig{StatusWindow: telem.Second},
				)
				Eventually(matchClear(ctx, key)).Should(Succeed())
				stat := MustSucceed(retrieveStatus(ctx, key))
				// A write that the start of the task left can still commit, so every
				// commit fails until the warning had time to try.
				var (
					refusing atomic.Bool
					refused  atomic.Int32
				)
				refusing.Store(true)
				DeferCleanup(hookedKV.HookKey(
					[]byte(stat.Key),
					func(commit func() error) error {
						if refusing.Load() {
							refused.Add(1)
							return errCommit
						}
						return commit()
					},
				))
				holder := openHolder(ctx, ch, named("Schematic 1"), 200)
				defer func() { Expect(holder.Close()).To(Succeed()) }()
				Eventually(refused.Load).Should(BeNumerically(">=", 1))
				Consistently(matchClear(ctx, key), 500*time.Millisecond).
					Should(Succeed())
				refusing.Store(false)
				Eventually(matchBlocked(ctx, key, fmt.Sprintf(
					"Schematic 1 controls %s[200]. %s", ch.Name, advice,
				))).WithTimeout(5 * time.Second).Should(Succeed())
			},
		)

		It("Should warn at start before the task writes", func(ctx SpecContext) {
			ch := createVirtualCh(ctx, "blocked_cmd", telem.Uint8T)
			holder := openHolder(ctx, ch, named("Schematic 1"), 200)
			defer func() { Expect(holder.Close()).To(Succeed()) }()
			key, _ := startIdle(ctx, 100, "", "", ch)
			Eventually(matchBlocked(ctx, key, fmt.Sprintf(
				"Schematic 1 controls %s[200]. %s", ch.Name, advice,
			))).Should(Succeed())
		})

		It(
			"Should warn when another writer takes control while the task runs",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "blocked_cmd", telem.Uint8T)
				key, _ := startIdle(ctx, 100, "", "", ch)
				Consistently(matchClear(ctx, key), 100*time.Millisecond).
					Should(Succeed())
				holder := openHolder(ctx, ch, named("Schematic 1"), 200)
				defer func() { Expect(holder.Close()).To(Succeed()) }()
				Eventually(matchBlocked(ctx, key, fmt.Sprintf(
					"Schematic 1 controls %s[200]. %s", ch.Name, advice,
				))).Should(Succeed())
			},
		)

		It(
			"Should group the channels of each holder, and update the warning when "+
				"one holder releases",
			func(ctx SpecContext) {
				first := createVirtualCh(ctx, "blocked_first", telem.Uint8T)
				second := createVirtualCh(ctx, "blocked_second", telem.Uint8T)
				third := createVirtualCh(ctx, "blocked_third", telem.Uint8T)
				a := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{first.Key(), third.Key()},
					Start:          telem.Now(),
					Authorities:    []control.Authority{150},
					ControlSubject: named("Schematic 1"),
				}))
				b := openHolder(ctx, second, named("Schematic 2"), 200)
				defer func() { Expect(b.Close()).To(Succeed()) }()
				key, _ := startIdle(ctx, 100, "", "", first, second, third)
				Eventually(matchBlocked(ctx, key, fmt.Sprintf(
					"Schematic 1 controls %s[150], %s[150]. "+
						"Schematic 2 controls %s[200]. %s",
					first.Name, third.Name, second.Name, advice,
				))).Should(Succeed())
				Expect(a.Close()).To(Succeed())
				Eventually(matchBlocked(ctx, key, fmt.Sprintf(
					"Schematic 2 controls %s[200]. %s", second.Name, advice,
				))).Should(Succeed())
			},
		)

		It(
			"Should clear the warning when the task raises its authority above the "+
				"holder",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "blocked_cmd", telem.Uint8T)
				holder := openHolder(ctx, ch, named("Schematic 1"), 150)
				defer func() { Expect(holder.Close()).To(Succeed()) }()
				key, _ := startIdle(
					ctx,
					100,
					"import ( time control )\n",
					"time.wait(duration=500ms) -> control.set_authority(value=200)\n",
					ch,
				)
				Eventually(matchBlocked(ctx, key, fmt.Sprintf(
					"Schematic 1 controls %s[150]. %s", ch.Name, advice,
				))).Should(Succeed())
				Eventually(matchClear(ctx, key)).Should(Succeed())
			},
		)

		It(
			"Should clear the warning on a stop, and show none after a start that "+
				"is not blocked",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "blocked_cmd", telem.Uint8T)
				holder := openHolder(ctx, ch, named("Schematic 1"), 200)
				key, t := startIdle(ctx, 100, "", "", ch)
				Eventually(matchBlocked(ctx, key, fmt.Sprintf(
					"Schematic 1 controls %s[200]. %s", ch.Name, advice,
				))).Should(Succeed())
				Expect(t.Exec(ctx, task.Command{Type: "stop"})).To(Succeed())
				Eventually(func(g Gomega) {
					stat, err := retrieveStatus(ctx, key)
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(stat.Message).To(Equal("Stopped task"))
					g.Expect(stat.Details.Running).To(BeFalse())
				}).Should(Succeed())
				Expect(holder.Close()).To(Succeed())
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				Consistently(matchClear(ctx, key), 200*time.Millisecond).
					Should(Succeed())
			},
		)

		It(
			"Should not warn when the task opens above the holder",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "blocked_cmd", telem.Uint8T)
				responses, closeStreamer := openTestStreamer(
					ctx,
					channel.Keys{ch.Key()},
					2,
				)
				defer closeStreamer()
				holder := openHolder(
					ctx,
					ch,
					control.Subject{Name: "Schematic 1"},
					100,
				)
				defer func() { Expect(holder.Close()).To(Succeed()) }()
				key := startTask(ctx, ch, 200)
				Eventually(responses).Should(Receive())
				Consistently(
					matchClear(ctx, key),
					200*time.Millisecond,
				).Should(Succeed())
			},
		)

		It(
			"Should name only the current holder after a restart that follows a "+
				"failed run",
			func(ctx SpecContext) {
				ch := createVirtualCh(ctx, "blocked_cmd", telem.Uint8T)
				send := createVirtualCh(ctx, "blocked_send", telem.Uint8T)
				fail := createVirtualCh(ctx, "blocked_fail", telem.Uint8T)
				first := openHolder(
					ctx,
					ch,
					control.Subject{Name: "Schematic 1"},
					120,
				)
				defer func() { Expect(first.Close()).To(Succeed()) }()
				prog := arc.Text{Raw: fmt.Sprintf(`
					authority 100
					func spin() {
						for {}
					}
					sequence write() {
						stage s {
							42 -> %s
						}
					}
					sequence overrun() {
						stage s {
							interval(period=10ms) -> spin()
						}
					}
					%s => write()
					%s => overrun()
				`, ch.Name, send.Name, fail.Name)}
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-blocked-restart",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(newTextFactory(
					ctx,
					prog,
					arctask.FactoryConfig{LoopBudget: 1000},
				).ConfigureTask(ctx, svcTask, "cmd-1"))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				trigger := func(c *channel.Channel) {
					GinkgoHelper()
					w := openHolder(ctx, c, named("Trigger"), 255)
					Expect(
						w.Write(frame.NewUnary(c.Key(), telem.NewSeriesV[uint8](1))),
					).
						To(BeTrue())
					Expect(w.Close()).To(Succeed())
				}
				trigger(send)
				Eventually(matchBlocked(ctx, svcTask.Key, fmt.Sprintf(
					"Schematic 1 controls %s[120]. %s",
					ch.Name,
					advice,
				))).Should(Succeed())
				trigger(fail)
				failed := func(g Gomega) {
					stat, err := retrieveStatus(ctx, svcTask.Key)
					g.Expect(err).ToNot(HaveOccurred())
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Program ran too long"))
				}
				Eventually(failed).Should(Succeed())
				second := openHolder(
					ctx,
					ch,
					control.Subject{Name: "Schematic 2"},
					150,
				)
				defer func() { Expect(second.Close()).To(Succeed()) }()
				Consistently(failed, 200*time.Millisecond).Should(Succeed())
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				Eventually(matchBlocked(ctx, svcTask.Key, fmt.Sprintf(
					"Schematic 2 controls %s[150]. %s", ch.Name, advice,
				))).Should(Succeed())
			},
		)

		// holdStored opens a writer named name that controls a new stored channel at
		// authority a.
		holdStored := func(
			ctx SpecContext,
			name string,
			a control.Authority,
		) (channel.Channel, *framer.Writer) {
			GinkgoHelper()
			data := createStored(ctx, "blocked_cmd")
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{data.Key()},
				Start:          telem.Now(),
				Authorities:    []control.Authority{a},
				ControlSubject: named(name),
			}))
			return data, w
		}

		holders := func(ch channel.Channel) func() []string {
			return func() []string {
				var names []string
				for _, s := range framerSvc.ControlStates() {
					if s.Resource == ch.Key() {
						names = append(names, s.Subject.Name)
					}
				}
				return names
			}
		}

		// startFailing starts a task at 200 that writes chs. fail makes the run panic,
		// which writes no status.
		startFailing := func(
			ctx SpecContext,
			chs ...channel.Channel,
		) (key task.Key, t driver.Task, fail func()) {
			GinkgoHelper()
			trig := createVirtualCh(ctx, "blocked_trig", telem.Uint8T)
			var raw strings.Builder
			raw.WriteString("authority 200\n")
			for _, ch := range chs {
				fmt.Fprintf(&raw, "%s -> %s\n", trig.Name, ch.Name)
			}
			var (
				panics   atomic.Bool
				panicked = make(chan struct{})
				once     sync.Once
			)
			key, t = startProgram(
				ctx,
				raw.String(),
				arctask.FactoryConfig{Now: func() telem.TimeStamp {
					if panics.Load() {
						once.Do(func() { close(panicked) })
						panic("clock failed")
					}
					return telem.Now()
				}},
			)
			fail = func() {
				GinkgoHelper()
				panics.Store(true)
				w := openHolder(ctx, trig, named("Trigger"), 255)
				Expect(
					w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
				).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Eventually(panicked).Should(BeClosed())
				panics.Store(false)
			}
			return key, t, fail
		}

		It(
			"Should not warn after a run fails with no status and a waiting writer "+
				"takes control",
			func(ctx SpecContext) {
				data, holder := holdStored(ctx, "Schematic 1", 100)
				defer func() { Expect(holder.Close()).To(Succeed()) }()
				key, t, fail := startFailing(ctx, data)
				Eventually(matchClear(ctx, key)).Should(Succeed())
				fail()
				Eventually(holders(data)).Should(Equal([]string{"Schematic 1"}))
				Consistently(matchClear(ctx, key), 300*time.Millisecond).
					Should(Succeed())
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				Consistently(matchClear(ctx, key), 200*time.Millisecond).
					Should(Succeed())
			},
		)

		It(
			"Should clear a warning that a run left after it failed with no status, "+
				"on a start that is not blocked",
			func(ctx SpecContext) {
				blockedCh, above := holdStored(ctx, "Schematic 1", 250)
				heldCh, below := holdStored(ctx, "Schematic 2", 100)
				key, t, fail := startFailing(ctx, blockedCh, heldCh)
				message := func() string {
					GinkgoHelper()
					return MustSucceed(retrieveStatus(ctx, key)).Message
				}
				Eventually(message).Should(Equal("Writes blocked"))
				fail()
				Eventually(holders(heldCh)).Should(Equal([]string{"Schematic 2"}))
				Expect(message()).To(Equal("Writes blocked"))
				Expect(above.Close()).To(Succeed())
				Expect(below.Close()).To(Succeed())
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				Eventually(matchClear(ctx, key)).Should(Succeed())
				Expect(message()).To(Equal("Started task"))
			},
		)
	})

	Describe("Entry node one-shot", func() {
		It(
			"Should create exactly one status for an untriggered status.set in a stage",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "entry_status_trig", telem.Uint8T)
				name := "entry_status_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import status

					sequence main() {
					    stage report {
					        status.set(key_or_name="%s", message="m", variant="info")
					    }
					}

					%s => main()
				`, name, trig.Name)}

				startText(ctx, prog, "test-entry-status-once")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{trig.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
				).To(BeTrue())

				oneRow := oneStatusRow(ctx, name)
				Eventually(oneRow).Should(Succeed())

				// status.set upserts by name, so a re-fire keeps one row; the
				// range spec below is the sharp duplicate detector.
				for range 3 {
					Expect(
						w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
					).To(BeTrue())
					time.Sleep(20 * time.Millisecond)
				}
				Expect(w.Close()).To(Succeed())
				Consistently(oneRow).Should(Succeed())
			},
		)

		It(
			"Should create exactly one range for an untriggered ranges.create in a stage",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "entry_range_trig", telem.Uint8T)
				name := "entry_range_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import ranges

					sequence main() {
					    stage report {
					        ranges.create(name="%s")
					    }
					}

					%s => main()
				`, name, trig.Name)}

				startText(ctx, prog, "test-entry-range-once")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{trig.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
				).To(BeTrue())

				// Every extra fire creates a new identically-named range, so a
				// stable count of one proves the entry node dispatched once.
				oneRange := func(g Gomega) {
					GinkgoHelper()
					g.Expect(rangerSvc.NewRetrieve().
						Where(ranger.MatchNames(name)).
						Count(ctx, db)).To(Equal(1))
				}
				Eventually(oneRange).Should(Succeed())

				for range 3 {
					Expect(
						w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
					).To(BeTrue())
					time.Sleep(20 * time.Millisecond)
				}
				Expect(w.Close()).To(Succeed())
				Consistently(oneRange).Should(Succeed())
			},
		)

		It("Should name a range from a format string input", func(ctx SpecContext) {
			trig := createVirtualCh(ctx, "fmt_range_trig", telem.Uint8T)
			name := "fmt_range_" + uuid.New().String()[:8]
			prog := arc.Text{Raw: fmt.Sprintf(`
				import ranges

				n := 7
				%s -> ranges.create(name=f"%s {n}")
			`, trig.Name, name)}

			startText(ctx, prog, "test-fmt-range-name")

			time.Sleep(20 * time.Millisecond)
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{trig.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(
				w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
			).To(BeTrue())
			Expect(w.Close()).To(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(rangerSvc.NewRetrieve().
					Where(ranger.MatchNames(name+" 7")).
					Count(ctx, db)).To(Equal(1))
			}).Should(Succeed())
		})

		It(
			"Should name a range from a format string that reads a computed variable in a call",
			func(ctx SpecContext) {
				name := "fmt_call_range_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import (
					    ranges
					    time
					)
					a := "da" + "y"

					true => sequence {
					    key := ranges.create(f"%s ({time.format(time.now(), a)})")
					    time.wait(5s)
					}
				`, name)}

				startText(ctx, prog, "test-fmt-call-range-name")

				Eventually(func(g Gomega) {
					g.Expect(rangerSvc.NewRetrieve().
						Where(ranger.MatchNames(name+" (day)")).
						Count(ctx, db)).To(Equal(1))
				}).Should(Succeed())
			},
		)
	})

	Describe("Routing entry host calls", func() {
		It(
			"Should fire a bare status.set routing entry once per truthy mark",
			func(ctx SpecContext) {
				data := createVirtualCh(ctx, "route_status_data", telem.BooleanT)
				out := createVirtualCh(ctx, "route_status_out", telem.StringT)
				name := "press_high_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import status

					%s -> select() -> {
					    true: status.set(
					        key_or_name="%s",
					        message="tank pressure above limit",
					        variant="warning"
					    ) -> %s
					}
				`, data.Name, name, out.Name)}

				startText(ctx, prog, "test-route-status-bare")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{data.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())

				expectOneRowAfterFalsy(ctx, w, name, data.Key())
			},
		)

		It(
			"Should fire a status.set routing entry into a variable once per truthy mark",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "route_status_var_trig", telem.Uint8T)
				data := createVirtualCh(ctx, "route_status_var_data", telem.BooleanT)
				name := "press_high_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import status

					sequence main() {
					    stage watch {
					        v str := ""
					        %s -> select() -> {
					            true: status.set(
					                key_or_name="%s",
					                message="tank pressure above limit",
					                variant="warning"
					            ) -> v
					        }
					    }
					}

					%s => main()
				`, data.Name, name, trig.Name)}

				startText(ctx, prog, "test-route-status-var")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{trig.Key(), data.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
				).To(BeTrue())
				time.Sleep(20 * time.Millisecond)
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())

				expectOneRowAfterFalsy(ctx, w, name, data.Key())
			},
		)

		It(
			"Should fire a status.set routing entry into a channel alias once per truthy mark",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "route_status_alias_trig", telem.Uint8T)
				data := createVirtualCh(ctx, "route_status_alias_data", telem.BooleanT)
				out := createVirtualCh(ctx, "route_status_alias_out", telem.StringT)
				name := "press_high_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import status

					sequence main() {
					    stage watch {
					        sink := %s
					        %s -> select() -> {
					            true: status.set(
					                key_or_name="%s",
					                message="tank pressure above limit",
					                variant="warning"
					            ) -> sink
					        }
					    }
					}

					%s => main()
				`, out.Name, data.Name, name, trig.Name)}

				startText(ctx, prog, "test-route-status-alias")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{trig.Key(), data.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
				).To(BeTrue())
				time.Sleep(20 * time.Millisecond)
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())

				expectOneRowAfterFalsy(ctx, w, name, data.Key())
			},
		)

		It(
			"Should fire a bare ranges.create routing entry once per truthy mark",
			func(ctx SpecContext) {
				data := createVirtualCh(ctx, "route_range_data", telem.BooleanT)
				out := createVirtualCh(ctx, "route_range_out", telem.StringT)
				name := "overpressure_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import ranges

					%s -> select() -> {
					    true: ranges.create(name="%s") -> %s
					}
				`, data.Name, name, out.Name)}

				startText(ctx, prog, "test-route-range-bare")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{data.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				rangeCount := func(want int) func(g Gomega) {
					return func(g Gomega) {
						g.Expect(rangerSvc.NewRetrieve().
							Where(ranger.MatchNames(name)).
							Count(ctx, db)).To(Equal(want))
					}
				}

				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())
				Eventually(rangeCount(1)).Should(Succeed())

				// Falsy samples pick the absent false branch: no re-fire.
				for range 2 {
					Expect(
						w.Write(
							frame.NewUnary(data.Key(), telem.NewSeriesV(false)),
						),
					).To(BeTrue())
					time.Sleep(20 * time.Millisecond)
				}
				Consistently(rangeCount(1)).Should(Succeed())

				// A fresh truthy mark fires the entry again: per-trigger, not
				// per-activation.
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Eventually(rangeCount(2)).Should(Succeed())
			},
		)

		It(
			"Should fire a ranges.create routing entry into a variable once per truthy mark",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "route_range_var_trig", telem.Uint8T)
				data := createVirtualCh(ctx, "route_range_var_data", telem.BooleanT)
				name := "overpressure_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import ranges

					sequence main() {
					    stage watch {
					        v str := ""
					        %s -> select() -> {
					            true: ranges.create(name="%s") -> v
					        }
					    }
					}

					%s => main()
				`, data.Name, name, trig.Name)}

				startText(ctx, prog, "test-route-range-var")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{trig.Key(), data.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				rangeCount := func(want int) func(g Gomega) {
					return func(g Gomega) {
						g.Expect(rangerSvc.NewRetrieve().
							Where(ranger.MatchNames(name)).
							Count(ctx, db)).To(Equal(want))
					}
				}

				Expect(
					w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
				).To(BeTrue())
				time.Sleep(20 * time.Millisecond)
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())
				Eventually(rangeCount(1)).Should(Succeed())

				// Falsy samples pick the absent false branch: no re-fire.
				for range 2 {
					Expect(
						w.Write(
							frame.NewUnary(data.Key(), telem.NewSeriesV(false)),
						),
					).To(BeTrue())
					time.Sleep(20 * time.Millisecond)
				}
				Consistently(rangeCount(1)).Should(Succeed())

				// A fresh truthy mark fires the entry again: per-trigger, not
				// per-activation.
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Eventually(rangeCount(2)).Should(Succeed())
			},
		)

		It(
			"Should fire a ranges.create routing entry into a channel alias once per truthy mark",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "route_range_alias_trig", telem.Uint8T)
				data := createVirtualCh(ctx, "route_range_alias_data", telem.BooleanT)
				out := createVirtualCh(ctx, "route_range_alias_out", telem.StringT)
				name := "overpressure_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import ranges

					sequence main() {
					    stage watch {
					        sink := %s
					        %s -> select() -> {
					            true: ranges.create(name="%s") -> sink
					        }
					    }
					}

					%s => main()
				`, out.Name, data.Name, name, trig.Name)}

				startText(ctx, prog, "test-route-range-alias")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{trig.Key(), data.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				rangeCount := func(want int) func(g Gomega) {
					return func(g Gomega) {
						g.Expect(rangerSvc.NewRetrieve().
							Where(ranger.MatchNames(name)).
							Count(ctx, db)).To(Equal(want))
					}
				}

				Expect(
					w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
				).To(BeTrue())
				time.Sleep(20 * time.Millisecond)
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())
				Eventually(rangeCount(1)).Should(Succeed())

				// Falsy samples pick the absent false branch: no re-fire.
				for range 2 {
					Expect(
						w.Write(
							frame.NewUnary(data.Key(), telem.NewSeriesV(false)),
						),
					).To(BeTrue())
					time.Sleep(20 * time.Millisecond)
				}
				Consistently(rangeCount(1)).Should(Succeed())

				// A fresh truthy mark fires the entry again: per-trigger, not
				// per-activation.
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Eventually(rangeCount(2)).Should(Succeed())
			},
		)
		It(
			"Should write the created range key to a channel sink",
			func(ctx SpecContext) {
				data := createVirtualCh(ctx, "route_range_val_data", telem.BooleanT)
				out := createVirtualCh(ctx, "route_range_val_out", telem.StringT)
				name := "overpressure_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import ranges

					%s -> select() -> {
					    true: ranges.create(name="%s") -> %s
					}
				`, data.Name, name, out.Name)}

				responses, closeStreamer := openTestStreamer(
					ctx, channel.Keys{out.Key()}, 10,
				)
				defer closeStreamer()
				time.Sleep(10 * time.Millisecond)

				startText(ctx, prog, "test-route-range-val-chan")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{data.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())

				var rng ranger.Range
				Eventually(func(g Gomega) {
					g.Expect(rangerSvc.NewRetrieve().
						Where(ranger.MatchNames(name)).
						Entry(&rng).Exec(ctx, db)).To(Succeed())
				}).Should(Succeed())
				expected := rng.Key.String()

				found := false
				for !found {
					var fr framer.StreamerResponse
					Eventually(responses).Should(Receive(&fr))
					for _, ser := range fr.Frame.Get(out.Key()).Series {
						for _, v := range ser.Unmarshal[string]() {
							found = found || v == expected
						}
					}
				}
				Expect(w.Close()).To(Succeed())
			},
		)

		It(
			"Should write the created range key to a variable sink",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "route_range_val_trig", telem.Uint8T)
				data := createVirtualCh(ctx, "route_range_val_data", telem.BooleanT)
				probe := createVirtualCh(ctx, "route_range_val_probe", telem.StringT)
				name := "overpressure_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import ranges

					sequence main() {
					    stage watch {
					        v str := ""
					        %s -> select() -> {
					            true: ranges.create(name="%s") -> v
					        }
					        v -> %s
					    }
					}

					%s => main()
				`, data.Name, name, probe.Name, trig.Name)}

				responses, closeStreamer := openTestStreamer(
					ctx, channel.Keys{probe.Key()}, 10,
				)
				defer closeStreamer()
				time.Sleep(10 * time.Millisecond)

				startText(ctx, prog, "test-route-range-val-var")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{trig.Key(), data.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
				).To(BeTrue())
				time.Sleep(20 * time.Millisecond)
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())

				var rng ranger.Range
				Eventually(func(g Gomega) {
					g.Expect(rangerSvc.NewRetrieve().
						Where(ranger.MatchNames(name)).
						Entry(&rng).Exec(ctx, db)).To(Succeed())
				}).Should(Succeed())
				expected := rng.Key.String()

				found := false
				for !found {
					var fr framer.StreamerResponse
					Eventually(responses).Should(Receive(&fr))
					for _, ser := range fr.Frame.Get(probe.Key()).Series {
						for _, v := range ser.Unmarshal[string]() {
							found = found || v == expected
						}
					}
				}
				Expect(w.Close()).To(Succeed())
			},
		)

		It(
			"Should write the key of a range created by a computed initializer",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "computed_range_trig", telem.Uint8T)
				out := createVirtualCh(ctx, "computed_range_out", telem.StringT)
				name := "computed_range_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import ranges

					sequence main() {
					    key := ranges.create("%s")
					    key -> %s
					}

					%s => main()
				`, name, out.Name, trig.Name)}

				responses, closeStreamer := openTestStreamer(
					ctx, channel.Keys{out.Key()}, 10,
				)
				defer closeStreamer()
				time.Sleep(10 * time.Millisecond)

				startText(ctx, prog, "test-computed-range-key")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{trig.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
				).To(BeTrue())

				var rng ranger.Range
				Eventually(func(g Gomega) {
					g.Expect(rangerSvc.NewRetrieve().
						Where(ranger.MatchNames(name)).
						Entry(&rng).Exec(ctx, db)).To(Succeed())
				}).Should(Succeed())
				expected := rng.Key.String()

				found := false
				for !found {
					var fr framer.StreamerResponse
					Eventually(responses).Should(Receive(&fr))
					for _, ser := range fr.Frame.Get(out.Key()).Series {
						for _, v := range ser.Unmarshal[string]() {
							found = found || v == expected
						}
					}
				}
				Expect(w.Close()).To(Succeed())
			},
		)

		It(
			"Should write the created range key to a channel alias sink",
			func(ctx SpecContext) {
				trig := createVirtualCh(ctx, "route_range_val_trig", telem.Uint8T)
				data := createVirtualCh(ctx, "route_range_val_data", telem.BooleanT)
				out := createVirtualCh(ctx, "route_range_val_out", telem.StringT)
				name := "overpressure_" + uuid.New().String()[:8]
				prog := arc.Text{Raw: fmt.Sprintf(`
					import ranges

					sequence main() {
					    stage watch {
					        sink := %s
					        %s -> select() -> {
					            true: ranges.create(name="%s") -> sink
					        }
					    }
					}

					%s => main()
				`, out.Name, data.Name, name, trig.Name)}

				responses, closeStreamer := openTestStreamer(
					ctx, channel.Keys{out.Key()}, 10,
				)
				defer closeStreamer()
				time.Sleep(10 * time.Millisecond)

				startText(ctx, prog, "test-route-range-val-alias")

				time.Sleep(20 * time.Millisecond)
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{trig.Key(), data.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(frame.NewUnary(trig.Key(), telem.NewSeriesV[uint8](1))),
				).To(BeTrue())
				time.Sleep(20 * time.Millisecond)
				Expect(
					w.Write(frame.NewUnary(data.Key(), telem.NewSeriesV(true))),
				).To(BeTrue())

				var rng ranger.Range
				Eventually(func(g Gomega) {
					g.Expect(rangerSvc.NewRetrieve().
						Where(ranger.MatchNames(name)).
						Entry(&rng).Exec(ctx, db)).To(Succeed())
				}).Should(Succeed())
				expected := rng.Key.String()

				found := false
				for !found {
					var fr framer.StreamerResponse
					Eventually(responses).Should(Receive(&fr))
					for _, ser := range fr.Frame.Get(out.Key()).Series {
						for _, v := range ser.Unmarshal[string]() {
							found = found || v == expected
						}
					}
				}
				Expect(w.Close()).To(Succeed())
			},
		)
	})

	Describe("Status Reporting", func() {
		It(
			"Should set a task-level warning when status.set matches multiple statuses by name",
			func(ctx SpecContext) {
				ch := &channel.Channel{
					Name:     "report_trigger",
					Virtual:  true,
					DataType: telem.Float32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())

				dupName := "dup_alarm_" + uuid.New().String()[:8]
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := statusSvc.NewWriter(tx)
					if err := w.Set(ctx, &status.Status[any]{
						Key:     uuid.New().String(),
						Name:    dupName,
						Variant: status.VariantInfo,
						Message: "first",
						Time:    telem.Now(),
					}); err != nil {
						return err
					}
					return w.Set(ctx, &status.Status[any]{
						Key:     uuid.New().String(),
						Name:    dupName,
						Variant: status.VariantInfo,
						Message: "second",
						Time:    telem.Now(),
					})
				})).To(Succeed())

				reportNodes, reportConfigs := buildGraphNodes(
					graphNodeSpec{
						key: "on",
						typ: "on",
						cfg: map[string]any{"channel": ch.Key()},
					},
					graphNodeSpec{
						key: "status_set",
						typ: "status.set",
						cfg: map[string]any{
							"key_or_name": dupName,
							"message":     "ping",
							"variant":     "success",
						},
					},
				)
				reportGraph := graph.Graph{
					Nodes:  reportNodes,
					Inputs: reportConfigs,
					Edges: graph.Edges{
						{
							Source: ir.Handle{Node: "on", Param: ir.DefaultOutputParam},
							Target: ir.Handle{
								Node:  "status_set",
								Param: ir.DefaultOutputParam,
							},
						},
					},
				}

				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-status-report",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(
					newGraphFactory(reportGraph).ConfigureTask(ctx, svcTask, "cmd-1"),
				)
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

				time.Sleep(20 * time.Millisecond)
				fw := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{ch.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					fw.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV[float32](1))),
				).To(BeTrue())
				Expect(fw.Close()).To(Succeed())

				Eventually(func(g Gomega) {
					var stat task.Status
					g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					g.Expect(stat.Variant).To(BeEquivalentTo("warning"))
					g.Expect(stat.Name).To(Equal("test-status-report"))
					g.Expect(stat.Message).To(Equal("Found duplicate status names"))
					g.Expect(stat.Description).To(HavePrefix(
						fmt.Sprintf("Several statuses are named %q.", dupName),
					))
				}).Should(Succeed())
			},
		)
	})

	Describe("Interval Timing", func() {
		It("Should fire intervals without any streaming data", func(ctx SpecContext) {
			dataCh := createStored(ctx, "interval_data")

			prog := arc.Text{
				Raw: fmt.Sprintf(`
					func output() {
						%s = 42.0
					}
					interval(period=50ms) -> output()
				`, dataCh.Name),
			}

			responses, closeStreamer := openTestStreamer(
				ctx,
				channel.Keys{dataCh.Key()},
				2,
			)
			defer closeStreamer()
			time.Sleep(10 * time.Millisecond)

			t := newTask(ctx, newTextFactory(ctx, prog))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

			var fr framer.StreamerResponse
			Eventually(responses).Should(Receive(&fr))
			Expect(fr.Frame.Get(dataCh.Key()).Len()).To(BeEquivalentTo(1))
			Expect(
				fr.Frame.Get(dataCh.Key()).Series[0].ValueAt[uint8](0),
			).To(Equal(uint8(42)))

			Eventually(responses).Should(Receive(&fr))
			Expect(
				fr.Frame.Get(dataCh.Key()).Series[0].ValueAt[uint8](0),
			).To(Equal(uint8(42)))

			Eventually(responses).Should(Receive(&fr))
			Expect(
				fr.Frame.Get(dataCh.Key()).Series[0].ValueAt[uint8](0),
			).To(Equal(uint8(42)))
		})

		DescribeTable("Should fire intervals at every performance level",
			func(ctx SpecContext, performance arctask.Performance) {
				outputCh := createVirtualCh(ctx, "performance", telem.Uint8T)
				prog := arc.Text{Raw: fmt.Sprintf(`
					func output() {
						%s = 1
					}
					interval(period=10ms) -> output()
				`, outputCh.Name)}
				responses, closeStreamer := openTestStreamer(
					ctx,
					channel.Keys{outputCh.Key()},
					3,
				)
				defer closeStreamer()
				svcTask := task.Task{
					Key:  uuid.New(),
					Name: "performance-task",
					Type: arctask.Type,
					Rack: new(testRack),
					Config: configToMap(arctask.Config{
						ArcKey:      uuid.New(),
						Performance: performance,
					}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(
					newTextFactory(ctx, prog).ConfigureTask(ctx, svcTask, "cmd-1"),
				)
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				for range 3 {
					Eventually(responses).Should(Receive())
				}
			},
			Entry("auto", arctask.PerformanceAuto),
			Entry("low", arctask.PerformanceLow),
			Entry("medium", arctask.PerformanceMedium),
			Entry("high", arctask.PerformanceHigh),
		)

		It("Should stamp wall-clock times for interval -> channel flows",
			func(ctx SpecContext) {
				dataCh := createStored(ctx, "timer_wall_data")

				prog := arc.Text{Raw: fmt.Sprintf(
					"interval(period=50ms) -> %s\n", dataCh.Name,
				)}
				responses, closeStreamer := openTestStreamer(
					ctx, channel.Keys{dataCh.Key()}, 10,
				)
				defer closeStreamer()

				wallStart := telem.Now()
				t := newTask(ctx, newTextFactory(ctx, prog))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())

				var streamed []telem.TimeStamp
				for len(streamed) < 3 {
					var fr framer.StreamerResponse
					Eventually(responses).Should(Receive(&fr))
					streamed = append(streamed, stampsOf(fr.Frame, dataCh.Key())...)
				}
				for _, ts := range streamed {
					Expect(ts).To(BeNumerically(">=", wallStart))
				}
				Expect(t.Stop(ctx)).To(Succeed())

				_, persisted := readStored(ctx, dataCh)
				Expect(len(persisted)).To(BeNumerically(">=", 3))
				for _, ts := range persisted {
					Expect(ts).To(BeNumerically(">=", wallStart))
				}
			})

		Describe("Input stamps from several channels into one", func() {
			const flows = "SRC_1 -> OUT\nSRC_2 -> OUT\nSRC_3 -> OUT"
			// forward starts program, which writes SRC_1, SRC_2, and so on to OUT. Then
			// it writes 1, 2, and so on to these channels at stamps, one after the
			// other. It waits for the output of each of the first passed writes.
			forward := func(
				ctx SpecContext,
				program string,
				passed int,
				stamps ...telem.TimeStamp,
			) (t driver.Task, svcTask task.Task, out channel.Channel) {
				GinkgoHelper()
				out = createStored(ctx, "forward_out")
				responses, closeStreamer := openTestStreamer(
					ctx, channel.Keys{out.Key()}, len(stamps),
				)
				DeferCleanup(closeStreamer)
				names := make([]string, 0, 2+2*len(stamps))
				names = append(names, "OUT", out.Name)
				writers := make([]*framer.Writer, len(stamps))
				keys := make([]channel.Keys, len(stamps))
				for i, stamp := range stamps {
					src := createStored(ctx, "forward_src")
					names = append(names, fmt.Sprintf("SRC_%d", i+1), src.Name)
					writers[i], keys[i] = openTimed(ctx, framer.WriterConfig{
						Keys: channel.Keys{src.Key()}, Start: stamp,
					})
					DeferClose(writers[i])
				}
				svcTask = task.Task{
					Key:    uuid.New(),
					Name:   "test-forward",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				raw := strings.NewReplacer(names...).Replace(program)
				t = MustSucceed(newTextFactory(ctx, arc.Text{Raw: raw}).
					ConfigureTask(ctx, svcTask, "cmd-1"))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				for i, stamp := range stamps {
					Expect(writers[i].Write(frame.NewMulti(keys[i], []telem.Series{
						telem.NewSeriesV(stamp),
						telem.NewSeriesV(uint8(i + 1)),
					}))).To(BeTrue())
					if i < passed {
						Eventually(responses).Should(Receive())
					}
				}
				return t, svcTask, out
			}

			It(
				"Should store each repeat 1ns after the one before",
				func(ctx SpecContext) {
					stamp := telem.Now()
					t, _, out := forward(ctx, flows, 3, stamp, stamp, stamp)
					Expect(t.Stop(ctx)).To(Succeed())
					values, stamps := readStored(ctx, out)
					Expect(values).To(Equal([]uint8{1, 2, 3}))
					Expect(
						stamps,
					).To(Equal([]telem.TimeStamp{stamp, stamp + 1, stamp + 2}))
				},
			)

			It(
				"Should store a stamp below the time of a function's write after it",
				func(ctx SpecContext) {
					stamp := telem.Now()
					t, _, out := forward(
						ctx,
						"func f() {x u8} {\n\tOUT = x\n}\nSRC_1 -> f()\nSRC_2 -> OUT",
						2, stamp, stamp-telem.SecondTS,
					)
					Expect(t.Stop(ctx)).To(Succeed())
					values, stamps := readStored(ctx, out)
					Expect(values).To(Equal([]uint8{1, 2}))
					Expect(stamps).To(HaveLen(2))
					Expect(stamps[0]).To(BeNumerically(">=", stamp))
					Expect(stamps[1]).To(Equal(stamps[0] + 1))
				},
			)

			It(
				"Should store a late stamp after two that the clock gave in one cycle",
				func(ctx SpecContext) {
					first := createVirtualCh(ctx, "forward_first", telem.Uint8T)
					second := createVirtualCh(ctx, "forward_second", telem.Uint8T)
					src := createStored(ctx, "forward_late")
					t, _, out := forward(
						ctx,
						first.Name+" -> OUT\n"+second.Name+" -> OUT\n"+
							src.Name+" -> OUT",
						0,
					)
					responses, closeStreamer := openTestStreamer(
						ctx, channel.Keys{out.Key()}, 2,
					)
					DeferCleanup(closeStreamer)
					commandKeys := channel.Keys{first.Key(), second.Key()}
					commands := MustOpen(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           commandKeys,
						Start:          telem.Now(),
						ControlSubject: testSubject,
					}))
					Expect(commands.Write(frame.NewMulti(commandKeys, []telem.Series{
						telem.NewSeriesV[uint8](1),
						telem.NewSeriesV[uint8](1),
					}))).To(BeTrue())
					Eventually(responses).Should(Receive())
					late := telem.Now() - telem.SecondTS
					sensor, srcKeys := openTimed(ctx, framer.WriterConfig{
						Keys: channel.Keys{src.Key()}, Start: late,
					})
					DeferClose(sensor)
					Expect(sensor.Write(frame.NewMulti(srcKeys, []telem.Series{
						telem.NewSeriesV(late),
						telem.NewSeriesV[uint8](3),
					}))).To(BeTrue())
					Eventually(responses).Should(Receive())
					Expect(t.Stop(ctx)).To(Succeed())
					values, stamps := readStored(ctx, out)
					Expect(values).To(Equal([]uint8{1, 1, 3}))
					Expect(stamps).To(HaveLen(3))
					Expect(stamps[0]).To(BeNumerically(">", late))
					Expect(stamps[1:]).To(Equal([]telem.TimeStamp{
						stamps[0] + 1, stamps[0] + 2,
					}))
				},
			)

			It(
				"Should keep its clock when a device ahead of it repeats a time",
				func(ctx SpecContext) {
					stamp := telem.Now()
					ahead := stamp + 5*telem.SecondTS
					other := createStored(ctx, "forward_other")
					responses, closeStreamer := openTestStreamer(
						ctx, channel.Keys{other.Key()}, 1,
					)
					DeferCleanup(closeStreamer)
					t, _, out := forward(
						ctx,
						"func f() {x u8} {\n\t"+other.Name+" = x\n}\n"+
							"SRC_1 -> OUT\nSRC_2 -> OUT\nSRC_3 -> f()",
						2, ahead, ahead, stamp,
					)
					Eventually(responses).Should(Receive())
					Expect(t.Stop(ctx)).To(Succeed())
					_, stamps := readStored(ctx, out)
					Expect(stamps).To(Equal([]telem.TimeStamp{ahead, ahead + 1}))
					values, stamps := readStored(ctx, other)
					Expect(values).To(Equal([]uint8{3}))
					Expect(stamps).To(HaveLen(1))
					Expect(stamps[0]).To(BeNumerically(">=", stamp))
					Expect(stamps[0]).To(BeNumerically("<", ahead))
				},
			)

			It(
				"Should leave out a stamp that falls below the last one, with a warning",
				func(ctx SpecContext) {
					stamp := telem.Now()
					t, svcTask, out := forward(
						ctx,
						flows,
						2,
						stamp,
						stamp,
						stamp-1,
					)
					Eventually(func(g Gomega) {
						var stat task.Status
						g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
							Where(status.MatchOwners[task.StatusDetails](
								svcTask.ResourceID(),
							)).
							Entry(&stat).Exec(ctx, db)).To(Succeed())
						g.Expect(stat.Variant).To(Equal(status.VariantWarning))
						g.Expect(stat.Details.Running).To(BeTrue())
						g.Expect(stat.Message).To(Equal("Core left out samples"))
						g.Expect(stat.Description).
							To(ContainSubstring(out.Name + " (1)"))
					}).Should(Succeed())
					Expect(t.Stop(ctx)).To(Succeed())
					values, stamps := readStored(ctx, out)
					Expect(values).To(Equal([]uint8{1, 2}))
					Expect(stamps).To(Equal([]telem.TimeStamp{stamp, stamp + 1}))
				},
			)
		})

		Describe("Samples that the Core refuses for their time", func() {
			// sample is one sample of a sensor.
			type sample struct {
				stamp telem.TimeStamp
				value uint8
			}
			// openSensors opens a writer of sensors and their indexes from start. Each
			// call of the returned function writes one frame with a sample of each.
			openSensors := func(
				ctx SpecContext,
				start telem.TimeStamp,
				sensors ...channel.Channel,
			) func(...sample) {
				GinkgoHelper()
				w, keys := openTimed(ctx, framer.WriterConfig{
					Keys: channel.KeysFromChannels(sensors), Start: start,
				})
				DeferClose(w)
				return func(samples ...sample) {
					GinkgoHelper()
					series := make([]telem.Series, 0, 2*len(samples))
					for _, s := range samples {
						series = append(
							series,
							telem.NewSeriesV(s.stamp),
							telem.NewSeriesV(s.value),
						)
					}
					Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
				}
			}
			// streamValves streams valves. The returned function waits until valve gets
			// value.
			streamValves := func(
				ctx SpecContext,
				valves ...channel.Channel,
			) func(valve channel.Channel, value uint8) {
				GinkgoHelper()
				responses, closeStreamer := openTestStreamer(
					ctx, channel.KeysFromChannels(valves), 4,
				)
				DeferCleanup(closeStreamer)
				return func(valve channel.Channel, value uint8) {
					GinkgoHelper()
					Eventually(responses).Should(Receive(WithTransform(
						func(res framer.StreamerResponse) (values []uint8) {
							for _, s := range res.Frame.Get(valve.Key()).Series {
								values = append(values, s.Unmarshal[uint8]()...)
							}
							return values
						},
						ContainElement(value),
					)))
				}
			}
			retrieveStatus := func(ctx SpecContext, t task.Task) (stat task.Status) {
				GinkgoHelper()
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				return stat
			}
			running := func(ctx SpecContext, t task.Task) bool {
				GinkgoHelper()
				return retrieveStatus(ctx, t).Details.Running
			}
			// matchWarning matches when the status of t is a warning, and t goes on.
			matchWarning := func(ctx SpecContext, t task.Task) func(Gomega) {
				return func(g Gomega) {
					stat := retrieveStatus(ctx, t)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Details.Running).To(BeTrue())
				}
			}

			// asText and asBlocks return an automation that sends each sample of first
			// and second to valve.
			asText := func(
				ctx context.Context,
				first, second, valve channel.Channel,
			) driver.Factory {
				GinkgoHelper()
				return newTextFactory(ctx, arc.Text{Raw: fmt.Sprintf(
					"%s -> %s\n%s -> %s\n",
					first.Name, valve.Name, second.Name, valve.Name,
				)})
			}
			asBlocks := func(
				_ context.Context,
				first, second, valve channel.Channel,
			) driver.Factory {
				GinkgoHelper()
				node := func(key, typ string, ch channel.Channel) graphNodeSpec {
					return graphNodeSpec{
						key: key, typ: typ, cfg: map[string]any{"channel": ch.Key()},
					}
				}
				edge := func(source, target string) graph.Edge {
					return graph.Edge{
						Source: ir.Handle{Node: source, Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: target, Param: ir.DefaultInputParam},
					}
				}
				nodes, inputs := buildGraphNodes(
					node("first", "on", first), node("first_write", "write", valve),
					node("second", "on", second), node("second_write", "write", valve),
				)
				return newGraphFactory(graph.Graph{
					Nodes:  nodes,
					Inputs: inputs,
					Edges: graph.Edges{
						edge("first", "first_write"), edge("second", "second_write"),
					},
				})
			}

			DescribeTable("Should go on, and send the next sample", func(
				ctx SpecContext,
				automation func(
					ctx context.Context,
					first, second, valve channel.Channel,
				) driver.Factory,
			) {
				valve := createStored(ctx, "refused_valve")
				first := createStored(ctx, "refused_first")
				second := createStored(ctx, "refused_second")
				receive := streamValves(ctx, valve)
				t := startWith(
					ctx,
					automation(ctx, first, second, valve),
					"test-refused",
				)
				stamp := telem.Now()
				older := stamp.Add(-2 * telem.Millisecond)
				later := stamp.Add(10 * telem.Second)
				writeFirst := openSensors(ctx, stamp, first)
				writeSecond := openSensors(ctx, older, second)
				writeFirst(sample{stamp, 1})
				receive(valve, 1)
				writeSecond(sample{older, 2})
				writeSecond(sample{later, 3})
				receive(valve, 3)
				Eventually(matchWarning(ctx, t)).Should(Succeed())
				Eventually(func(g Gomega) {
					values, stamps := readStored(ctx, valve)
					g.Expect(values).To(Equal([]uint8{1, 3}))
					g.Expect(stamps).To(Equal([]telem.TimeStamp{stamp, later}))
				}).Should(Succeed())
			},
				Entry("of an automation in text", asText),
				Entry("of an automation in blocks", asBlocks),
			)

			DescribeTable(
				"Should store and send the samples after a click that is newer than one",
				func(ctx SpecContext, age telem.TimeSpan, stored []uint8) {
					valve := createStored(ctx, "refused_valve")
					sensor := createStored(ctx, "refused_sensor")
					receive := streamValves(ctx, valve)
					t := startText(ctx, arc.Text{Raw: fmt.Sprintf(
						"authority 100\n%s -> %s\n", sensor.Name, valve.Name,
					)}, "test-refused-click")
					click := telem.Now()
					before := click.Add(-telem.Second)
					later := click.Add(10 * telem.Second)
					write := openSensors(ctx, before, sensor)
					write(sample{before, 1})
					receive(valve, 1)
					person, keys := openTimed(ctx, framer.WriterConfig{
						Keys:        channel.Keys{valve.Key()},
						Start:       click,
						Authorities: []control.Authority{200},
						ControlSubject: control.Subject{
							Name: "Schematic",
						},
					})
					Expect(person.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesV(click),
						telem.NewSeriesV[uint8](9),
					}))).To(BeTrue())
					receive(valve, 9)
					Expect(person.Close()).To(Succeed())
					write(sample{click.Add(-age), 2})
					write(sample{later, 3})
					receive(valve, 3)
					write(sample{later.Add(telem.Second), 4})
					receive(valve, 4)
					Expect(running(ctx, t)).To(BeTrue())
					Eventually(func(g Gomega) {
						values, _ := readStored(ctx, valve)
						g.Expect(values).To(Equal(stored))
					}).Should(Succeed())
				},
				Entry(
					"at the stamp of the click",
					telem.TimeSpanZero, []uint8{1, 9, 3, 4},
				),
				Entry(
					"in the gap before the click",
					telem.Millisecond, []uint8{1, 2, 9, 3, 4},
				),
			)

			It(
				"Should count the samples in one warning a second",
				func(ctx SpecContext) {
					valve := createStored(ctx, "refused_valve")
					first := createStored(ctx, "refused_first")
					second := createStored(ctx, "refused_second")
					receive := streamValves(ctx, valve)
					t := startText(ctx, arc.Text{Raw: fmt.Sprintf(
						"%s -> %s\n%s -> %s\n",
						first.Name, valve.Name, second.Name, valve.Name,
					)}, "test-refused-count")
					stamp := telem.Now()
					openSensors(ctx, stamp, first)(sample{stamp, 1})
					receive(valve, 1)
					var (
						older  = stamp.Add(-telem.Second)
						write  = openSensors(ctx, older, second)
						start  = time.Now()
						warned = make(set.Set[string])
					)
					for i := range 50 {
						write(sample{older + telem.TimeStamp(i), 2})
					}
					Eventually(func() string {
						stat := retrieveStatus(ctx, t)
						if stat.Variant == status.VariantWarning {
							warned.Add(stat.Description)
						}
						return stat.Description
					}, 10*time.Second, 5*time.Millisecond).
						Should(ContainSubstring(valve.Name + " (50)"))
					most := int(time.Since(start)/time.Second) + 2
					Expect(len(warned)).To(BeNumerically("<=", most))
				},
			)

			It(
				"Should store and send the newest sample of a cycle that also has a late "+
					"one",
				func(ctx SpecContext) {
					valve := createStored(ctx, "refused_valve")
					before := createStored(ctx, "refused_before")
					first := createStored(ctx, "refused_first")
					second := createStored(ctx, "refused_second")
					receive := streamValves(ctx, valve)
					t := startText(ctx, arc.Text{Raw: fmt.Sprintf(
						"%s -> %s\n%s -> %s\n%s -> %s\n",
						before.Name, valve.Name,
						first.Name, valve.Name,
						second.Name, valve.Name,
					)}, "test-refused-newest")
					stamp := telem.Now()
					older := stamp.Add(-2 * telem.Millisecond)
					newer := stamp.Add(2 * telem.Millisecond)
					openSensors(ctx, stamp, before)(sample{stamp, 1})
					receive(valve, 1)
					// One frame gives the Arc both samples in one cycle, which it sends
					// in the order of their time.
					writeBoth := openSensors(ctx, older, first, second)
					writeBoth(sample{newer, 2}, sample{older, 3})
					receive(valve, 2)
					Eventually(matchWarning(ctx, t)).Should(Succeed())
					Eventually(func(g Gomega) {
						values, stamps := readStored(ctx, valve)
						g.Expect(values).To(Equal([]uint8{1, 2}))
						g.Expect(stamps).To(Equal([]telem.TimeStamp{stamp, newer}))
					}).Should(Succeed())
				},
			)

			It(
				"Should store and send the commands of the other valves of a cycle",
				func(ctx SpecContext) {
					var sensors, valves [3]channel.Channel
					names := make([]string, 0, 2*len(valves)+2)
					for i := range valves {
						valves[i] = createStored(ctx, "refused_valve")
						sensors[i] = createStored(ctx, "refused_sensor")
						names = append(names, sensors[i].Name, valves[i].Name)
					}
					first := createStored(ctx, "refused_first")
					names = append(names, first.Name, valves[1].Name)
					receive := streamValves(ctx, valves[:]...)
					t := startText(ctx, arc.Text{Raw: fmt.Sprintf(
						strings.Repeat("%s -> %s\n", 4), lo.ToAnySlice(names)...,
					)}, "test-refused-cycle")
					stamp := telem.Now()
					older := stamp.Add(-2 * telem.Millisecond)
					writeFirst := openSensors(ctx, stamp, first)
					// One frame gives the Arc all three samples in one cycle.
					writeAll := openSensors(ctx, older, sensors[:]...)
					writeFirst(sample{stamp, 1})
					receive(valves[1], 1)
					writeAll(sample{stamp, 2}, sample{older, 3}, sample{stamp, 4})
					receive(valves[0], 2)
					Eventually(matchWarning(ctx, t)).Should(Succeed())
					Eventually(func(g Gomega) {
						for i, want := range []uint8{2, 1, 4} {
							values, _ := readStored(ctx, valves[i])
							g.Expect(values).To(Equal([]uint8{want}))
						}
					}).Should(Succeed())
				},
			)

			It(
				"Should store and not send a command that is old, send the next one, and "+
					"keep the old one in the warning after a late one",
				func(ctx SpecContext) {
					valve := createStored(ctx, "old_valve")
					sensor := createStored(ctx, "old_sensor")
					repeat := createStored(ctx, "old_repeat")
					receive := streamValves(ctx, valve)
					// The Core counts a command from the future at its arrival, and its
					// clock can be behind telem.Now on Windows.
					click := telem.Now().Add(-telem.Second)
					person, keys := openTimed(ctx, framer.WriterConfig{
						Keys: channel.Keys{valve.Key()}, Start: click,
					})
					Expect(person.Write(frame.NewMulti(
						keys,
						[]telem.Series{
							telem.NewSeriesV(click),
							telem.NewSeriesV[uint8](1),
						},
					))).To(BeTrue())
					Expect(person.Close()).To(Succeed())
					receive(valve, 1)
					t := startWith(ctx, newTextFactory(
						ctx,
						arc.Text{Raw: fmt.Sprintf(
							"%s -> %s\n%s -> %s\n",
							sensor.Name, valve.Name,
							repeat.Name, valve.Name,
						)},
						arctask.FactoryConfig{StatusWindow: telem.Millisecond},
					), "test-old")
					old := click.Add(-2 * telem.Second)
					next := click.Add(telem.Millisecond)
					write := openSensors(ctx, old, sensor)
					write(sample{old, 2})
					Eventually(func(g Gomega) {
						matchWarning(ctx, t)(g)
						stat := retrieveStatus(ctx, t)
						g.Expect(stat.Message).
							To(Equal("Old commands stored, not sent on"))
						g.Expect(stat.Description).To(SatisfyAll(
							ContainSubstring(
								"since the start, but did not send them on: "+
									valve.Name+" (1).",
							),
							ContainSubstring(", 2s before the other command"),
						))
					}).Should(Succeed())
					write(sample{next, 3})
					receive(valve, 3)
					// The Arc moves a time equal to its last one 1 ns ahead, so only
					// a lower one is late.
					below := next - 1
					openSensors(ctx, below, repeat)(sample{below, 4})
					Eventually(func(g Gomega) {
						matchWarning(ctx, t)(g)
						stat := retrieveStatus(ctx, t)
						g.Expect(stat.Message).
							To(Equal("Old commands stored, not sent on"))
						g.Expect(stat.Description).To(MatchRegexp(
							`did not send them on: %[1]s \(1\)\..* The Core left out `+
								`samples of these channels since the start: %[1]s \(1\)\.`,
							valve.Name,
						))
					}).Should(Succeed())
					Eventually(func(g Gomega) {
						values, stamps := readStored(ctx, valve)
						g.Expect(values).To(Equal([]uint8{2, 1, 3}))
						g.Expect(stamps).To(Equal([]telem.TimeStamp{old, click, next}))
					}).Should(Succeed())
				},
			)
		})

		It("Should resume the clock above stamps forwarded into a channel",
			func(ctx SpecContext) {
				src := createVirtualCh(ctx, "stepped_src", telem.Int64T)
				dataCh := &channel.Channel{
					Name:     "stepped_data_" + uuid.New().String()[:8],
					DataType: telem.Int64T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, dataCh)
				})).To(Succeed())
				prog := arc.Text{Raw: fmt.Sprintf("%s -> %s\n", src.Name, dataCh.Name)}
				responses, closeStreamer := openTestStreamer(
					ctx, channel.Keys{dataCh.Key()}, 10,
				)
				defer closeStreamer()

				stepped := telem.Now().Add(telem.Hour)
				t := newTask(ctx, newTextFactory(ctx, prog, arctask.FactoryConfig{
					Now: func() telem.TimeStamp { return stepped },
				}))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{src.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				for range 2 {
					Expect(w.Write(frame.NewUnary(
						src.Key(), telem.NewSeriesV[int64](1, 2, 3),
					))).To(BeTrue())
				}
				Expect(w.Close()).To(Succeed())

				var streamed []telem.TimeStamp
				for len(streamed) < 6 {
					var fr framer.StreamerResponse
					Eventually(responses).Should(Receive(&fr))
					streamed = append(streamed, stampsOf(fr.Frame, dataCh.Key())...)
				}
				Expect(streamed).To(HaveLen(6))
				for i := 1; i < len(streamed); i++ {
					Expect(streamed[i]).To(BeNumerically(">", streamed[i-1]))
				}
			})

		It("Should process both intervals and streaming data", func(ctx SpecContext) {
			inputCh := createVirtualCh(ctx, "combined_input", telem.Float32T)
			outputCh := createVirtualCh(ctx, "combined_output", telem.Float32T)
			intervalCh := createVirtualCh(ctx, "combined_interval", telem.Uint8T)

			prog := arc.Text{
				Raw: fmt.Sprintf(`
					func passthrough() {
						%s = %s
					}
					func tick() {
						%s = 1
					}
					%s -> passthrough()
					interval(period=50ms) -> tick()
				`, outputCh.Name, inputCh.Name, intervalCh.Name, inputCh.Name),
			}

			responses, closeStreamer := openTestStreamer(ctx, channel.Keys{
				outputCh.Key(),
				intervalCh.Key(),
			}, 10)
			defer closeStreamer()

			t := newTask(ctx, newTextFactory(ctx, prog))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           channel.Keys{inputCh.Key()},
				ControlSubject: testSubject,
			}))
			defer func() { Expect(w.Close()).To(Succeed()) }()
			Expect(
				w.Write(frame.NewUnary(inputCh.Key(), telem.NewSeriesV[float32](99.5))),
			).To(BeTrue())

			var fr framer.StreamerResponse
			Eventually(responses).Should(Receive(&fr))
			Eventually(responses).Should(Receive(&fr))
			Eventually(responses).Should(Receive(&fr))
		})

		It("Should fire Wait node without streaming data", func(ctx SpecContext) {
			outputCh := createVirtualCh(ctx, "wait_output", telem.Uint8T)

			prog := arc.Text{
				Raw: fmt.Sprintf(`
					func output() {
						%s = 1
					}
					wait(duration=50ms) -> output()
				`, outputCh.Name),
			}

			responses, closeStreamer := openTestStreamer(
				ctx,
				channel.Keys{outputCh.Key()},
				2,
			)
			defer closeStreamer()

			t := newTask(ctx, newTextFactory(ctx, prog))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

			var fr framer.StreamerResponse
			Eventually(responses).Should(Receive(&fr))
			Expect(fr.Frame.Get(outputCh.Key()).Len()).To(BeEquivalentTo(1))
			Expect(
				fr.Frame.Get(outputCh.Key()).Series[0].ValueAt[uint8](0),
			).To(Equal(uint8(1)))
		})

		It(
			"Should handle multiple intervals with different periods",
			func(ctx SpecContext) {
				output1Ch := createVirtualCh(ctx, "multi_interval_1", telem.Uint8T)
				output2Ch := createVirtualCh(ctx, "multi_interval_2", telem.Uint8T)

				prog := arc.Text{
					Raw: fmt.Sprintf(`
					func tick1() {
						%s = 1
					}
					func tick2() {
						%s = 2
					}
					interval(period=60ms) -> tick1()
					interval(period=90ms) -> tick2()
				`, output1Ch.Name, output2Ch.Name),
				}

				responses, closeStreamer := openTestStreamer(ctx, channel.Keys{
					output1Ch.Key(),
					output2Ch.Key(),
				}, 10)
				defer closeStreamer()

				t := newTask(ctx, newTextFactory(ctx, prog))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

				var (
					fr     framer.StreamerResponse
					count1 int
					count2 int
				)
				for count1 < 3 || count2 < 2 {
					Eventually(responses).Should(Receive(&fr))
					if fr.Frame.Get(output1Ch.Key()).Len() > 0 {
						Expect(
							fr.Frame.Get(output1Ch.Key()).Series[0].ValueAt[uint8](0),
						).To(Equal(uint8(1)))
						count1++
					}
					if fr.Frame.Get(output2Ch.Key()).Len() > 0 {
						Expect(
							fr.Frame.Get(output2Ch.Key()).Series[0].ValueAt[uint8](0),
						).To(Equal(uint8(2)))
						count2++
					}
				}
			},
		)

		It("Should stop cleanly when only intervals exist", func(ctx SpecContext) {
			outputCh := createVirtualCh(ctx, "clean_stop", telem.Uint8T)
			prog := arc.Text{
				Raw: fmt.Sprintf(`
					func tick() {
						%s = 1
					}
					interval(period=10ms) -> tick()
				`, outputCh.Name),
			}

			t := newTask(ctx, newTextFactory(ctx, prog))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			time.Sleep(50 * time.Millisecond)
			Expect(t.Stop(ctx)).To(Succeed())
		})
	})

	Describe("Entry Node Startup", func() {
		It(
			"Should fire a constant entry node at startup with no reads or intervals",
			func(ctx SpecContext) {
				outputCh := createVirtualCh(ctx, "startup_const", telem.Uint8T)
				prog := arc.Text{Raw: fmt.Sprintf(`
				42 -> %s
			`, outputCh.Name)}

				responses, closeStreamer := openTestStreamer(
					ctx,
					channel.Keys{outputCh.Key()},
					2,
				)
				defer closeStreamer()

				t := newTask(ctx, newTextFactory(ctx, prog))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

				var fr framer.StreamerResponse
				Eventually(responses).Should(Receive(&fr))
				Expect(fr.Frame.Get(outputCh.Key()).Series[0].ValueAt[uint8](0)).
					To(Equal(uint8(42)))
				Consistently(responses, 100*time.Millisecond).ShouldNot(Receive())
			},
		)

		It(
			"Should fire entry nodes at startup while a channel-read path waits for input",
			func(ctx SpecContext) {
				triggerCh := createVirtualCh(ctx, "startup_trigger", telem.Uint8T)
				constOut := createVirtualCh(ctx, "startup_const_out", telem.Uint8T)
				exprOut := createVirtualCh(ctx, "startup_expr_out", telem.Uint8T)
				triggerOut := createVirtualCh(ctx, "startup_trigger_out", telem.Uint8T)

				prog := arc.Text{Raw: fmt.Sprintf(`
				func pass() {
					%s = %s
				}
				42 -> %s
				40 + 2 -> %s
				%s -> pass()
			`, triggerOut.Name, triggerCh.Name, constOut.Name, exprOut.Name, triggerCh.Name)}

				responses, closeStreamer := openTestStreamer(ctx, channel.Keys{
					constOut.Key(), exprOut.Key(), triggerOut.Key(),
				}, 10)
				defer closeStreamer()

				t := newTask(ctx, newTextFactory(ctx, prog))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

				var gotConst, gotExpr bool
				for !gotConst || !gotExpr {
					var fr framer.StreamerResponse
					Eventually(responses).Should(Receive(&fr))
					if s := fr.Frame.Get(constOut.Key()); s.Len() > 0 {
						Expect(
							s.Series[0].ValueAt[uint8](0),
						).To(Equal(uint8(42)))
						gotConst = true
					}
					if s := fr.Frame.Get(exprOut.Key()); s.Len() > 0 {
						Expect(
							s.Series[0].ValueAt[uint8](0),
						).To(Equal(uint8(42)))
						gotExpr = true
					}
					Expect(fr.Frame.Get(triggerOut.Key()).Len()).To(BeZero())
				}

				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{triggerCh.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(
						frame.NewUnary(triggerCh.Key(), telem.NewSeriesV[uint8](7)),
					),
				).To(BeTrue())
				Expect(w.Close()).To(Succeed())

				var gotTrigger bool
				for !gotTrigger {
					var fr framer.StreamerResponse
					Eventually(responses).Should(Receive(&fr))
					if s := fr.Frame.Get(triggerOut.Key()); s.Len() > 0 {
						Expect(s.Series[0].ValueAt[uint8](0)).To(Equal(uint8(7)))
						gotTrigger = true
					}
				}
			},
		)

		It(
			"Should fire constant and expression entry nodes once when paired with an interval",
			func(ctx SpecContext) {
				constOut := createVirtualCh(ctx, "once_const_out", telem.Uint8T)
				exprOut := createVirtualCh(ctx, "once_expr_out", telem.Uint8T)
				tickOut := createVirtualCh(ctx, "once_tick", telem.Uint8T)

				prog := arc.Text{Raw: fmt.Sprintf(`
				func tick() {
					%s = 1
				}
				42 -> %s
				40 + 2 -> %s
				interval(period=20ms) -> tick()
			`, tickOut.Name, constOut.Name, exprOut.Name)}

				responses, closeStreamer := openTestStreamer(ctx, channel.Keys{
					constOut.Key(), exprOut.Key(), tickOut.Key(),
				}, 20)
				defer closeStreamer()

				t := newTask(ctx, newTextFactory(ctx, prog))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

				var (
					fr         framer.StreamerResponse
					constCount int
					exprCount  int
					tickCount  int
				)
				for tickCount < 3 {
					Eventually(responses).Should(Receive(&fr))
					if s := fr.Frame.Get(constOut.Key()); s.Len() > 0 {
						Expect(
							s.Series[0].ValueAt[uint8](0),
						).To(Equal(uint8(42)))
						constCount++
					}
					if s := fr.Frame.Get(exprOut.Key()); s.Len() > 0 {
						Expect(
							s.Series[0].ValueAt[uint8](0),
						).To(Equal(uint8(42)))
						exprCount++
					}
					if fr.Frame.Get(tickOut.Key()).Len() > 0 {
						tickCount++
					}
				}
				Expect(constCount).To(Equal(1))
				Expect(exprCount).To(Equal(1))
			},
		)
	})

	Describe("Control Authority", func() {
		// Every spec runs twice: once against a virtual write channel and once
		// against a stored channel.
		sample := func(ch *channel.Channel, v uint8) frame.Frame {
			return frame.NewUnary(ch.Key(), telem.NewSeriesV(v))
		}
		// writes reports whether a new writer at authority a can write to ch.
		writes := func(
			ctx context.Context,
			ch *channel.Channel,
			a control.Authority,
		) bool {
			GinkgoHelper()
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{ch.Key()},
				Start:          telem.Now(),
				Authorities:    []control.Authority{a},
				Sync:           new(true),
				ArrivalTimed:   new(!ch.Virtual),
				ControlSubject: testSubject,
			}))
			ok := MustSucceed(w.Write(sample(ch, 99)))
			Expect(w.Close()).To(Succeed())
			return ok
		}
		// writeSignal writes v to the virtual channel ch.
		writeSignal := func(ctx context.Context, ch *channel.Channel, v uint8) {
			GinkgoHelper()
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{ch.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV(v)))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		// startWatched opens a streamer on keys, then starts a task that runs prog.
		// Both close on cleanup.
		startWatched := func(
			ctx context.Context,
			prog arc.Text,
			bufferSize int,
			keys ...channel.Key,
		) <-chan framer.StreamerResponse {
			GinkgoHelper()
			responses, closeStreamer := openTestStreamer(ctx, keys, bufferSize)
			DeferCleanup(closeStreamer)
			t := newTask(ctx, newTextFactory(ctx, prog))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
			return responses
		}
		variants := []struct {
			name   string
			create func(ctx context.Context, prefix string) *channel.Channel
		}{
			{
				name: "virtual channels",
				create: func(ctx context.Context, prefix string) *channel.Channel {
					return createVirtualCh(ctx, prefix, telem.Uint8T)
				},
			},
			{
				name: "stored channels",
				create: func(ctx context.Context, prefix string) *channel.Channel {
					GinkgoHelper()
					return new(createStored(ctx, prefix))
				},
			},
		}
		for _, variant := range variants {
			createWriteCh := variant.create
			Context(variant.name, func() {
				It(
					"Should apply static authority from authority block",
					func(ctx SpecContext) {
						c := createWriteCh(ctx, "auth_static")
						prog := arc.Text{
							Raw: fmt.Sprintf(`
							authority 100
							func output() {
								%s = 42
							}
							interval(period=50ms) -> output()
						`, c.Name),
						}

						responses := startWatched(ctx, prog, 2, c.Key())

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))

						Expect(writes(ctx, c, 200)).To(BeTrue())
					},
				)

				It(
					"Should block lower-authority competing writers",
					func(ctx SpecContext) {
						c := createWriteCh(ctx, "auth_block")
						prog := arc.Text{
							Raw: fmt.Sprintf(`
							authority 200
							func output() {
								%s = 42
							}
							interval(period=50ms) -> output()
						`, c.Name),
						}

						responses := startWatched(ctx, prog, 2, c.Key())

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))

						Expect(writes(ctx, c, 100)).To(BeFalse())
					},
				)

				It(
					"Should default to absolute authority without authority block",
					func(ctx SpecContext) {
						c := createWriteCh(ctx, "auth_default")
						prog := arc.Text{
							Raw: fmt.Sprintf(`
							func output() {
								%s = 42
							}
							interval(period=50ms) -> output()
						`, c.Name),
						}

						responses := startWatched(ctx, prog, 2, c.Key())

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))

						Expect(writes(ctx, c, 254)).To(BeFalse())
					},
				)

				It(
					"Should apply per-channel authority overrides",
					func(ctx SpecContext) {
						c1 := createWriteCh(ctx, "auth_perchan_1")
						c2 := createWriteCh(ctx, "auth_perchan_2")
						prog := arc.Text{
							Raw: fmt.Sprintf(`
							authority (100 %s 200)
							func output() {
								%s = 1
								%s = 2
							}
							interval(period=50ms) -> output()
						`, c1.Name, c1.Name, c2.Name),
						}

						responses := startWatched(
							ctx,
							prog,
							2,
							c1.Key(),
							c2.Key(),
						)

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))

						Expect(writes(ctx, c1, 150)).To(BeFalse())

						Expect(writes(ctx, c2, 150)).To(BeTrue())
					},
				)

				It(
					"Should write data with non-default authority",
					func(ctx SpecContext) {
						c := createWriteCh(ctx, "auth_write_data")
						prog := arc.Text{
							Raw: fmt.Sprintf(`
							authority 100
							func output() {
								%s = 42
							}
							interval(period=50ms) -> output()
						`, c.Name),
						}

						responses := startWatched(ctx, prog, 2, c.Key())

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))
						Expect(fr.Frame.Get(c.Key()).Len()).To(BeEquivalentTo(1))
						Expect(
							fr.Frame.Get(c.Key()).Series[0].ValueAt[uint8](0),
						).To(Equal(uint8(42)))
					},
				)

				It(
					"Should dynamically escalate authority via set_authority",
					func(ctx SpecContext) {
						c := createWriteCh(ctx, "dyn_esc_data")
						triggerCh := createVirtualCh(
							ctx,
							"dyn_esc_trigger",
							telem.Uint8T,
						)
						prog := arc.Text{
							Raw: fmt.Sprintf(`
							authority 100

							func output() {
								%s = 42
							}

							%s => seq()

							sequence seq() {
								stage escalated {
									1 -> set_authority(value=200)
								}
							}

							interval(period=50ms) -> output()
						`, c.Name, triggerCh.Name),
						}

						responses := startWatched(ctx, prog, 2, c.Key())

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))

						writeSignal(ctx, triggerCh, 1)

						Eventually(func() bool {
							return writes(ctx, c, 150)
						}).Should(BeFalse())
					},
				)

				It(
					"Should dynamically de-escalate authority via set_authority",
					func(ctx SpecContext) {
						c := createWriteCh(ctx, "dyn_deesc_data")
						triggerCh := createVirtualCh(
							ctx,
							"dyn_deesc_trigger",
							telem.Uint8T,
						)
						prog := arc.Text{
							Raw: fmt.Sprintf(`
							authority 200

							func output() {
								%s = 42
							}

							%s => seq()

							sequence seq() {
								stage deescalated {
									1 -> set_authority(value=50)
								}
							}

							interval(period=50ms) -> output()
						`, c.Name, triggerCh.Name),
						}

						responses := startWatched(ctx, prog, 2, c.Key())

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))

						Expect(writes(ctx, c, 100)).To(BeFalse())

						writeSignal(ctx, triggerCh, 1)

						Eventually(func() bool {
							return writes(ctx, c, 100)
						}).Should(BeTrue())
					},
				)

				It(
					"Should escalate per-channel authority over a competing writer",
					func(ctx SpecContext) {
						c := createWriteCh(ctx, "vlv_cmd")
						triggerCh := createVirtualCh(ctx, "vlv_esc_start", telem.Uint8T)

						prog := arc.Text{
							Raw: fmt.Sprintf(`
							authority 0

							func output() {
								%s = 1
							}

							%s => seq()

							sequence seq() {
								stage escalated {
									1 -> set_authority(value=210, channel=%s)
								}
							}

							interval(period=50ms) -> output()
						`, c.Name, triggerCh.Name, c.Name),
						}

						responses, closeStreamer := openTestStreamer(
							ctx,
							channel.Keys{c.Key()},
							50,
						)
						defer closeStreamer()

						operator := MustSucceed(framerSvc.OpenWriter(
							ctx,
							framer.WriterConfig{
								Keys:  channel.Keys{c.Key()},
								Start: telem.Now(),
								Authorities: []control.Authority{
									control.Authority(1),
								},
								Sync:           new(true),
								ArrivalTimed:   new(!c.Virtual),
								ControlSubject: testSubject,
							},
						))
						defer func() { Expect(operator.Close()).To(Succeed()) }()
						Expect(operator.Write(sample(c, 0))).To(BeTrue())
						// The relay can deliver the operator's frame after Write
						// returns, so take it before checking that nothing else
						// arrives.
						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))
						Expect(
							fr.Frame.Get(c.Key()).Series[0].ValueAt[uint8](0),
						).To(Equal(uint8(0)))

						t := newTask(ctx, newTextFactory(ctx, prog))
						Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
						defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

						// The operator holds the write channel at authority 1, so
						// the program's authority-0 writes stay held back.
						Consistently(
							responses,
							300*time.Millisecond,
						).ShouldNot(Receive())

						writeSignal(ctx, triggerCh, 1)

						Eventually(responses).Should(Receive(&fr))
						Expect(fr.Frame.Get(c.Key()).Len()).To(BeEquivalentTo(1))
						Expect(
							fr.Frame.Get(c.Key()).Series[0].ValueAt[uint8](0),
						).To(Equal(uint8(1)))

						Expect(operator.Write(sample(c, 0))).To(BeFalse())
					},
				)

				It(
					"Should return control to the competing writer on per-channel de-escalation",
					func(ctx SpecContext) {
						c := createWriteCh(ctx, "vlv_cmd")
						startCh := createVirtualCh(ctx, "vlv_rel_start", telem.Uint8T)
						releaseCh := createVirtualCh(
							ctx,
							"vlv_rel_release",
							telem.Uint8T,
						)

						prog := arc.Text{
							Raw: fmt.Sprintf(`
							authority 0

							func output() {
								%s = 1
							}

							%s => seq()

							sequence seq() {
								stage escalated {
									1 -> set_authority(value=210, channel=%s)
									%s => released
								}
								stage released {
									1 -> set_authority(value=0, channel=%s)
								}
							}

							interval(period=50ms) -> output()
						`,
								c.Name,
								startCh.Name,
								c.Name,
								releaseCh.Name,
								c.Name,
							),
						}

						operator := MustSucceed(framerSvc.OpenWriter(
							ctx,
							framer.WriterConfig{
								Keys:  channel.Keys{c.Key()},
								Start: telem.Now(),
								Authorities: []control.Authority{
									control.Authority(1),
								},
								Sync:           new(true),
								ArrivalTimed:   new(!c.Virtual),
								ControlSubject: testSubject,
							},
						))
						defer func() { Expect(operator.Close()).To(Succeed()) }()

						responses := startWatched(ctx, prog, 50, c.Key())

						writeSignal(ctx, startCh, 1)

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))
						Expect(operator.Write(sample(c, 0))).To(BeFalse())

						writeSignal(ctx, releaseCh, 1)

						Eventually(func() bool {
							return MustSucceed(operator.Write(sample(c, 0)))
						}).Should(BeTrue())
					},
				)

				It(
					"Should continue writing data after dynamic authority change",
					func(ctx SpecContext) {
						c := createWriteCh(ctx, "dyn_cont_data")
						triggerCh := createVirtualCh(
							ctx,
							"dyn_cont_trigger",
							telem.Uint8T,
						)
						prog := arc.Text{
							Raw: fmt.Sprintf(`
							authority 100

							func output() {
								%s = 42
							}

							%s => seq()

							sequence seq() {
								stage escalated {
									1 -> set_authority(value=200)
								}
							}

							interval(period=50ms) -> output()
						`, c.Name, triggerCh.Name),
						}

						responses := startWatched(ctx, prog, 2, c.Key())

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))

						writeSignal(ctx, triggerCh, 1)

						Eventually(responses).Should(Receive(&fr))
						Expect(fr.Frame.Get(c.Key()).Len()).To(BeEquivalentTo(1))
						Expect(
							fr.Frame.Get(c.Key()).Series[0].ValueAt[uint8](0),
						).To(Equal(uint8(42)))
					},
				)

				It(
					"Should release per-channel authority on both channels after bang-bang start → stop → yield",
					func(ctx SpecContext) {
						c1 := createWriteCh(ctx, "bb_ch1")
						c2 := createWriteCh(ctx, "bb_ch2")
						stopSignal := createVirtualCh(ctx, "bb_stop", telem.Uint8T)
						startSignal := createVirtualCh(ctx, "bb_start", telem.Uint8T)
						prog := bangBangProg(c1, c2, stopSignal, startSignal)

						responses := startWatched(
							ctx,
							prog,
							20,
							c1.Key(),
							c2.Key(),
						)

						writeSignal(ctx, startSignal, 1)

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))

						writeSignal(ctx, startSignal, 0)
						time.Sleep(100 * time.Millisecond)

						writeSignal(ctx, stopSignal, 1)

						for _, c := range []*channel.Channel{c1, c2} {
							Eventually(func() bool {
								return writes(ctx, c, 1)
							}).Should(BeTrue())
						}
					},
				)

				It(
					"Should release authority on both channels when entering yield, ignoring stale virtual start signal",
					func(ctx SpecContext) {
						c1 := createWriteCh(ctx, "bb2_ch1")
						c2 := createWriteCh(ctx, "bb2_ch2")
						stopSignal := createVirtualCh(ctx, "bb2_stop", telem.Uint8T)
						startSignal := createVirtualCh(ctx, "bb2_start", telem.Uint8T)
						prog := bangBangProg(c1, c2, stopSignal, startSignal)

						responses := startWatched(
							ctx,
							prog,
							20,
							c1.Key(),
							c2.Key(),
						)

						writeSignal(ctx, startSignal, 1)

						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))

						writeSignal(ctx, stopSignal, 1)

						for _, c := range []*channel.Channel{c1, c2} {
							Eventually(func() bool {
								return writes(ctx, c, 100)
							}).Should(BeTrue())
							Consistently(func() bool {
								return writes(ctx, c, 100)
							}, 200*time.Millisecond).Should(BeTrue())
						}
					},
				)
			})
		}
	})

	Describe("Runtime Error Handling", func() {
		It("Should refuse to start a node that does not fit the batch capacity",
			func(ctx SpecContext) {
				src := createVirtualCh(ctx, "batch_src", telem.Float32T)
				out := createVirtualCh(ctx, "batch_out", telem.Float32T)
				prog := arc.Text{Raw: fmt.Sprintf(`
					func double() {v f32} f32 {
						return v * 2
					}
					%s -> double() -> %s
				`, src.Name, out.Name)}
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-batch-capacity",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				factory := newTextFactory(
					ctx,
					prog,
					arctask.FactoryConfig{BatchCapacity: 8},
				)
				t := MustSucceed(factory.ConfigureTask(ctx, svcTask, "cmd-1"))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Description).To(HaveSuffix(
					"needs a batch capacity of at least 16 bytes, but it is 8",
				))
				Expect(stat.Details.Running).To(BeFalse())
			},
		)

		DescribeTable("Should stop a task whose cycle uses its whole loop budget", func(
			ctx SpecContext,
			source string,
		) {
			prog := arc.Text{Raw: source}
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-tick-limit",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			factory := newTextFactory(
				ctx,
				prog,
				arctask.FactoryConfig{LoopBudget: 1000},
			)
			t := MustSucceed(factory.ConfigureTask(ctx, svcTask, "cmd-1"))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			Eventually(func(g Gomega) {
				var stat task.Status
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				g.Expect(stat.Variant).To(Equal(status.VariantError))
				g.Expect(stat.Message).To(Equal("Program ran too long"))
				g.Expect(stat.Description).To(Equal(
					"The program ran more than 1000 loop iterations and function " +
						"calls in one cycle.",
				))
				g.Expect(stat.Details.Running).To(BeFalse())
			}).Should(Succeed())
			Expect(t.Stop(ctx)).To(MatchError(
				"The program ran more than 1000 loop iterations and function calls in " +
					"one cycle.",
			))
		},
			Entry("one looping node", `
				func spin() {
					for {}
				}
				interval(period=10ms) -> spin()
			`),
			Entry("two looping nodes on one trigger", `
				func spin() {
					for {}
				}
				func spin_again() {
					for {}
				}
				interval(period=10ms) -> spin()
				interval(period=10ms) -> spin_again()
			`),
		)

		It("Should trap a cycle that makes too many strings", func(ctx SpecContext) {
			prog := arc.Text{Raw: `
				func grow() {
					s := ""
					for i := range(100000) {
						s = s + "x"
					}
				}
				interval(period=10ms) -> grow()
			`}
			svcTask := startText(ctx, prog, "test-string-limit")
			Eventually(func(g Gomega) {
				var stat task.Status
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				g.Expect(stat.Message).To(Equal("Node failed"))
				g.Expect(stat.Description).
					To(ContainSubstring("too many strings in one cycle"))
			}).Should(Succeed())
		})

		It(
			"Should report WASM division by zero via status service",
			func(ctx SpecContext) {
				inputCh := createVirtualCh(ctx, "div_zero_input", telem.Int32T)
				outputCh := createVirtualCh(ctx, "div_zero_output", telem.Int32T)

				prog := arc.Text{
					Raw: fmt.Sprintf(`
					func divide_test() {
						%s = 10 / %s
					}
					%s -> divide_test()
				`, outputCh.Name, inputCh.Name, inputCh.Name),
				}

				svcTask := startText(ctx, prog, "test-div-zero")

				time.Sleep(20 * time.Millisecond)

				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{inputCh.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(
					w.Write(frame.NewUnary(inputCh.Key(), telem.NewSeriesV[int32](0))),
				).To(BeTrue())
				Expect(w.Close()).To(Succeed())

				Eventually(func(g Gomega) {
					var stat task.Status
					g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					g.Expect(stat.Variant).To(BeEquivalentTo("warning"))
					g.Expect(stat.Message).To(Equal("Node failed"))
					g.Expect(stat.Description).
						To(HavePrefix("The divide_test node failed: "))
					g.Expect(stat.Description).
						To(HaveSuffix(": integer divide by zero"))
					g.Expect(stat.Details.Running).To(BeTrue())
				}).Should(Succeed())
			},
		)

		It("Should report a period that is not positive", func(ctx SpecContext) {
			out := createVirtualCh(ctx, "zero_live_period", telem.Uint8T)
			// The start refuses a constant, and a variable that nothing writes is one.
			svcTask := startText(ctx, arc.Text{Raw: fmt.Sprintf(`
				import time
				sequence main() {
					d i64 ms := 0ms
					stage run {
						time.interval(period=d) -> %s
					}
					stage later {
						5000ms -> d
					}
				}
				1 => main()
			`, out.Name)}, "test-zero-live-period")
			Eventually(func(g Gomega) {
				var stat task.Status
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				g.Expect(stat).To(And(
					HaveField("Message", "Node failed"),
					HaveField("Description", HaveSuffix(
						"The interval period must be positive, not 0s",
					)),
				))
			}).Should(Succeed())
		})

		It(
			"Should report a sample out of range once a calculated channel that it "+
				"reads changes type",
			func(ctx SpecContext) {
				input := createVirtualCh(ctx, "oor_input", telem.Float64T)
				output := createVirtualCh(ctx, "oor_output", telem.Int8T)
				record := calculation.Calculation{
					Expression: fmt.Sprintf("return i8(%s)", input.Name),
				}
				var calc channel.Channel
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					created, err := calcSvc.NewWriter(tx).CreateOutput(
						ctx,
						&record,
						channel.Channel{Name: "oor_calc_" + uuid.New().String()[:8]},
					)
					if err == nil {
						calc = created[0]
					}
					return err
				})).To(Succeed())
				Expect(calc.DataType).To(Equal(telem.Int8T))
				prog := arc.Text{Raw: fmt.Sprintf("%s -> %s", calc.Name, output.Name)}
				svcTask := startText(ctx, prog, "test-out-of-range")
				// The task compiled the channel as int8, and a channel change does not
				// recompile it.
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := calcSvc.NewWriter(tx).Apply(
						ctx,
						record.Key,
						calculation.NewSetExpressionAction(calculation.SetExpressionPayload{Expression: "return " + input.Name}),
					)
					return err
				})).To(Succeed())
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{input.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				Eventually(func(g Gomega) {
					g.Expect(
						w.Write(
							frame.NewUnary(input.Key(), telem.NewSeriesV[float64](300)),
						),
					).To(BeTrue())
					var stat task.Status
					g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					g.Expect(stat.Variant).To(BeEquivalentTo("warning"))
					g.Expect(stat.Message).To(Equal("Sample out of range"))
					g.Expect(stat.Description).To(Equal(fmt.Sprintf(
						"The on node could not read channel %s: value 300 (float64) "+
							"does not fit int8. Change the channel's data type to "+
							"one that holds the value, or delete that data.",
						calc.Name,
					)))
					g.Expect(stat.Details.Running).To(BeTrue())
				}, 10*time.Second, 100*time.Millisecond).Should(Succeed())
			},
		)

		Describe("Values at the times of another channel", func() {
			createText := func(ctx SpecContext, name string) channel.Channel {
				GinkgoHelper()
				ch := channel.Channel{
					Name:     name + "_" + uuid.New().String()[:8],
					DataType: telem.StringT,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				return ch
			}
			samples := []string{"0", "1", "2", "3", "4"}
			at := func(start telem.TimeStamp, i int) telem.TimeStamp {
				return start + telem.TimeStamp(i)*telem.MicrosecondTS
			}
			// writeWith writes values to ch, one in each frame, at the times of source.
			// The writer stays open until the end of the spec. The relay drops frames
			// for a streamer that is 100 of them behind.
			writeWith := func(
				ctx SpecContext,
				ch, source channel.Channel,
				start telem.TimeStamp,
				values []string,
			) {
				GinkgoHelper()
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					TimeOf:         source.Key(),
					Start:          start,
					ControlSubject: testSubject,
				}))
				DeferClose(w)
				for i, value := range values {
					Expect(w.Write(frame.NewMulti(
						channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
						[]telem.Series{
							telem.NewSeriesV(at(start, i)),
							telem.NewSeriesV(value),
						},
					))).To(BeTrue())
				}
			}
			// openReader returns a function that waits for the next count samples of
			// ch.
			openReader := func(
				ctx SpecContext,
				ch channel.Channel,
				buffer int,
			) func(count int) []string {
				GinkgoHelper()
				responses, stop := openTestStreamer(ctx, channel.Keys{ch.Key()}, buffer)
				DeferCleanup(stop)
				return func(count int) []string {
					GinkgoHelper()
					values := make([]string, 0, count)
					for len(values) < count {
						var res framer.StreamerResponse
						Eventually(responses, 5*time.Second).Should(Receive(&res))
						for _, s := range res.Frame.Get(ch.Key()).Series {
							values = append(values, s.Unmarshal[string]()...)
						}
					}
					return values
				}
			}
			current := func(ctx SpecContext, svcTask task.Task) task.Status {
				GinkgoHelper()
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				return stat
			}

			It(
				"Should use every sample of a writer that is behind another on the same "+
					"source",
				func(ctx SpecContext) {
					count := len(samples)
					first := createText(ctx, "ahead_first")
					second := createText(ctx, "ahead_second")
					firstOut := createText(ctx, "ahead_first_out")
					secondOut := createText(ctx, "ahead_second_out")
					startText(ctx, arc.Text{Raw: fmt.Sprintf(
						"%s -> %s\n%s -> %s",
						first.Name, firstOut.Name, second.Name, secondOut.Name,
					)}, "test-behind")
					firstOutputs := openReader(ctx, firstOut, count)
					secondOutputs := openReader(ctx, secondOut, count)
					start := telem.Now()
					source := createText(ctx, "ahead_source")
					w, keys := openTimed(ctx, framer.WriterConfig{
						Keys: channel.Keys{source.Key()}, Start: start,
					})
					DeferClose(w)
					Expect(w.Write(frame.NewMulti(keys, []telem.Series{
						telem.Arrange(start, count, telem.MicrosecondTS),
						telem.NewSeries(samples),
					}))).To(BeTrue())
					MustCommit(w)
					writeWith(ctx, first, source, start, samples)
					Expect(firstOutputs(count)).To(Equal(samples))
					writeWith(ctx, second, source, start, samples)
					Expect(secondOutputs(count)).To(Equal(samples))
				},
			)

			It("Should use samples whose times another writer sent before", func(
				ctx SpecContext,
			) {
				source := createText(ctx, "ahead_source")
				echo := createText(ctx, "ahead_echo")
				first := createText(ctx, "ahead_first")
				firstOut := createText(ctx, "ahead_first_out")
				second := createText(ctx, "ahead_second")
				secondOut := createText(ctx, "ahead_second_out")
				startText(ctx, arc.Text{Raw: fmt.Sprintf(
					"%s -> %s\n%s -> %s\n%s -> %s",
					source.Name, echo.Name, first.Name, firstOut.Name, second.Name,
					secondOut.Name,
				)}, "test-again")
				echoes := openReader(ctx, echo, 6)
				firstOutputs := openReader(ctx, firstOut, 6)
				secondOutputs := openReader(ctx, secondOut, 6)
				start := telem.Now()
				sourceWriter, keys := openTimed(ctx, framer.WriterConfig{
					Keys:             channel.Keys{source.Key()},
					Start:            start,
					EnableAutoCommit: new(false),
				})
				DeferClose(sourceWriter)
				openOn := func(ch channel.Channel) func(first int, values ...string) {
					GinkgoHelper()
					w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{ch.Key()},
						TimeOf:         source.Key(),
						Start:          start,
						ControlSubject: control.Subject{Name: ch.Name},
					}))
					DeferClose(w)
					return func(first int, values ...string) {
						GinkgoHelper()
						Expect(w.Write(frame.NewMulti(
							channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
							[]telem.Series{
								telem.Arrange(
									at(start, first),
									len(values),
									telem.MicrosecondTS,
								),
								telem.NewSeriesV(values...),
							},
						))).To(BeTrue())
					}
				}
				var writeFirst, writeSecond func(first int, values ...string)
				for i, values := range [][]string{{"0", "1", "2"}, {"3", "4", "5"}} {
					Expect(sourceWriter.Write(frame.NewMulti(keys, []telem.Series{
						telem.Arrange(
							at(start, 3*i),
							3,
							telem.MicrosecondTS,
						),
						telem.NewSeriesV(values...),
					}))).To(BeTrue())
					MustCommit(sourceWriter)
					Expect(echoes(3)).To(Equal(values))
					if i == 0 {
						// Each writer starts at the first stored sample of the source.
						writeFirst, writeSecond = openOn(first), openOn(second)
					}
					writeFirst(3*i, values...)
					Expect(firstOutputs(3)).To(Equal(values))
					writeSecond(3*i, values...)
					Expect(secondOutputs(3)).To(Equal(values))
				}
			})

			It(
				"Should warn when more samples wait than it keeps",
				func(ctx SpecContext) {
					source := createText(ctx, "ahead_source")
					output := createText(ctx, "ahead_output")
					input := channel.Channel{
						Name:     "ahead_input_" + uuid.New().String()[:8],
						DataType: telem.StringT,
						Virtual:  true,
						RawKey:   channel.FreeKey,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Create(ctx, &input)
					})).To(Succeed())
					svcTask := startText(ctx, arc.Text{
						Raw: input.Name + " -> " + output.Name,
					}, "test-ahead")
					outputs := openReader(ctx, output, 1)
					start := telem.Now()
					sourceWriter, keys := openTimed(ctx, framer.WriterConfig{
						Keys: channel.Keys{source.Key()}, Start: start,
					})
					DeferClose(sourceWriter)
					// A calculation writes a free channel on the clock of its input.
					w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{input.Key()},
						Start:          start,
						ControlSubject: testSubject,
						Aligned:        new(true),
					}))
					DeferClose(w)
					// The first sample has its time, and 16 MiB can wait before the
					// newest: two of the three large ones.
					large := strings.Repeat(" ", 6<<20)
					stamps := telem.NewSeriesV(start)
					for i, value := range []string{
						"0", "1" + large, "2" + large, "3" + large, "4",
					} {
						sample := telem.NewSeriesV(value)
						sample.Clock = uint32(keys[0])
						sample.Alignment = telem.NewAlignment(1, uint32(i))
						fr := frame.NewUnary(input.Key(), sample)
						if i == 0 {
							stamps.Clock, stamps.Alignment = sample.Clock, sample.Alignment
							fr = fr.Append(keys[0], stamps)
						}
						Expect(w.Write(fr)).To(BeTrue())
					}
					Expect(outputs(1)).To(Equal([]string{"0"}))
					var stat task.Status
					Eventually(func() status.Variant {
						stat = current(ctx, svcTask)
						return stat.Variant
					}).Should(Equal(status.VariantWarning))
					Expect(stat.Message).To(Equal("Skipped samples of a channel"))
					Expect(stat.Description).To(MatchRegexp(
						`^The automation may have left out some samples of (ahead_input_\w+) ` +
							`\(\d+\), because their times did not arrive\. The stored ` +
							`data is complete\. Check the writer that gives the times of ` +
							`ahead_input_\w+\.$`,
					))
					Expect(stat.Details.Running).To(BeTrue())
				},
			)
		})

		It("Should warn once and go on when a channel becomes a float", func(
			ctx SpecContext,
		) {
			input := createVirtualCh(ctx, "retype_input", telem.Int64T)
			output := createVirtualCh(ctx, "retype_output", telem.Int64T)
			prog := arc.Text{
				Raw: strings.NewReplacer("IN", input.Name, "OUT", output.Name).
					Replace(`
					func count() i64 {
						n i64 $= 0
						if IN > 1 {
							n = n + 1
						}
						return n
					}
					IN -> count() -> OUT
				`),
			}
			svcTask := startText(ctx, prog, "test-retype")
			responses, stop := openTestStreamer(ctx, channel.Keys{output.Key()}, 10)
			defer stop()
			// count writes one sample to input and returns the count that comes back.
			count := func(series telem.Series) int64 {
				GinkgoHelper()
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{input.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				Expect(w.Write(frame.NewUnary(input.Key(), series))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(responses, 5*time.Second).Should(Receive(&res))
				got := res.Frame.Get(output.Key())
				Expect(got.Len()).To(BeEquivalentTo(1))
				return got.Series[0].ValueAt[int64](0)
			}
			current := func(g Gomega) task.Status {
				var stat task.Status
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				return stat
			}
			Expect(count(telem.NewSeriesV[int64](2))).To(BeEquivalentTo(1))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).
					ChangeDataType(ctx, input.Key(), telem.Float32T)
			})).To(Succeed())
			// A restart would set the count back to zero.
			Expect(count(telem.NewSeriesV[float32](2.5))).To(BeEquivalentTo(2))
			var warned task.Status
			Eventually(func(g Gomega) {
				warned = current(g)
				g.Expect(warned.Variant).To(Equal(status.VariantWarning))
				g.Expect(warned.Message).To(Equal("Channel data type changed"))
				g.Expect(warned.Description).To(Equal(fmt.Sprintf(
					"The channel %s (%d) now holds float32 samples, but the "+
						"automation reads them as int64 and drops their fractions. "+
						"Deploy the automation to read the new type.",
					input.Name,
					input.Key(),
				)))
				g.Expect(warned.Details.Running).To(BeTrue())
			}).Should(Succeed())
			Expect(count(telem.NewSeriesV[float32](3.5))).To(BeEquivalentTo(3))
			Consistently(func(g Gomega) telem.TimeStamp {
				return current(g).Time
			}).WithTimeout(100 * time.Millisecond).Should(Equal(warned.Time))
		})

		It("Should warn once when a unit conversion stops at its bounds", func(
			ctx SpecContext,
		) {
			input := createVirtualCh(ctx, "overflow_input", telem.Int64T)
			output := createVirtualCh(ctx, "overflow_output", telem.Int64T)
			svcTask := startText(ctx, arc.Text{
				Raw: strings.NewReplacer("IN", input.Name, "OUT", output.Name).
					Replace(`
					func convert() i64 {
						m := i8 min(IN)
						s i8 s := m
						return i64(s)
					}
					IN -> convert() -> OUT
				`),
			}, "test-overflow")
			responses, stop := openTestStreamer(ctx, channel.Keys{output.Key()}, 10)
			defer stop()
			// convert writes one count of minutes and returns the seconds.
			convert := func(minutes int64) int64 {
				GinkgoHelper()
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{input.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				Expect(w.Write(
					frame.NewUnary(input.Key(), telem.NewSeriesV(minutes)),
				)).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(responses, 5*time.Second).Should(Receive(&res))
				return res.Frame.Get(output.Key()).Series[0].ValueAt[int64](0)
			}
			current := func(g Gomega) task.Status {
				var stat task.Status
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				return stat
			}
			Expect(convert(2)).To(BeEquivalentTo(120))
			Expect(convert(3)).To(BeEquivalentTo(127))
			var warned task.Status
			Eventually(func(g Gomega) {
				warned = current(g)
				g.Expect(warned.Variant).To(Equal(status.VariantWarning))
				g.Expect(warned.Message).To(Equal("A value does not fit in its unit"))
				g.Expect(warned.Details.Running).To(BeTrue())
			}).Should(Succeed())
			Expect(convert(-3)).To(BeEquivalentTo(-128))
			Consistently(func(g Gomega) telem.TimeStamp {
				return current(g).Time
			}).WithTimeout(100 * time.Millisecond).Should(Equal(warned.Time))
		})

		It("Should warn when the period of an interval stops at its bounds", func(
			ctx SpecContext,
		) {
			input := createVirtualCh(ctx, "period_input", telem.Int64T)
			output := createVirtualCh(ctx, "period_output", telem.Uint8T)
			svcTask := startText(ctx, arc.Text{
				Raw: strings.NewReplacer("IN", input.Name, "OUT", output.Name).
					Replace(`
					import time
					func seconds() i64 s {
						return i64 s(IN)
					}
					sequence main() {
						d i64 s := 1s
						stage run {
							IN -> seconds() -> d
							time.interval(period=d) -> OUT
						}
					}
					1 => main()
				`),
			}, "test-period-overflow")
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{input.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(
				input.Key(), telem.NewSeriesV(int64(telem.TimeSpanMax)),
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			Eventually(func(g Gomega) {
				var stat task.Status
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal("A value does not fit in its unit"))
				g.Expect(stat.Details.Running).To(BeTrue())
			}).WithTimeout(5 * time.Second).Should(Succeed())
		})

		Describe("Units", func() {
			var (
				input, output *channel.Channel
				svcTask       task.Task
				responses     <-chan framer.StreamerResponse
			)
			BeforeEach(func(ctx SpecContext) {
				input = &channel.Channel{
					Name:     "unit_input_" + uuid.New().String()[:8],
					Virtual:  true,
					DataType: telem.Float64T,
					Units:    map[channel.UnitKey]string{channel.UnlabeledUnit: "kPa"},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, input)
				})).To(Succeed())
				output = createVirtualCh(ctx, "unit_output", telem.Float64T)
				svcTask = startText(ctx, arc.Text{
					Raw: fmt.Sprintf("%s -> %s", input.Name, output.Name),
				}, "test-units")
				var stop func()
				responses, stop = openTestStreamer(ctx, channel.Keys{output.Key()}, 10)
				DeferCleanup(stop)
			})
			// write writes value to the input in unit.
			write := func(ctx context.Context, value float64, unit string) {
				GinkgoHelper()
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{input.Key()},
					Units:          map[channel.Key]string{input.Key(): unit},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewUnary(input.Key(), telem.NewSeriesV(value)))).
					To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			// next returns the next value of the output.
			next := func() float64 {
				GinkgoHelper()
				var res framer.StreamerResponse
				Eventually(responses, 5*time.Second).Should(Receive(&res))
				got := res.Frame.Get(output.Key())
				Expect(got.Len()).To(BeEquivalentTo(1))
				return got.Series[0].ValueAt[float64](0)
			}

			It("Should read each sample in the unit of its channel", func(
				ctx SpecContext,
			) {
				write(ctx, 150, "kPa")
				Expect(next()).To(Equal(150.0))
				write(ctx, 2, "bar")
				Expect(next()).To(Equal(200.0))
			})

			It("Should leave out samples that do not convert, warn once, and go on",
				func(ctx SpecContext) {
					current := func(g Gomega) task.Status {
						var stat task.Status
						g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
							Where(status.MatchOwners[task.StatusDetails](
								svcTask.ResourceID(),
							)).
							Entry(&stat).Exec(ctx, db)).To(Succeed())
						return stat
					}
					write(ctx, 5, "V")
					var warned task.Status
					Eventually(func(g Gomega) {
						warned = current(g)
						g.Expect(warned.Variant).To(Equal(status.VariantWarning))
						g.Expect(warned.Message).
							To(Equal("Left out samples of a channel"))
						g.Expect(warned.Description).To(Equal(fmt.Sprintf(
							"The channel %s (%d) has samples in V, which do not "+
								"convert to kPa, the unit that the automation reads. "+
								"The automation does not use these samples.",
							input.Name, input.Key(),
						)))
						g.Expect(warned.Details.Running).To(BeTrue())
					}).Should(Succeed())
					write(ctx, 6, "V")
					write(ctx, 150, "kPa")
					Expect(next()).To(Equal(150.0))
					Expect(current(Default).Time).To(Equal(warned.Time))
				},
			)
		})

		Describe("Program units", func() {
			// openMoved creates a channel that was in psi before its new samples in
			// bar.
			openMoved := func(ctx SpecContext, t telem.DataType) *channel.Channel {
				GinkgoHelper()
				ch := &channel.Channel{
					Name:     "moved_" + uuid.New().String()[:8],
					Virtual:  true,
					DataType: t,
					Unit:     1,
					Units:    map[channel.UnitKey]string{0: "psi", 1: "bar"},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				return ch
			}
			// startKept starts raw as a program that takes each of chs in psi.
			startKept := func(ctx SpecContext, raw string, chs ...*channel.Channel) {
				GinkgoHelper()
				uses := make([]channel.UnitUse, len(chs))
				for i, ch := range chs {
					uses[i] = channel.UnitUse{Channel: ch.Key(), Unit: 0}
				}
				startWith(ctx, newFactoryWith(func(
					context.Context, uuid.UUID, rack.Key,
				) (svcarc.AutomationArc, error) {
					root := symbol.NewRoot(
						resolver.New(channelSvc, db, nil, uses...), stl.NewSymbols(),
					)
					program, err := arc.CompileText(ctx, arc.Text{Raw: raw}, root)
					return svcarc.AutomationArc{
						Key:          uuid.New(),
						Name:         "test-arc",
						Program:      &program,
						ProgramUnits: uses,
					}, err
				}), "test-kept-units")
			}
			// writeNow writes the values of s to ch, in the unit that ch has now.
			writeNow := func(ctx SpecContext, ch *channel.Channel, s telem.Series) {
				GinkgoHelper()
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{ch.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewUnary(ch.Key(), s))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}

			It("Should refuse a first unit for a stored channel that it writes", func(
				ctx SpecContext,
			) {
				input := createVirtualCh(ctx, "in", telem.Uint8T)
				output := createStored(ctx, "out")
				startText(
					ctx,
					arc.Text{Raw: input.Name + " -> " + output.Name},
					"test-stored",
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channelSvc.NewWriter(tx).Apply(
						ctx,
						output.Key(),
						channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "psi"}),
					)
					return err
				})).To(MatchError(validate.ErrValidation))
			})

			It("Should compare a channel in the unit of the program", func(
				ctx SpecContext,
			) {
				input := openMoved(ctx, telem.Float64T)
				output := createVirtualCh(ctx, "tripped", telem.BooleanT)
				startKept(ctx, input.Name+" > 50 -> "+output.Name, input)
				responses, stop := openTestStreamer(ctx, channel.Keys{output.Key()}, 10)
				defer stop()
				// trips returns what the program makes of value, in bar.
				trips := func(value float64) bool {
					GinkgoHelper()
					writeNow(ctx, input, telem.NewSeriesV(value))
					var res framer.StreamerResponse
					Eventually(responses).Should(Receive(&res))
					got := res.Frame.Get(output.Key()).Series
					Expect(got).To(HaveLen(1))
					return got[0].ValueAt[bool](0)
				}
				By("Reading 43.5 psi")
				Expect(trips(3)).To(BeFalse())
				By("Reading 58 psi")
				Expect(trips(4)).To(BeTrue())
			})

			It("Should keep a limit while its channel changes units", func(
				ctx SpecContext,
			) {
				input := createVirtualCh(ctx, "live_input", telem.Float64T)
				output := createVirtualCh(ctx, "live_tripped", telem.BooleanT)
				setUnit := func(text string) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := channelSvc.NewWriter(tx).Apply(ctx, input.Key(),
							channel.NewSetUnitAction(
								channel.SetUnitPayload{Unit: text},
							))
						return err
					})).To(Succeed())
				}
				setUnit("psi")
				startText(
					ctx,
					arc.Text{Raw: input.Name + " > 50 -> " + output.Name},
					"test-live-units",
				)
				responses, stop := openTestStreamer(ctx, channel.Keys{output.Key()}, 10)
				defer stop()
				trips := func(value float64) bool {
					GinkgoHelper()
					writeNow(ctx, input, telem.NewSeriesV(value))
					var res framer.StreamerResponse
					Eventually(responses).Should(Receive(&res))
					got := res.Frame.Get(output.Key()).Series
					Expect(got).To(HaveLen(1))
					return got[0].ValueAt[bool](0)
				}
				By("Reading psi")
				Expect(trips(49)).To(BeFalse())
				Expect(trips(51)).To(BeTrue())
				By("Reading bar, where 50 psi is 3.447 bar")
				setUnit("bar")
				Expect(trips(3.4)).To(BeFalse())
				Expect(trips(3.5)).To(BeTrue())
				By("Reading numbers with no unit as they are")
				setUnit("")
				Expect(trips(49)).To(BeFalse())
				Expect(trips(51)).To(BeTrue())
				By("Reading kPa, where 50 psi is 344.7 kPa")
				setUnit("kPa")
				Expect(trips(344)).To(BeFalse())
				Expect(trips(345)).To(BeTrue())
				By("Leaving out volts, which are no pressure")
				setUnit("V")
				writeNow(ctx, input, telem.NewSeriesV(60.0))
				Consistently(responses, 200*time.Millisecond).ShouldNot(Receive())
				By("Reading psi again")
				setUnit("psi")
				Expect(trips(49)).To(BeFalse())
			})

			It("Should keep the fractions of whole numbers in another unit", func(
				ctx SpecContext,
			) {
				input := openMoved(ctx, telem.Int16T)
				output := createVirtualCh(ctx, "whole_out", telem.Float64T)
				startKept(ctx, input.Name+" -> "+output.Name, input)
				responses, stop := openTestStreamer(ctx, channel.Keys{output.Key()}, 10)
				defer stop()
				writeNow(ctx, input, telem.NewSeriesV[int16](3))
				var res framer.StreamerResponse
				Eventually(responses).Should(Receive(&res))
				Expect(res.Frame.Get(output.Key()).Series[0].ValueAt[float64](0)).
					To(BeNumerically("~", 43.5113, 1e-3))
			})

			It("Should write a channel in the unit of the program", func(
				ctx SpecContext,
			) {
				input := createVirtualCh(ctx, "kept_input", telem.Float64T)
				output := openMoved(ctx, telem.Float64T)
				startKept(ctx, input.Name+" -> "+output.Name, output)
				responses, stop := openTestStreamer(ctx, channel.Keys{output.Key()}, 10)
				defer stop()
				writeNow(ctx, input, telem.NewSeriesV(50.0))
				var res framer.StreamerResponse
				Eventually(responses).Should(Receive(&res))
				By("Reading the output in bar, the unit of its new samples")
				Expect(res.Frame.Get(output.Key()).Series[0].ValueAt[float64](0)).
					To(BeNumerically("~", 3.44738, 1e-5))
			})

			It("Should write whole numbers in the unit of the program", func(
				ctx SpecContext,
			) {
				input := createVirtualCh(ctx, "whole_input", telem.Float64T)
				output := openMoved(ctx, telem.Int16T)
				startKept(ctx, input.Name+" -> "+output.Name, output)
				responses, stop := openTestStreamer(ctx, channel.Keys{output.Key()}, 10)
				defer stop()
				writeNow(ctx, input, telem.NewSeriesV(50.0))
				var res framer.StreamerResponse
				Eventually(responses).Should(Receive(&res))
				Expect(res.Frame.Get(output.Key()).Series[0].ValueAt[float64](0)).
					To(BeNumerically("~", 3.44738, 1e-5))
			})
		})

		It("Should keep its data types and warn again after a stop and a start", func(
			ctx SpecContext,
		) {
			input := createVirtualCh(ctx, "restart_input", telem.Int64T)
			output := createVirtualCh(ctx, "restart_output", telem.Int64T)
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-retype-restart",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			factory := newTextFactory(ctx, arc.Text{
				Raw: fmt.Sprintf("%s -> %s", input.Name, output.Name),
			})
			t := MustSucceed(factory.ConfigureTask(ctx, svcTask, driver.NoCommand))
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := channelSvc.NewWriter(tx)
				return errors.Combine(
					w.ChangeDataType(ctx, input.Key(), telem.Float32T),
					w.ChangeDataType(ctx, output.Key(), telem.Float64T),
				)
			})).To(Succeed())
			responses, stop := openTestStreamer(ctx, channel.Keys{output.Key()}, 10)
			defer stop()
			for range 2 {
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{input.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewUnary(
					input.Key(), telem.NewSeriesV[float32](2.5),
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(responses, 5*time.Second).Should(Receive(&res))
				got := res.Frame.Get(output.Key())
				Expect(got.Len()).To(BeEquivalentTo(1))
				Expect(got.Series[0].DataType).To(Equal(telem.Int64T))
				Expect(got.Series[0].ValueAt[int64](0)).To(BeEquivalentTo(2))
				Eventually(func(g Gomega) {
					var stat task.Status
					g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Channel data type changed"))
				}).Should(Succeed())
				Expect(w.Close()).To(Succeed())
				Expect(t.Exec(ctx, task.Command{Type: "stop"})).To(Succeed())
			}
		})

		It("Should read config param channel value correctly", func(ctx SpecContext) {
			inputCh := createVirtualCh(ctx, "cfg_read_input", telem.Uint8T)
			maxCh := createVirtualCh(ctx, "cfg_read_max", telem.Float32T)
			counterCh := createVirtualCh(ctx, "cfg_read_counter", telem.Float32T)

			prog := arc.Text{
				Raw: fmt.Sprintf(`
					func count_rising_test(counter_ch chan f32, max_ch chan f32){input u8} {
						prev $= input
						counter f32 $= 0
						read_val := max_ch + f32(0.0)

						if counter < read_val {
							counter = read_val
						}

						if input != 0 and prev == 0 {
							counter = counter + 1.0
						}

						counter_ch = counter
						prev = input
					}

					%s -> count_rising_test(counter_ch=%s, max_ch=%s)
				`, inputCh.Name, counterCh.Name, maxCh.Name),
			}

			responses, closeStreamer := openTestStreamer(
				ctx,
				channel.Keys{counterCh.Key()},
				10,
			)
			defer closeStreamer()

			t := newTask(ctx, newTextFactory(ctx, prog))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

			time.Sleep(20 * time.Millisecond)

			// Write max value of 5.0 to the max channel
			wMax := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{maxCh.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(
				wMax.Write(frame.NewUnary(maxCh.Key(), telem.NewSeriesV[float32](5.0))),
			).To(BeTrue())
			Expect(wMax.Close()).To(Succeed())

			time.Sleep(20 * time.Millisecond)

			// Write a rising edge (0 -> 1) to the input channel
			wInput := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{inputCh.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(
				wInput.Write(frame.NewUnary(inputCh.Key(), telem.NewSeriesV[uint8](0))),
			).To(BeTrue())
			time.Sleep(20 * time.Millisecond)
			Expect(
				wInput.Write(frame.NewUnary(inputCh.Key(), telem.NewSeriesV[uint8](1))),
			).To(BeTrue())
			Expect(wInput.Close()).To(Succeed())

			// The counter should have picked up the max value (5.0) and then
			// incremented to 6.0 on the rising edge
			var foundExpected bool
			for i := 0; i < 10 && !foundExpected; i++ {
				var fr framer.StreamerResponse
				Eventually(responses).Should(Receive(&fr))
				series := fr.Frame.Get(counterCh.Key())
				if series.Len() > 0 {
					val := series.Series[0].ValueAt[float32](-1)
					if val >= 5.0 {
						foundExpected = true
					}
				}
			}
			Expect(
				foundExpected,
			).To(BeTrue(), "Expected counter to reflect max_ch value (>= 5.0)")
		})

		It("Should continue execution after runtime error", func(ctx SpecContext) {
			inputCh := createVirtualCh(ctx, "recover_input", telem.Int32T)
			outputCh := createVirtualCh(ctx, "recover_output", telem.Int32T)

			prog := arc.Text{
				Raw: fmt.Sprintf(`
					func divide_recover() {
						%s = 10 / %s
					}
					%s -> divide_recover()
				`, outputCh.Name, inputCh.Name, inputCh.Name),
			}

			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-div-recover",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			t := MustSucceed(
				newTextFactory(ctx, prog).ConfigureTask(ctx, svcTask, "cmd-1"),
			)

			responses, closeStreamer := openTestStreamer(
				ctx,
				channel.Keys{outputCh.Key()},
				5,
			)
			defer closeStreamer()

			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

			time.Sleep(20 * time.Millisecond)

			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{inputCh.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(
				w.Write(frame.NewUnary(inputCh.Key(), telem.NewSeriesV[int32](0))),
			).To(BeTrue())

			Eventually(func(g Gomega) {
				var stat task.Status
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				g.Expect(stat.Variant).To(BeEquivalentTo("warning"))
				g.Expect(stat.Description).
					To(ContainSubstring("integer divide by zero"))
			}).Should(Succeed())

			Expect(
				w.Write(frame.NewUnary(inputCh.Key(), telem.NewSeriesV[int32](2))),
			).To(BeTrue())
			Expect(w.Close()).To(Succeed())

			var foundValid bool
			for i := 0; i < 5 && !foundValid; i++ {
				var fr framer.StreamerResponse
				Eventually(responses).Should(Receive(&fr))
				if fr.Frame.Get(outputCh.Key()).Len() > 0 {
					val := fr.Frame.Get(outputCh.Key()).Series[0].ValueAt[int32](0)
					if val == 5 {
						foundValid = true
					}
				}
			}
			Expect(
				foundValid,
			).To(BeTrue(), "Expected to receive valid output (5) after error")
		})

		Describe("Error log", func() {
			const message = "runtime error in arc node"

			var now atomic.Int64
			BeforeEach(func() { now.Store(int64(telem.Now())) })

			// run starts one divide node for each name. settle waits for each frame.
			run := func(ctx SpecContext, names ...string) (
				logs *observer.ObservedLogs,
				write func(samples ...int32),
				settle func(),
			) {
				GinkgoHelper()
				inputCh := createVirtualCh(ctx, "log_input", telem.Int32T)
				var raw strings.Builder
				outputs := make(channel.Keys, 0, len(names))
				for _, name := range names {
					outputCh := createVirtualCh(ctx, "log_output", telem.Int32T)
					outputs = append(outputs, outputCh.Key())
					fmt.Fprintf(&raw, `
						func %s(out chan i32) {d i32} {
							out = 100 / d
						}
						%s -> %s(out=%s)
					`, name, inputCh.Name, name, outputCh.Name)
				}
				core, logs := observer.New(zap.WarnLevel)
				logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
					ZapLogger: zap.New(core),
				}))
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-error-log",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(newTextFactory(
					ctx,
					arc.Text{Raw: raw.String()},
					arctask.FactoryConfig{
						Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
						Now: func() telem.TimeStamp {
							return telem.TimeStamp(now.Load())
						},
					},
				).ConfigureTask(ctx, svcTask, "cmd-1"))
				responses, closeStreamer := openTestStreamer(ctx, outputs, 100)
				DeferCleanup(closeStreamer)
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				DeferCleanup(
					func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) },
				)
				time.Sleep(20 * time.Millisecond)
				w := MustOpen(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           []channel.Key{inputCh.Key()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				write = func(samples ...int32) {
					GinkgoHelper()
					Expect(w.Write(
						frame.NewUnary(inputCh.Key(), telem.NewSeriesV(samples...)),
					)).To(BeTrue())
				}
				settle = func() {
					GinkgoHelper()
					write(2)
					for settled := 0; settled < len(outputs); {
						var fr framer.StreamerResponse
						Eventually(responses).Should(Receive(&fr))
						for _, key := range outputs {
							if fr.Frame.Get(key).Len() > 0 {
								settled++
							}
						}
					}
				}
				return logs, write, settle
			}

			It("Should log one line for a node that fails with one error on each cycle",
				func(ctx SpecContext) {
					logs, write, settle := run(ctx, "divide")
					for range 20 {
						write(0)
					}
					settle()
					Expect(logs.FilterMessage(message).Len()).To(Equal(1))
				},
			)

			It(
				"Should log an error again after 5 s, with the count of failures not logged",
				func(ctx SpecContext) {
					logs, write, settle := run(ctx, "divide")
					for range 20 {
						write(0)
					}
					settle()
					now.Add(int64(6 * telem.Second))
					write(0)
					settle()
					entries := logs.FilterMessage(message).All()
					Expect(entries).To(HaveLen(2))
					Expect(entries[1].ContextMap()).
						To(HaveKeyWithValue("skipped", int64(19)))
				},
			)

			It("Should log each different error of one node", func(ctx SpecContext) {
				logs, write, settle := run(ctx, "divide")
				for range 10 {
					write(0)
					write(0, 0)
				}
				settle()
				Expect(logs.FilterMessage(message).Len()).To(Equal(2))
			})

			It("Should log at most 10 different errors of one node inside 5 s",
				func(ctx SpecContext) {
					logs, write, settle := run(ctx, "divide")
					for count := 1; count <= 12; count++ {
						write(make([]int32, count)...)
					}
					settle()
					Expect(logs.FilterMessage(message).Len()).To(Equal(10))
				},
			)

			It("Should limit the lines of each node apart from the other nodes",
				func(ctx SpecContext) {
					logs, write, settle := run(ctx, "divide_a", "divide_b")
					for range 20 {
						write(0)
					}
					settle()
					entries := logs.FilterMessage(message).All()
					Expect(entries).To(HaveLen(2))
					Expect(entries[0].ContextMap()["node"]).
						ToNot(Equal(entries[1].ContextMap()["node"]))
				},
			)
		})
	})

	Describe("Channel Trigger Alignment", func() {
		// Stage-entry Reset anchors the trigger's mark to the last buffered series, so
		// arrival-timed sessions poison it only when buffered before watch entry; the
		// while-watching entry covers the injection ordering after entry.
		DescribeTable("fires channel-triggered transitions across writer sessions",
			func(ctx SpecContext, rogueSessions int, roguesAfterEntry bool) {
				suffix := uuid.New().String()[:8]
				p3 := &channel.Channel{
					Name:     "trig_align_p3_" + suffix,
					DataType: telem.Float32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, p3)
				})).To(Succeed())
				goCh := &channel.Channel{
					Name:     "trig_align_go_" + suffix,
					Virtual:  true,
					DataType: telem.Uint8T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, goCh)
				})).To(Succeed())
				marker := &channel.Channel{
					Name:     "trig_align_marker_" + suffix,
					Virtual:  true,
					DataType: telem.Uint8T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, marker)
				})).To(Succeed())

				prog := arc.Text{
					Raw: fmt.Sprintf(`
						sequence cooldown() {
							stage watch {
								(%s < 10) => done
							}
							stage done {
								1 -> %s
							}
						}

						%s => cooldown()
					`, p3.Name, marker.Name, goCh.Name),
				}

				p3Out, closeP3 := openTestStreamer(ctx, channel.Keys{p3.Key()}, 10)
				defer closeP3()
				markerOut, closeMarker := openTestStreamer(
					ctx,
					channel.Keys{marker.Key()},
					2,
				)
				defer closeMarker()

				t := newTask(ctx, newTextFactory(ctx, prog))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

				// Stamps after wall-clock entry, or the watch stage drops them.
				base := telem.Now()
				at := func(s int) telem.TimeStamp {
					return base + telem.TimeStamp(s)*telem.SecondTS
				}

				By("Streaming p3 above the threshold from the sim session")
				sim1, simKeys := openTimed(ctx, framer.WriterConfig{
					Keys: channel.Keys{p3.Key()}, Start: at(10),
				})
				Expect(sim1.Write(frame.NewMulti(
					simKeys,
					[]telem.Series{
						telem.NewSeriesV(at(10), at(11), at(12), at(13)),
						telem.NewSeriesV[float32](500, 500, 500, 500),
					},
				))).To(BeTrue())
				Eventually(p3Out).Should(Receive())
				Expect(sim1.Close()).To(Succeed())

				enterWatch := func() {
					GinkgoHelper()
					time.Sleep(50 * time.Millisecond)
					goW := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{goCh.Key()},
						Start:          telem.Now(),
						ControlSubject: testSubject,
					}))
					Expect(
						goW.Write(
							frame.NewUnary(goCh.Key(), telem.NewSeriesV[uint8](1)),
						),
					).To(BeTrue())
					Expect(goW.Close()).To(Succeed())
					time.Sleep(50 * time.Millisecond)
				}

				if roguesAfterEntry {
					By("Entering the watch stage before the arrival-timed sessions")
					enterWatch()
				}

				By("Running arrival-timed sessions on p3")
				for i := range rogueSessions {
					wR := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{p3.Key()},
						Start:          at(15 + i),
						ArrivalTimed:   new(true),
						ControlSubject: testSubject,
					}))
					Expect(wR.Write(frame.NewUnary(
						p3.Key(),
						telem.NewSeriesV[float32](500),
					))).To(BeTrue())
					Eventually(p3Out).Should(Receive())
					Expect(wR.Close()).To(Succeed())
				}

				if !roguesAfterEntry {
					By(
						"Entering the watch stage with the arrival-timed sessions buffered",
					)
					enterWatch()
				}

				By("Resuming the sim session with p3 below the threshold")
				sim2, simKeys := openTimed(ctx, framer.WriterConfig{
					Keys: channel.Keys{p3.Key()}, Start: at(40),
				})
				defer func() { Expect(sim2.Close()).To(Succeed()) }()
				for i := range 2 {
					Expect(sim2.Write(frame.NewMulti(
						simKeys,
						[]telem.Series{
							telem.NewSeriesV(at(40 + i)),
							telem.NewSeriesV[float32](0.01),
						},
					))).To(BeTrue())
					Eventually(p3Out).Should(Receive())
				}

				Eventually(markerOut, time.Second*5).Should(Receive(),
					"cooldown transition never fired: on() trigger stalled after arrival-timed sessions")
			},
			Entry("with a single writer session", 0, false),
			Entry("after arrival-timed sessions on the trigger channel", 6, false),
			Entry("with arrival-timed sessions injected while watching", 6, true),
		)
	})

	Describe("Mixed writes to one channel", func() {
		DescribeTable(
			"Should store a body write and a flow write from one cycle in time order",
			func(ctx SpecContext, storedSource bool, program string, expected []uint8) {
				out := createStored(ctx, "mixed_out")
				var src channel.Channel
				if storedSource {
					src = createStored(ctx, "mixed_src")
				} else {
					src = *createVirtualCh(ctx, "mixed_src", telem.Uint8T)
				}
				prog := arc.Text{Raw: strings.NewReplacer(
					"OUT", out.Name,
					"SRC", src.Name,
				).Replace(program)}
				t := newTask(ctx, newTextFactory(ctx, prog))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				time.Sleep(20 * time.Millisecond)

				srcStamp := telem.Now()
				if storedSource {
					fw, keys := openTimed(ctx, framer.WriterConfig{
						Keys: channel.Keys{src.Key()}, Start: srcStamp,
					})
					Expect(fw.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesV(srcStamp), telem.NewSeriesV[uint8](1),
					}))).To(BeTrue())
					Expect(fw.Close()).To(Succeed())
				} else {
					fw := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{src.Key()},
						Start:          srcStamp,
						ControlSubject: testSubject,
					}))
					Expect(fw.Write(frame.NewUnary(
						src.Key(), telem.NewSeriesV[uint8](1),
					))).To(BeTrue())
					Expect(fw.Close()).To(Succeed())
				}

				Eventually(func(g Gomega) {
					values, stamps := readStored(ctx, out)
					g.Expect(values).To(Equal(expected))
					g.Expect(stamps).To(HaveLen(2))
					g.Expect(stamps[1]).To(BeNumerically(">", stamps[0]))
					if storedSource {
						g.Expect(stamps[0]).To(Equal(srcStamp))
					}
				}).Should(Succeed())
			},
			Entry(
				"stored source, func line first",
				true,
				"func vent() {\n    OUT = 2\n}\nSRC -> vent()\nSRC -> OUT\n",
				[]uint8{1, 2},
			),
			Entry(
				"stored source, flow line first",
				true,
				"func vent() {\n    OUT = 2\n}\nSRC -> OUT\nSRC -> vent()\n",
				[]uint8{1, 2},
			),
			Entry(
				"virtual source, func line first",
				false,
				"func vent() {\n    OUT = 2\n}\nSRC -> vent()\nSRC -> OUT\n",
				[]uint8{2, 1},
			),
			Entry(
				"virtual source, flow line first",
				false,
				"func vent() {\n    OUT = 2\n}\nSRC -> OUT\nSRC -> vent()\n",
				[]uint8{1, 2},
			),
			Entry(
				"literal flow in a stage",
				false,
				"func vent() {\n    OUT = 2\n}\n"+
					"sequence main() {\n    stage a {\n        1 -> OUT\n    }\n}\n"+
					"SRC -> vent()\nSRC => main()\n",
				[]uint8{2, 1},
			),
		)

		It(
			"Should store a stage's literal after a body write from the stage it leaves",
			func(ctx SpecContext) {
				out := createStored(ctx, "abort_out")
				start := createVirtualCh(ctx, "abort_start", telem.Uint8T)
				src := createVirtualCh(ctx, "abort_src", telem.Uint8T)
				cmd := createVirtualCh(ctx, "abort_cmd", telem.Uint8T)
				prog := arc.Text{Raw: strings.NewReplacer(
					"OUT", out.Name,
					"START", start.Name,
					"SRC", src.Name,
					"CMD", cmd.Name,
				).Replace(`func guide() {
    OUT = 2
}
sequence main() {
    stage fly {
        SRC -> guide()
        CMD == 1 => abort
    }
    stage abort {
        1 -> OUT
    }
}
START => main()
`)}
				t := newTask(ctx, newTextFactory(ctx, prog))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()
				time.Sleep(20 * time.Millisecond)
				write := func(keys []channel.Key) {
					GinkgoHelper()
					series := make([]telem.Series, len(keys))
					for i := range series {
						series[i] = telem.NewSeriesV[uint8](1)
					}
					fw := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Keys:           keys,
						Start:          telem.Now(),
						ControlSubject: testSubject,
					}))
					Expect(fw.Write(frame.NewMulti(keys, series))).To(BeTrue())
					Expect(fw.Close()).To(Succeed())
				}
				write([]channel.Key{start.Key()})
				time.Sleep(20 * time.Millisecond)
				write([]channel.Key{src.Key(), cmd.Key()})
				Eventually(func(g Gomega) {
					values, stamps := readStored(ctx, out)
					g.Expect(values).To(Equal([]uint8{2, 1}))
					g.Expect(stamps).To(HaveLen(2))
					g.Expect(stamps[1]).To(BeNumerically(">", stamps[0]))
				}).Should(Succeed())
			},
		)
	})

	Describe("Writer start", func() {
		It(
			"Should store a forwarded stamp from before the task started",
			func(ctx SpecContext) {
				src := createStored(ctx, "early_src")
				out := createStored(ctx, "early_out")
				prog := arc.Text{Raw: fmt.Sprintf("%s -> %s\n", src.Name, out.Name)}
				started := telem.Now()
				t := newTask(ctx, newTextFactory(ctx, prog))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

				stamp := started.Add(-telem.Minute)
				fw, keys := openTimed(ctx, framer.WriterConfig{
					Keys: channel.Keys{src.Key()}, Start: stamp,
				})
				defer func() { Expect(fw.Close()).To(Succeed()) }()
				Expect(fw.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV(stamp),
					telem.NewSeriesV[uint8](1),
				}))).To(BeTrue())
				Eventually(func(g Gomega) {
					_, stamps := readStored(ctx, out)
					g.Expect(stamps).To(Equal([]telem.TimeStamp{stamp}))
				}).Should(Succeed())
			},
		)

		It(
			"Should start when stored data covers the start time",
			func(ctx SpecContext) {
				src := createStored(ctx, "covered_src")
				out := createStored(ctx, "covered_out")
				now := telem.Now()
				stored := []telem.TimeStamp{
					now.Add(-telem.Minute),
					now.Add(telem.Minute),
				}
				ow, outKeys := openTimed(ctx, framer.WriterConfig{
					Keys: channel.Keys{out.Key()}, Start: stored[0],
				})
				Expect(ow.Write(frame.NewMulti(outKeys, []telem.Series{
					telem.NewSeries(stored),
					telem.NewSeriesV[uint8](1, 2),
				}))).To(BeTrue())
				MustCommit(ow)
				Expect(ow.Close()).To(Succeed())

				prog := arc.Text{Raw: fmt.Sprintf("%s -> %s\n", src.Name, out.Name)}
				t := newTask(ctx, newTextFactory(ctx, prog))
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				defer func() { Expect(t.Stop(ctx)).To(Succeed()) }()

				stamp := now.Add(2 * telem.Minute)
				sw, srcKeys := openTimed(ctx, framer.WriterConfig{
					Keys: channel.Keys{src.Key()}, Start: stamp,
				})
				defer func() { Expect(sw.Close()).To(Succeed()) }()
				Expect(sw.Write(frame.NewMulti(srcKeys, []telem.Series{
					telem.NewSeriesV(stamp),
					telem.NewSeriesV[uint8](3),
				}))).To(BeTrue())
				Eventually(func(g Gomega) {
					_, stamps := readStored(ctx, out)
					g.Expect(stamps).To(Equal(append(stored, stamp)))
				}).Should(Succeed())
			},
		)
	})

	It("Should run a program that uses a str series", func(ctx SpecContext) {
		out := createVirtualCh(ctx, "str_series_out", telem.StringT)
		responses, stop := openTestStreamer(ctx, channel.Keys{out.Key()}, 10)
		DeferCleanup(stop)
		prog := arc.Text{Raw: fmt.Sprintf(`
			func unused(s series str) series str {
				t series str $= []
				t = s[1:]
				t[0] += "x"
				return t
			}
			func output() {
				names := ["a", "b"] + "c"
				names[0] = "d"
				same := names != ["d", "d"]
				r := f"{same[1]}"
				for name := names {
					r = r + " " + name
				}
				%s = r
			}
			interval(period=50ms) -> output()
		`, out.Name)}
		startText(ctx, prog, "test-str-series")
		Eventually(func(g Gomega) {
			var res framer.StreamerResponse
			g.Expect(responses).To(Receive(&res))
			g.Expect(res.Frame.Get(out.Key()).Series).To(HaveLen(1))
			g.Expect(res.Frame.Get(out.Key()).Series[0].Unmarshal[string]()).
				To(Equal([]string{"true d bc"}))
		}).Should(Succeed())
	})

	Describe("Flows into a channel of another data type", func() {
		// startFlow starts a task that flows in to out, and returns the task and a
		// stream of the responses of out.
		startFlow := func(
			ctx SpecContext,
			in, out *channel.Channel,
		) (task.Task, <-chan framer.StreamerResponse) {
			GinkgoHelper()
			svcTask := task.Task{
				Key:    uuid.New(),
				Name:   "test-convert-flow",
				Type:   arctask.Type,
				Rack:   new(testRack),
				Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
			}
			createTask(ctx, svcTask)
			prog := arc.Text{Raw: in.Name + " -> " + out.Name}
			t := MustSucceed(
				newTextFactory(ctx, prog).ConfigureTask(ctx, svcTask, "cmd-1"),
			)
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
			responses, stop := openTestStreamer(ctx, channel.Keys{out.Key()}, 10)
			DeferCleanup(stop)
			time.Sleep(20 * time.Millisecond)
			return svcTask, responses
		}
		write := func(ctx SpecContext, ch *channel.Channel, s telem.Series) {
			GinkgoHelper()
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:           []channel.Key{ch.Key()},
				Start:          telem.Now(),
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(ch.Key(), s))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		// received returns the first series of ch that responses sends.
		received := func(
			responses <-chan framer.StreamerResponse,
			ch *channel.Channel,
		) telem.Series {
			GinkgoHelper()
			var s telem.Series
			Eventually(func(g Gomega) {
				var res framer.StreamerResponse
				g.Expect(responses).To(Receive(&res))
				series := res.Frame.Get(ch.Key()).Series
				g.Expect(series).ToNot(BeEmpty())
				s = series[0]
			}).Should(Succeed())
			return s
		}

		It("Should write a uuid flow into a uuid channel as uuids", func(
			ctx SpecContext,
		) {
			in := createVirtualCh(ctx, "uuid_flow_in", telem.UUIDT)
			out := createVirtualCh(ctx, "uuid_flow_out", telem.UUIDT)
			_, responses := startFlow(ctx, in, out)
			id := uuid.New()
			write(ctx, in, telem.NewSeriesV(id))
			got := received(responses, out)
			Expect(got.DataType).To(Equal(telem.UUIDT))
			Expect(got.Data).To(Equal(telem.NewSeriesV(id).Data))
		})

		DescribeTable("Should write a text flow in the data type of its target",
			func(ctx SpecContext, from, to telem.DataType) {
				in := createVirtualCh(ctx, "text_flow_in", from)
				out := createVirtualCh(ctx, "text_flow_out", to)
				_, responses := startFlow(ctx, in, out)
				text := telem.NewSeriesV(`{"a":1}`).Data
				write(ctx, in, telem.Series{DataType: from, Data: text})
				got := received(responses, out)
				Expect(got.DataType).To(Equal(to))
				Expect(got.Data).To(Equal(text))
			},
			Entry("string to JSON", telem.StringT, telem.JSONT),
			Entry("JSON to JSON", telem.JSONT, telem.JSONT),
			Entry("JSON to string", telem.JSONT, telem.StringT),
		)

		It("Should report a string that is not a uuid and keep running", func(
			ctx SpecContext,
		) {
			in := createVirtualCh(ctx, "text_uuid_in", telem.StringT)
			out := createVirtualCh(ctx, "text_uuid_out", telem.UUIDT)
			svcTask, responses := startFlow(ctx, in, out)
			write(ctx, in, telem.NewSeriesV("not-a-uuid"))
			Eventually(func(g Gomega) {
				var stat task.Status
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](svcTask.ResourceID())).
					Entry(&stat).Exec(ctx, db)).To(Succeed())
				g.Expect(stat.Description).To(SatisfyAll(
					ContainSubstring(out.Name),
					ContainSubstring(`"not-a-uuid"`),
				))
				g.Expect(stat.Details.Running).To(BeTrue())
			}).Should(Succeed())
			id := uuid.New()
			write(ctx, in, telem.NewSeriesV(id.String()))
			got := received(responses, out)
			Expect(got.DataType).To(Equal(telem.UUIDT))
			Expect(got.Data).To(Equal(telem.NewSeriesV(id).Data))
		})

		It("Should write a string from a function body into a JSON channel", func(
			ctx SpecContext,
		) {
			out := createVirtualCh(ctx, "body_json_out", telem.JSONT)
			prog := arc.Text{Raw: fmt.Sprintf(`
				func output() {
					%s = "{}"
				}
				interval(period=50ms) -> output()
			`, out.Name)}
			responses, stop := openTestStreamer(ctx, channel.Keys{out.Key()}, 10)
			DeferCleanup(stop)
			time.Sleep(20 * time.Millisecond)
			t := newTask(ctx, newTextFactory(ctx, prog))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
			got := received(responses, out)
			Expect(got.DataType).To(Equal(telem.JSONT))
			Expect(got.Data).To(Equal(telem.NewSeriesV("{}").Data))
		})

		It("Should write the canonical text of a uuid from a function body", func(
			ctx SpecContext,
		) {
			out := createVirtualCh(ctx, "body_uuid_out", telem.UUIDT)
			id := uuid.New()
			prog := arc.Text{Raw: fmt.Sprintf(`
				func output() {
					%s = "%s"
				}
				interval(period=50ms) -> output()
			`, out.Name, id)}
			responses, stop := openTestStreamer(ctx, channel.Keys{out.Key()}, 10)
			DeferCleanup(stop)
			time.Sleep(20 * time.Millisecond)
			t := newTask(ctx, newTextFactory(ctx, prog))
			Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) })
			got := received(responses, out)
			Expect(got.DataType).To(Equal(telem.UUIDT))
			Expect(got.Data).To(Equal(telem.NewSeriesV(id).Data))
		})

		DescribeTable(
			"Should report a read of text from a channel that changed to string",
			func(ctx SpecContext, source string) {
				in := createVirtualCh(ctx, "retyped_in", telem.Float32T)
				out := createVirtualCh(ctx, "retyped_out", telem.Float32T)
				prog := arc.Text{Raw: strings.ReplaceAll(
					strings.ReplaceAll(source, "IN", in.Name),
					"OUT",
					out.Name,
				)}
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-retyped-read",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				t := MustSucceed(
					newTextFactory(ctx, prog).ConfigureTask(ctx, svcTask, "cmd-1"),
				)
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				DeferCleanup(
					func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) },
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channelSvc.NewWriter(tx).Apply(
						ctx,
						in.Key(),
						channel.NewSetAction(channel.SetPayload{
							Path:  []string{"data_type"},
							Value: telem.StringT,
						}),
					)
					return err
				})).To(Succeed())
				in.DataType = telem.StringT
				write(ctx, in, telem.NewSeriesV("hot"))
				Eventually(func(g Gomega) {
					var stat task.Status
					g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](
							svcTask.ResourceID(),
						)).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					g.Expect(stat.Message).To(Equal("Node failed"))
					g.Expect(stat.Description).To(SatisfyAll(
						ContainSubstring(in.Name),
						ContainSubstring("cannot convert a string series to float32"),
					))
					g.Expect(stat.Details.Running).To(BeTrue())
				}).Should(Succeed())
			},
			Entry("in a function body", `
				func double() {
					OUT = IN * 2.0
				}
				interval(period=50ms) -> double()
			`),
			Entry("through a flow", `
				func double() {v f32} f32 {
					return v * 2.0
				}
				IN -> double() -> OUT
			`),
		)

		It("Should report a function body write that does not convert and run on",
			func(ctx SpecContext) {
				bad := createVirtualCh(ctx, "body_bad_uuid", telem.UUIDT)
				in := createVirtualCh(ctx, "body_after_in", telem.Float32T)
				out := createVirtualCh(ctx, "body_after_out", telem.Float32T)
				prog := arc.Text{Raw: fmt.Sprintf(`
					func output() {
						%s = "not-a-uuid"
					}
					interval(period=50ms) -> output()
					%s -> %s
				`, bad.Name, in.Name, out.Name)}
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-body-write",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				responses, stop := openTestStreamer(ctx, channel.Keys{out.Key()}, 10)
				DeferCleanup(stop)
				t := MustSucceed(
					newTextFactory(ctx, prog).ConfigureTask(ctx, svcTask, "cmd-1"),
				)
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				DeferCleanup(
					func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) },
				)
				Eventually(func(g Gomega) {
					var stat task.Status
					g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](
							svcTask.ResourceID(),
						)).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					g.Expect(stat.Message).To(Equal("Node failed"))
					g.Expect(stat.Description).To(SatisfyAll(
						ContainSubstring(bad.Name),
						ContainSubstring(`"not-a-uuid"`),
					))
					g.Expect(stat.Details.Running).To(BeTrue())
				}).Should(Succeed())
				// out takes only what in carries, so a sample on out shows that the
				// task still writes after the failed write.
				write(ctx, in, telem.NewSeriesV[float32](7))
				Expect(received(responses, out).Data).
					To(Equal(telem.NewSeriesV[float32](7).Data))
			},
		)

		It("Should drop a function body write that does not convert and run the rest",
			func(ctx SpecContext) {
				first := createVirtualCh(ctx, "body_partial_first", telem.Float32T)
				bad := createVirtualCh(ctx, "body_partial_bad", telem.UUIDT)
				later := createVirtualCh(ctx, "body_partial_later", telem.Float32T)
				prog := arc.Text{Raw: fmt.Sprintf(`
					func output() {
						%s = 1.0
						%s = "not-a-uuid"
						%s = 2.0
					}
					interval(period=50ms) -> output()
				`, first.Name, bad.Name, later.Name)}
				svcTask := task.Task{
					Key:    uuid.New(),
					Name:   "test-body-partial",
					Type:   arctask.Type,
					Rack:   new(testRack),
					Config: configToMap(arctask.Config{ArcKey: uuid.New()}),
				}
				createTask(ctx, svcTask)
				keys := channel.Keys{first.Key(), bad.Key(), later.Key()}
				responses, stop := openTestStreamer(ctx, keys, 10)
				DeferCleanup(stop)
				t := MustSucceed(
					newTextFactory(ctx, prog).ConfigureTask(ctx, svcTask, "cmd-1"),
				)
				Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
				DeferCleanup(
					func(ctx SpecContext) { Expect(t.Stop(ctx)).To(Succeed()) },
				)
				written := map[channel.Key]telem.Series{}
				Eventually(func(g Gomega) {
					var res framer.StreamerResponse
					g.Expect(responses).To(Receive(&res))
					for _, key := range keys {
						if series := res.Frame.Get(key).Series; len(series) > 0 {
							written[key] = series[0]
						}
					}
					g.Expect(written).To(HaveKey(first.Key()))
					g.Expect(written).To(HaveKey(later.Key()))
				}).Should(Succeed())
				Expect(written).ToNot(HaveKey(bad.Key()))
				Expect(written[first.Key()].Data).
					To(Equal(telem.NewSeriesV[float32](1).Data))
				Expect(written[later.Key()].Data).
					To(Equal(telem.NewSeriesV[float32](2).Data))
				Eventually(func(g Gomega) {
					var stat task.Status
					g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](
							svcTask.ResourceID(),
						)).
						Entry(&stat).Exec(ctx, db)).To(Succeed())
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Node failed"))
					g.Expect(stat.Description).To(SatisfyAll(
						ContainSubstring(bad.Name),
						ContainSubstring(`"not-a-uuid"`),
					))
					g.Expect(stat.Details.Running).To(BeTrue())
				}).Should(Succeed())
			},
		)
	})
})

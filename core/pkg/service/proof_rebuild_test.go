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
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
	"uuid"

	"github.com/cockroachdb/pebble/v2"
	mochi "github.com/mochi-mqtt/server/v2"
	mochiauth "github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// proofCore is a whole Core on a data directory: storage, distribution, and services,
// with its tasks started.
type proofCore struct {
	node testutil.Node
	svc  *service.Layer
	logs *observer.ObservedLogs
	stop func()
}

// startProofCore starts a Core on dir, as core/cmd/start does.
func startProofCore(dir string, cfgs ...service.LayerConfig) *proofCore {
	GinkgoHelper()
	life := context.WithoutCancel(GinkgoT().Context())
	clocks := MustSucceed(distchannel.NewClockLease(distchannel.ClockLeaseConfig{
		ErrorHandler: func(err error) { GinkgoWriter.Println("clock lease:", err) },
	}))
	st := MustSucceed(storage.OpenLayer(life, storage.LayerConfig{
		Dirname:     dir,
		Version:     "0.63.0",
		LogFileSize: storagetestutil.LogFileSize,
		ErrorHandler: func(err error) {
			GinkgoWriter.Printf("storage fault in %s: %v\n", filepath.Base(dir), err)
		},
		ClockKeys: func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
			keys, err := clocks.Take(ctx, n)
			return keys.Uint32(), err
		},
	}))
	stopStorage := GoRun(life, st.Run)
	n := testutil.OpenNode(life, distribution.LayerConfig{Storage: st})
	zcore, logs := observer.New(zap.InfoLevel)
	logger := MustSucceed(
		alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(zcore)}),
	)
	l := MustSucceed(layer.Open(life, n, append(cfgs, service.LayerConfig{
		Instrumentation: alamos.New("proof", alamos.WithLogger(logger)),
	})...))
	clocks.Bind(n.Channel)
	if st.Update != nil {
		GinkgoWriter.Printf("%s: the open started an update\n", filepath.Base(dir))
		Expect(st.Update.Commit()).To(Succeed())
	}
	lifetimes := lifetime.NewStack()
	l.Start(life, lifetimes)
	Eventually(l.Signals.Ready()).WithTimeout(30 * time.Second).Should(BeClosed())
	Eventually(func() int {
		return logs.FilterMessage("configured existing tasks").Len()
	}).WithTimeout(30 * time.Second).Should(Equal(1))
	c := &proofCore{node: n, svc: l, logs: logs}
	c.stop = sync.OnceFunc(func() {
		Expect(lifetimes.Stop(life)).To(Succeed())
		Expect(n.Close()).To(Succeed())
		Expect(stopStorage()).To(Succeed())
		Expect(st.Close(life)).To(Succeed())
	})
	DeferCleanup(c.stop)
	return c
}

// backupTo copies the key-value store of the running Core to a new data directory.
func (c *proofCore) backupTo(name string) string {
	GinkgoHelper()
	dir := filepath.Join(GinkgoT().TempDir(), name)
	Expect(os.Mkdir(dir, 0o700)).To(Succeed())
	kv, ok := c.node.Storage.KV.(interface {
		Checkpoint(dir string, opts ...pebble.CheckpointOption) error
	})
	Expect(ok).To(BeTrue())
	start := time.Now()
	Expect(kv.Checkpoint(filepath.Join(dir, "kv"), pebble.WithFlushedWAL())).
		To(Succeed())
	GinkgoWriter.Printf("checkpoint of the running Core took %v\n", time.Since(start))
	return dir
}

// ownRack returns the rack on which the Core itself reads and writes devices.
func (c *proofCore) ownRack(ctx context.Context) (key rack.Key) {
	GinkgoHelper()
	Eventually(func(g Gomega) {
		var tasks []task.Task
		g.Expect(c.svc.Task.NewRetrieve().Entries(&tasks).Exec(ctx, c.node.DB)).
			To(Succeed())
		for _, t := range tasks {
			if t.Type == "mqtt_scan" && t.Rack != nil {
				key = *t.Rack
			}
		}
		g.Expect(key).ToNot(BeZero())
	}).WithTimeout(10 * time.Second).Should(Succeed())
	return key
}

func (c *proofCore) channel(ctx context.Context, name string) channel.Channel {
	GinkgoHelper()
	var ch channel.Channel
	Expect(c.svc.Channel.NewRetrieve().Where(channel.MatchPaths(name)).Entry(&ch).
		Exec(ctx, c.node.DB)).To(Succeed())
	return ch
}

// write stores one sample per second from start, through the framer service.
func (c *proofCore) write(
	ctx context.Context,
	ch channel.Channel,
	mode framer.WriterMode,
	start telem.TimeStamp,
	values ...float64,
) error {
	GinkgoHelper()
	w, err := c.svc.Framer.OpenWriter(ctx, framer.WriterConfig{
		Keys:           channel.Keys{ch.Key()},
		Start:          start,
		Mode:           mode,
		ControlSubject: control.Subject{Key: uuid.New().String(), Name: "proof"},
	})
	if err != nil {
		return err
	}
	stamps := make([]telem.TimeStamp, len(values))
	for i := range stamps {
		stamps[i] = start + telem.TimeStamp(i)*telem.SecondTS
	}
	_, writeErr := w.Write(frame.NewMulti(
		channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
		[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
	))
	if err := w.Close(); err != nil {
		return err
	}
	return writeErr
}

// read returns the stored samples of ch and their times.
func (c *proofCore) read(
	ctx context.Context,
	ch channel.Channel,
) (values []float64, times []telem.TimeStamp) {
	GinkgoHelper()
	it := MustSucceed(c.svc.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys: channel.Keys{ch.Key()}, Bounds: telem.TimeRangeMax,
	}))
	defer func() { Expect(it.Close()).To(Succeed()) }()
	for ok := it.SeekFirst() && it.Next(telem.TimeSpanMax); ok; ok = it.Next(
		telem.TimeSpanMax,
	) {
		fr := it.Value()
		frTimes := fr.Times()
		for i, key := range fr.RawKeys() {
			if key == ch.Key() {
				values = append(values, fr.RawSeriesAt(i).Unmarshal[float64]()...)
				times = append(times, frTimes[i].Unmarshal[telem.TimeStamp]()...)
			}
		}
	}
	return values, times
}

// printTasks prints each stored task and what its status says.
func (c *proofCore) printTasks(ctx context.Context, title string) map[string]bool {
	GinkgoHelper()
	var tasks []task.Task
	Expect(c.svc.Task.NewRetrieve().Entries(&tasks).Exec(ctx, c.node.DB)).To(Succeed())
	isRunning := make(map[string]bool, len(tasks))
	GinkgoWriter.Printf("%s: %d tasks\n", title, len(tasks))
	for _, t := range tasks {
		var stats []task.Status
		Expect(c.svc.Status.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](task.ResourceID(t.Key))).
			Entries(&stats).Exec(ctx, c.node.DB)).To(Succeed())
		for _, s := range stats {
			isRunning[t.Name] = s.Details.Running
			GinkgoWriter.Printf(
				"  %-22s %-18s auto_start=%-5v running=%-5v %s: %s %s\n",
				t.Name, t.Type, t.Config["auto_start"], s.Details.Running,
				s.Variant, s.Message, s.Description,
			)
		}
	}
	return isRunning
}

// proofBroker is an MQTT broker outside the Cores. It records who connects to it.
type proofBroker struct {
	mochi.HookBase
	port     int
	mu       sync.Mutex
	connects []string
}

func (*proofBroker) ID() string { return "proof" }

func (*proofBroker) Provides(b byte) bool {
	return b == mochi.OnSessionEstablished || b == mochi.OnDisconnect
}

func (b *proofBroker) OnSessionEstablished(cl *mochi.Client, _ packets.Packet) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.connects = append(b.connects, "connect "+cl.ID)
}

func (b *proofBroker) OnDisconnect(cl *mochi.Client, err error, _ bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	reason := "clean"
	if err != nil {
		reason = err.Error()
	}
	b.connects = append(b.connects, "disconnect "+cl.ID+": "+reason)
}

func (b *proofBroker) seen() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.connects...)
}

func startProofBroker() *proofBroker {
	GinkgoHelper()
	b := &proofBroker{}
	server := mochi.New(&mochi.Options{Logger: slog.New(slog.DiscardHandler)})
	Expect(server.AddHook(new(mochiauth.AllowHook), nil)).To(Succeed())
	Expect(server.AddHook(b, nil)).To(Succeed())
	tcp := listeners.NewTCP(
		listeners.Config{ID: "t", Type: "tcp", Address: "127.0.0.1:0"},
	)
	Expect(server.AddListener(tcp)).To(Succeed())
	Expect(server.Serve()).To(Succeed())
	_, port := MustSucceed2(net.SplitHostPort(tcp.Address()))
	b.port = MustSucceed(strconv.Atoi(port))
	DeferCleanup(server.Close)
	return b
}

var _ = Describe(
	"Proof 1: a whole Core rebuilt from the records of a running one",
	func() {
		const base = 1_000 * telem.SecondTS

		// createReadTask creates a task that reads topic of dev into a new channel.
		createReadTask := func(
			ctx context.Context,
			c *proofCore,
			dev mqttbroker.Broker,
			name string,
			autoStart bool,
		) task.Task {
			GinkgoHelper()
			ch := channel.Channel{Name: name + "_value", DataType: telem.Float64T}
			field := icd.JSONField{Variant: icd.FloatJSONField{}}
			field.SetBase(icd.JSONBaseField{Key: uuid.New(), Name: "v", Scale: 1})
			msg := icd.Message{Key: uuid.New(), Name: "m", Payload: icd.Payload{
				Variant: icd.JSONPayload{Fields: []icd.JSONField{field}},
			}}
			ic := icd.ICD{Name: name + "_icd", Messages: []icd.Message{msg}}
			t := task.Task{
				Name: name,
				Type: mqtt.ReadTaskType,
				Rack: new(c.ownRack(ctx)),
			}
			Expect(c.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := c.svc.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
					return err
				}
				if err := icdtestutil.Create(ctx, tx, c.svc.ICD, &ic); err != nil {
					return err
				}
				t.Config = msgpack.EncodedJSON{
					"auto_start": autoStart,
					"device":     dev.Key,
					"entries": []any{map[string]any{
						"key": name, "type": "plain", "topic": "plant/" + name,
						"icd": ic.Key,
						"messages": []any{map[string]any{
							"message": msg.Key,
							"bindings": []any{map[string]any{
								"field": field.Base().Key, "channel": ch.Key(),
							}},
						}},
					}},
				}
				return c.svc.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			return t
		}
		start := func(ctx context.Context, c *proofCore, t task.Task) {
			GinkgoHelper()
			cmdKey := c.svc.Task.CommandChannelKey()
			w := MustSucceed(c.svc.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:  channel.Keys{cmdKey},
				Start: telem.Now(),
				ControlSubject: control.Subject{
					Key:  uuid.New().String(),
					Name: "person",
				},
			}))
			Expect(w.Write(frame.NewUnary(cmdKey, MustSucceed(telem.NewJSONSeriesV(
				task.Command{Task: t.Key, Type: "start", Key: uuid.New().String()},
			))))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}

		It("takes new and older samples in its original channels, and shows what acts "+
			"by itself", func(ctx SpecContext) {
			broker := startProofBroker()
			a := startProofCore(filepath.Join(GinkgoT().TempDir(), "a"))
			own := a.ownRack(ctx)
			pressure := channel.Channel{Name: "pressure", DataType: telem.Float64T}
			dev := mqttbroker.Broker{Rack: own, Name: "Plant broker"}
			dev.SetDefaults()
			dev.Address.Host, dev.Address.Port = "127.0.0.1", new(uint16(broker.port))
			Expect(a.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := a.svc.MQTT.Brokers.NewWriter(tx).
					Create(ctx, &dev); err != nil {
					return err
				}
				return a.svc.Channel.NewWriter(tx).Create(ctx, &pressure)
			})).To(Succeed())
			Expect(
				a.write(ctx, pressure, framer.WriterModePersistStream, base, 1, 2, 3),
			).
				To(Succeed())
			wantA, timesA := a.read(ctx, pressure)
			Expect(wantA).To(Equal([]float64{1, 2, 3}))

			auto := createReadTask(ctx, a, dev, "auto_task", true)
			byHand := createReadTask(ctx, a, dev, "hand_task", false)
			createReadTask(ctx, a, dev, "never_started", false)
			start(ctx, a, auto)
			start(ctx, a, byHand)
			Eventually(func(g Gomega) {
				isRunning := a.printTasks(ctx, "A")
				g.Expect(isRunning["auto_task"]).To(BeTrue())
				g.Expect(isRunning["hand_task"]).To(BeTrue())
			}).WithTimeout(20 * time.Second).WithPolling(time.Second).Should(Succeed())
			GinkgoWriter.Println("broker saw, before the copy:", broker.seen())

			dir := a.backupTo("b")
			// A goes on after the copy: these are the changes that the backup misses.
			Expect(a.write(
				ctx,
				pressure,
				framer.WriterModePersistStream,
				base+100*telem.SecondTS,
				4,
				5,
			)).To(Succeed())

			before := len(broker.seen())
			b := startProofCore(dir)
			opened := telem.Now()
			GinkgoWriter.Printf(
				"identity: cluster key A %v, B %v\n",
				a.node.Identity.Key,
				b.node.Identity.Key,
			)
			var isRunning map[string]bool
			Eventually(func() bool {
				isRunning = b.printTasks(ctx, "B")
				return isRunning["auto_task"]
			}).WithTimeout(20 * time.Second).WithPolling(time.Second).Should(BeTrue())
			time.Sleep(3 * time.Second)
			isRunning = b.printTasks(ctx, "B after 3 s, with no command from a person")
			GinkgoWriter.Printf(
				"RESULT tasks on B: auto=%v by hand=%v never started=%v\n",
				isRunning["auto_task"],
				isRunning["hand_task"],
				isRunning["never_started"],
			)
			for _, e := range broker.seen()[before:] {
				GinkgoWriter.Println("broker saw, after the start of B:", e)
			}
			for _, e := range b.logs.All() {
				if e.Level >= zap.WarnLevel {
					GinkgoWriter.Printf(
						"B logged %s: %s %v\n",
						e.Level,
						e.Message,
						e.ContextMap(),
					)
				}
			}

			same := b.channel(ctx, "pressure")
			GinkgoWriter.Printf(
				"pressure: key %d on A, %d on B\n",
				pressure.Key(),
				same.Key(),
			)
			Expect(same.Key()).To(Equal(pressure.Key()))
			empty, _ := b.read(ctx, same)
			Expect(empty).To(BeEmpty())
			now := opened + telem.SecondTS
			// A live writer stays open on the channel while a second one writes behind
			// it.
			live := MustSucceed(b.svc.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:             channel.Keys{same.Key()},
				Start:            now,
				EnableAutoCommit: new(true),
				ControlSubject: control.Subject{
					Key:  uuid.New().String(),
					Name: "live",
				},
			}))
			writeLive := func(at telem.TimeStamp, value float64) {
				GinkgoHelper()
				Expect(live.Write(frame.NewMulti(
					channel.Keys{live.Clocks()[same.Key()], same.Key()},
					[]telem.Series{telem.NewSeriesV(at), telem.NewSeriesV(value)},
				))).To(BeTrue())
			}
			writeLive(now, 10)
			Expect(b.write(
				ctx, same, framer.WriterModePersistOnly, base+100*telem.SecondTS, 4, 5,
			)).To(Succeed())
			Expect(b.write(ctx, same, framer.WriterModePersistOnly, base, 1, 2, 3)).
				To(Succeed())
			writeLive(now+telem.SecondTS, 11)
			Expect(live.Close()).To(Succeed())
			values, times := b.read(ctx, same)
			GinkgoWriter.Println("RESULT pressure on B:", values, times)
			Expect(values).To(Equal([]float64{1, 2, 3, 4, 5, 10, 11}))
			Expect(times[:3]).To(Equal(timesA))
			b.stop()

			again := startProofCore(dir)
			values, _ = again.read(ctx, same)
			Expect(values).To(Equal([]float64{1, 2, 3, 4, 5, 10, 11}))
			again.printTasks(ctx, "B, second start")
			var channels []channel.Channel
			Expect(again.svc.Channel.NewRetrieve().Entries(&channels).
				Exec(ctx, again.node.DB)).To(Succeed())
			for _, ch := range channels {
				if ch.Virtual ||
					ch.DataType != telem.Float64T && ch.DataType != telem.Float32T {
					continue
				}
				if tr, err := again.node.Storage.TS.Read(
					ctx, telem.TimeRangeMax, cesium.ChannelKey(ch.Key()),
				); err == nil && len(tr.Get(cesium.ChannelKey(ch.Key())).Series) > 0 {
					GinkgoWriter.Printf("holds samples on B: %s\n", ch.Name)
				}
			}
		}, SpecTimeout(3*time.Minute))

		It("does not open with a new secrets key", func(ctx SpecContext) {
			a := startProofCore(filepath.Join(GinkgoT().TempDir(), "a"))
			dir := a.backupTo("b")
			st := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
				Dirname:     dir,
				Version:     "0.63.0",
				LogFileSize: storagetestutil.LogFileSize,
			}))
			stop := GoRun(ctx, st.Run)
			n := testutil.OpenNode(ctx, distribution.LayerConfig{Storage: st})
			_, err := layer.Open(
				ctx,
				n,
				service.LayerConfig{SecretsKey: secret.EncryptionKey{2}},
			)
			GinkgoWriter.Println("RESULT open with another secrets key:", err)
			Expect(err).To(MatchError(ContainSubstring("secrets key does not match")))
			Expect(n.Close()).To(Succeed())
			Expect(stop()).To(Succeed())
			Expect(st.Close(ctx)).To(Succeed())
		})
	},
)

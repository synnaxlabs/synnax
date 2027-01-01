// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt_test

import (
	"context"
	"log/slog"
	"net"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttbroker "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// testReconnectInterval is the reconnect interval of the factories of specs, so a spec
// that drops the clients of the broker waits less for them to connect again. Each
// attempt waits twice as long as the one before it, so the attempts come 0.2, 0.6, and
// 1.4 s after a drop. With the default of 1 s, only one attempt comes in the first 2 s.
const testReconnectInterval = 200 * time.Millisecond

// runFactory opens a factory with cfg and runs it until the spec ends.
func runFactory(cfg mqtt.FactoryConfig) *mqtt.Factory {
	GinkgoHelper()
	f := MustOpen(mqtt.OpenFactory(cfg))
	StartRun(f.Run)
	return f
}

func newFactory(queueSize int) driver.Factory {
	GinkgoHelper()
	return runFactory(factoryConfig(queueSize))
}

// factoryConfig returns the config of a factory whose read tasks queue queueSize
// messages.
func factoryConfig(queueSize int) mqtt.FactoryConfig {
	return mqtt.FactoryConfig{
		Brokers:     mqttSvc.Brokers,
		Secret:      secretSvc,
		Certificate: certSvc,
		Channel:     channelSvc,
		Framer:      framerSvc,
		DB:          db, Status: statusSvc, ICD: icdSvc,
		QueueSize:         queueSize,
		ReconnectInterval: testReconnectInterval,
	}
}

// shortSkipHold is the warning hold of a factory from newShortHoldFactory. A spec waits
// up to 4 times it for a warning to clear, which is still less than the default hold.
const shortSkipHold = time.Second

// newShortHoldFactory returns a factory whose tasks warn for shortSkipHold after they
// last skip a message or drop a command.
func newShortHoldFactory() driver.Factory {
	GinkgoHelper()
	return runFactory(mqtt.FactoryConfig{
		Brokers:     mqttSvc.Brokers,
		Secret:      secretSvc,
		Certificate: certSvc,
		Channel:     channelSvc,
		Framer:      framerSvc,
		DB:          db, Status: statusSvc, ICD: icdSvc,
		QueueSize: 64,
		SkipHold:  shortSkipHold,
	})
}

// publishWatchers returns the count of goroutines that watch a publish of a session.
func publishWatchers() int {
	stacks := make([]byte, 1<<22)
	n := runtime.Stack(stacks, true)
	return strings.Count(string(stacks[:n]), "(*session).Publish.func")
}

// stalledToken is the token of a publish that a connection drop strands in Paho.
type stalledToken struct{}

func (stalledToken) Wait() bool                     { return false }
func (stalledToken) WaitTimeout(time.Duration) bool { return false }
func (stalledToken) Done() <-chan struct{}          { return nil }
func (stalledToken) Error() error                   { return nil }

// publishStall strands one Paho publish, which reaches that state only on a connection
// drop that lands inside the call. Its factory gives every connection a real client.
type publishStall struct {
	// armed makes the next publish stall.
	armed atomic.Bool
	// stalled is true once a publish stalled.
	stalled atomic.Bool
	// blocks makes the stalled publish block until release, in place of returning a
	// token that never completes.
	blocks bool
	// subscribe makes the next subscribe of a new connection return a token that never
	// completes, and turns false then.
	subscribe atomic.Bool
	// operationTimeout is the operation timeout of the factory. Zero keeps the default.
	operationTimeout time.Duration
	release          func()
	waiter           chan struct{}
}

func newPublishStall(blocks bool) *publishStall {
	waiter := make(chan struct{})
	return &publishStall{
		blocks:  blocks,
		waiter:  waiter,
		release: sync.OnceFunc(func() { close(waiter) }),
	}
}

func (s *publishStall) factory() driver.Factory {
	GinkgoHelper()
	return runFactory(mqtt.FactoryConfig{
		Brokers:     mqttSvc.Brokers,
		Secret:      secretSvc,
		Certificate: certSvc,
		Channel:     channelSvc,
		Framer:      framerSvc,
		DB:          db, Status: statusSvc, ICD: icdSvc,
		QueueSize:         64,
		OperationTimeout:  s.operationTimeout,
		ReconnectInterval: testReconnectInterval,
		NewClient: func(opts *paho.ClientOptions) paho.Client {
			return &stallingClient{Client: paho.NewClient(opts), stall: s}
		},
	})
}

type stallingClient struct {
	paho.Client
	stall *publishStall
}

func (c *stallingClient) Publish(
	topic string,
	qos byte,
	retained bool,
	payload any,
) paho.Token {
	if !c.stall.armed.CompareAndSwap(true, false) {
		return c.Client.Publish(topic, qos, retained, payload)
	}
	c.stall.stalled.Store(true)
	if c.stall.blocks {
		<-c.stall.waiter
	}
	return stalledToken{}
}

func (c *stallingClient) SubscribeMultiple(
	filters map[string]byte,
	callback paho.MessageHandler,
) paho.Token {
	if !c.stall.subscribe.CompareAndSwap(true, false) {
		return c.Client.SubscribeMultiple(filters, callback)
	}
	return stalledToken{}
}

// subscribeStall strands the first subscribe of its factory's clients, so a spec can
// act while a session starts.
type subscribeStall struct {
	// stalled is true once a subscribe stalled.
	stalled atomic.Bool
	// operationTimeout is the operation timeout of the factory. Zero keeps the default.
	operationTimeout time.Duration
}

func (s *subscribeStall) factory() driver.Factory {
	GinkgoHelper()
	return runFactory(mqtt.FactoryConfig{
		Brokers:     mqttSvc.Brokers,
		Secret:      secretSvc,
		Certificate: certSvc,
		Channel:     channelSvc,
		Framer:      framerSvc,
		DB:          db, Status: statusSvc, ICD: icdSvc,
		QueueSize:         64,
		OperationTimeout:  s.operationTimeout,
		ReconnectInterval: testReconnectInterval,
		NewClient: func(opts *paho.ClientOptions) paho.Client {
			return &subscribeStallingClient{Client: paho.NewClient(opts), stall: s}
		},
	})
}

type subscribeStallingClient struct {
	paho.Client
	stall *subscribeStall
}

func (c *subscribeStallingClient) Subscribe(
	topic string,
	qos byte,
	callback paho.MessageHandler,
) paho.Token {
	if !c.stall.stalled.CompareAndSwap(false, true) {
		return c.Client.Subscribe(topic, qos, callback)
	}
	return stalledToken{}
}

// heldCall holds the first call of one kind of its factory's clients until release
// closes. The client is a real one, so it fails or blocks the call as it does when the
// connection closes under it.
type heldCall struct {
	// line is the line that Paho logs in the held call after it checked the connection
	// and before it queues the packet.
	line string
	// queued holds the call at line, in place of before the call. The client then
	// blocks for the write timeout.
	queued bool
	ins    alamos.Instrumentation
	taken  atomic.Bool
	// client receives the client whose call is held.
	client chan paho.Client
	// release closes to let the held call go on.
	release chan struct{}
	// returned closes when the held call returns.
	returned chan struct{}
}

const (
	publishLine     = "sending publish message"
	subscribeLine   = "subscribe packet"
	unsubscribeLine = "sending unsubscribe message"
)

func newHeldCall(line string, queued bool) *heldCall {
	return &heldCall{
		line:     line,
		queued:   queued,
		client:   make(chan paho.Client, 1),
		release:  make(chan struct{}),
		returned: make(chan struct{}),
	}
}

// heldCallTimeout is the operation timeout of the factory of a heldCall. It is longer
// than the default timeout of Eventually, so a start or stop that waits for it fails.
const heldCallTimeout = 3 * time.Second

func (h *heldCall) factory() driver.Factory {
	GinkgoHelper()
	cfg := factoryConfig(64)
	cfg.Instrumentation = h.ins
	cfg.OperationTimeout = heldCallTimeout
	cfg.NewClient = func(opts *paho.ClientOptions) paho.Client {
		c := &holdingClient{held: h}
		if h.queued {
			opts.SetLogger(slog.New(&holdingLogHandler{
				Handler: slog.DiscardHandler, client: c,
			}))
		}
		c.Client = paho.NewClient(opts)
		return c
	}
	return runFactory(cfg)
}

// closeUnder waits for the held call, calls closeConn, and lets the call go on once the
// connection of its client is closed. A failed check also lets it go on, so that the
// task can stop.
func (h *heldCall) closeUnder(closeConn func()) {
	GinkgoHelper()
	defer close(h.release)
	var client paho.Client
	Eventually(h.client).Should(Receive(&client))
	closeConn()
	Eventually(client.IsConnectionOpen).Should(BeFalse())
}

func (h *heldCall) hold(c paho.Client) {
	h.client <- c
	<-h.release
}

type holdingClient struct {
	paho.Client
	held *heldCall
}

func (c *holdingClient) Publish(
	topic string,
	qos byte,
	retained bool,
	payload any,
) paho.Token {
	return c.call(publishLine, func() paho.Token {
		return c.Client.Publish(topic, qos, retained, payload)
	})
}

func (c *holdingClient) Subscribe(
	topic string,
	qos byte,
	callback paho.MessageHandler,
) paho.Token {
	return c.call(subscribeLine, func() paho.Token {
		return c.Client.Subscribe(topic, qos, callback)
	})
}

func (c *holdingClient) Unsubscribe(topics ...string) paho.Token {
	return c.call(unsubscribeLine, func() paho.Token {
		return c.Client.Unsubscribe(topics...)
	})
}

func (c *holdingClient) call(line string, call func() paho.Token) paho.Token {
	if c.held.line != line || !c.held.taken.CompareAndSwap(false, true) {
		return call()
	}
	defer close(c.held.returned)
	if !c.held.queued {
		c.held.hold(c.Client)
	}
	return call()
}

// holdingLogHandler holds the call of client at the line of its heldCall.
type holdingLogHandler struct {
	slog.Handler
	client *holdingClient
	seen   atomic.Bool
}

func (h *holdingLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *holdingLogHandler) Handle(_ context.Context, r slog.Record) error {
	if r.Message == h.client.held.line && h.seen.CompareAndSwap(false, true) {
		h.client.held.hold(h.client.Client)
	}
	return nil
}

// brokenSubscribeFactory returns a factory whose first subscribe fails to write to the
// network, as on a connection that the network reset. The broker sees no drop before
// the client closes the connection.
func brokenSubscribeFactory() driver.Factory {
	GinkgoHelper()
	var broken atomic.Bool
	cfg := factoryConfig(64)
	cfg.NewClient = func(opts *paho.ClientOptions) paho.Client {
		open := opts.CustomOpenConnectionFn
		return paho.NewClient(opts.SetCustomOpenConnectionFn(
			func(uri *url.URL, opts paho.ClientOptions) (net.Conn, error) {
				conn, err := open(uri, opts)
				if err != nil {
					return nil, err
				}
				return &brokenSubscribeConn{Conn: conn, broken: &broken}, nil
			},
		))
	}
	return runFactory(cfg)
}

type brokenSubscribeConn struct {
	net.Conn
	broken *atomic.Bool
}

func (c *brokenSubscribeConn) Write(p []byte) (int, error) {
	if len(p) > 0 && p[0]>>4 == packets.Subscribe &&
		c.broken.CompareAndSwap(false, true) {
		return 0, errors.New("connection reset by peer")
	}
	return c.Conn.Write(p)
}

// createRack creates a rack that runs the MQTT integration, for the brokers and tasks
// of one spec.
func createRack(ctx context.Context) rack.Key {
	GinkgoHelper()
	r := rack.Rack{
		Name:         "mqtt-rack",
		Integrations: []rack.Integration{mqttbroker.Integration},
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return rackSvc.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	return r.Key
}

// createBroker creates a broker that points at port on the local host, after each edit.
// The broker names no port when port is zero.
func createBroker(
	ctx context.Context,
	rackKey rack.Key,
	port int,
	edits ...func(*mqttbroker.Broker),
) mqttbroker.Broker {
	GinkgoHelper()
	b := mqttbroker.Broker{Rack: rackKey, Name: "Test Broker " + uuid.New().String()}
	b.SetDefaults()
	b.Address.Host = "127.0.0.1"
	if port != 0 {
		b.Address.Port = new(uint16(port))
	}
	for _, edit := range edits {
		edit(&b)
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return mqttSvc.Brokers.NewWriter(tx).Create(ctx, &b)
	})).To(Succeed())
	return b
}

func withClientID(id string) func(*mqttbroker.Broker) {
	return func(b *mqttbroker.Broker) { b.ClientID = new(id) }
}

// editBroker sets the field at path of the stored broker b to value.
func editBroker(ctx context.Context, b mqttbroker.Broker, path string, value any) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return mqttSvc.Brokers.NewWriter(tx).Apply(ctx, b.Key, mqttbroker.NewSetAction(
			mqttbroker.SetPayload{Path: []string{path}, Value: value},
		))
	})).To(Succeed())
}

// movePort points the stored broker b at port on the local host.
func movePort(ctx context.Context, b mqttbroker.Broker, port int) {
	GinkgoHelper()
	editBroker(ctx, b, "address", map[string]any{"host": "127.0.0.1", "port": port})
}

// createChannels creates one stored channel of each data type.
func createChannels(
	ctx context.Context,
	dataTypes ...telem.DataType,
) []channel.Channel {
	GinkgoHelper()
	channels := make([]channel.Channel, len(dataTypes))
	for i, dt := range dataTypes {
		channels[i] = channel.Channel{
			Handle:   UniqueChannelName(),
			DataType: dt,
		}
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).CreateMany(ctx, &channels)
	})).To(Succeed())
	return channels
}

// createFree creates one free channel of each data type, as a calculation writes them.
func createFree(ctx context.Context, dataTypes ...telem.DataType) []channel.Channel {
	GinkgoHelper()
	channels := make([]channel.Channel, len(dataTypes))
	for i, dt := range dataTypes {
		channels[i] = channel.Channel{
			Handle:   UniqueChannelName(),
			DataType: dt,
			Virtual:  true,
			RawKey:   channel.FreeKey,
		}
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).CreateMany(ctx, &channels)
	})).To(Succeed())
	return channels
}

// openCalculation opens a writer of the free channels keys, as a calculation does, and
// returns a function that writes one frame: the samples of each channel, whose first
// ones are at the given times. The writer closes at the end of the spec.
func openCalculation(
	ctx context.Context,
	keys channel.Keys,
) func(g Gomega, times telem.Series, samples ...telem.Series) {
	GinkgoHelper()
	// A calculation takes the clock of the stored channel that it reads.
	input := createChannels(ctx, telem.Float64T)[0]
	source := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:           channel.Keys{input.Key()},
		Start:          telem.SecondTS,
		ControlSubject: testSubject,
	}))
	clock := source.Clocks()[input.Key()]
	Expect(source.Close()).To(Succeed())
	w := MustOpen(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:           keys,
		Start:          telem.SecondTS,
		ControlSubject: testSubject,
		Aligned:        new(true),
	}))
	at := telem.NewAlignment(1, 0)
	return func(g Gomega, times telem.Series, samples ...telem.Series) {
		GinkgoHelper()
		var (
			fr   frame.Frame
			size = times.Len()
		)
		times.Clock, times.Alignment = uint32(clock), at
		fr = fr.Append(clock, times)
		for i, s := range samples {
			s.Clock, s.Alignment = uint32(clock), at
			fr = fr.Append(keys[i], s)
			size = max(size, s.Len())
		}
		at = at.AddSamples(uint32(size))
		g.Expect(w.Write(fr)).To(BeTrue())
	}
}

func createVirtual(ctx context.Context, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Handle: UniqueChannelName(), DataType: dt, Virtual: true}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// changeDataType changes the data type of ch to dt.
func changeDataType(ctx context.Context, ch channel.Channel, dt telem.DataType) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).ChangeDataType(ctx, ch.Key(), dt)
	})).To(Succeed())
}

// newTask stores and returns a task of taskType on rackKey. It skips task.Writer,
// which writes a status of its own, so a spec sees only the statuses the factory
// writes.
func newTask(
	ctx context.Context,
	rackKey rack.Key,
	taskType string,
	cfg msgpack.EncodedJSON,
) task.Task {
	GinkgoHelper()
	t := task.Task{
		Key:    uuid.New(),
		Name:   "mqtt-task",
		Type:   taskType,
		Rack:   new(rackKey),
		Config: cfg,
	}
	Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
		To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return taskSvc.NewWriter(tx).Delete(ctx, t.Key, true)
		})).To(Succeed())
	})
	return t
}

// boot configures t as the Driver does at boot, with no command, and stops the task at
// the end of the spec.
func boot(ctx context.Context, f driver.Factory, t task.Task) driver.Task {
	GinkgoHelper()
	configured := MustSucceed(f.ConfigureTask(ctx, t, driver.NoCommand))
	DeferCleanup(func(ctx SpecContext) { Expect(configured.Stop(ctx)).To(Succeed()) })
	StartRun(configured.Run)
	return configured
}

// configure configures t with a start command key and stops the task at the end of
// the spec.
func configure(ctx context.Context, f driver.Factory, t task.Task) driver.Task {
	GinkgoHelper()
	configured := MustSucceed(f.ConfigureTask(ctx, t, "configure"))
	DeferCleanup(func(ctx SpecContext) { Expect(configured.Stop(ctx)).To(Succeed()) })
	StartRun(configured.Run)
	return configured
}

// taskStatus returns the status of t, or the zero status when it has none.
func taskStatus(ctx context.Context, t task.Task) task.Status {
	GinkgoHelper()
	var stat task.Status
	Expect(errors.Skip(
		statusSvc.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
			Entry(&stat).
			Exec(ctx, db),
		query.ErrNotFound,
	)).To(Succeed())
	return stat
}

// answer runs cmd on a scan task and returns the status that answers it.
func answer(
	ctx context.Context,
	configured driver.Task,
	t task.Task,
	cmd task.Command,
) task.Status {
	GinkgoHelper()
	Expect(configured.Exec(ctx, cmd)).To(Succeed())
	return answered(ctx, t, cmd.Key)
}

// answered waits for the status of t that answers the command with key cmdKey, and
// returns it.
func answered(ctx context.Context, t task.Task, cmdKey string) task.Status {
	GinkgoHelper()
	var stat task.Status
	Eventually(func(g Gomega) {
		stat = taskStatus(ctx, t)
		g.Expect(stat.Details.Cmd).To(Equal(cmdKey))
	}).WithTimeout(10 * time.Second).Should(Succeed())
	return stat
}

// publishUntilDone publishes payload to topic every 10 ms until the spec ends. It
// starts once the broker has sent the first network client that subscribes its retained
// messages, so that client hears them before any message published here.
func publishUntilDone(b *testBroker, topic, payload string) {
	GinkgoHelper()
	b.watching.Store(true)
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer GinkgoRecover()
		defer close(stopped)
		select {
		case <-done:
			return
		case <-b.subscribed:
		}
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				Expect(b.server.Publish(topic, []byte(payload), false, 0)).To(Succeed())
			}
		}
	}()
	DeferCleanup(func() {
		close(done)
		Eventually(stopped).Should(BeClosed())
	})
}

// testStreamer receives the frames written to a set of channels.
type testStreamer struct {
	responses <-chan framer.StreamerResponse
	// probe is the channel that tells when the streamer connects.
	probe channel.Key
}

// stream opens a streamer on keys that receives every frame written after it returns.
// The streamer closes at the end of the spec.
func stream(ctx context.Context, keys channel.Keys) testStreamer {
	GinkgoHelper()
	probe := createVirtual(ctx, telem.Int64T).Key()
	streamer := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
		Keys: append(keys, probe),
	}))
	var (
		requests  = confluence.NewStream[framer.StreamerRequest]()
		responses = confluence.NewStream[framer.StreamerResponse](1024)
	)
	streamer.InFrom(requests)
	streamer.OutTo(responses)
	sCtx, cancel := signal.Isolated()
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	DeferCleanup(func() {
		requests.Close()
		confluence.Drain(responses)
		cancel()
		Expect(sCtx.Wait()).To(Succeed())
	})
	// A streamer misses the frames written before it connects.
	w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:           channel.Keys{probe},
		Start:          telem.Now(),
		ControlSubject: testSubject,
	}))
	Eventually(func(g Gomega) {
		g.Expect(w.Write(frame.NewUnary(probe, telem.NewSeriesV[int64](1)))).
			To(BeTrue())
		g.Expect(responses.Outlet()).To(Receive())
	}).Should(Succeed())
	Expect(w.Close()).To(Succeed())
	return testStreamer{responses: responses.Outlet(), probe: probe}
}

// receive returns the next frame written to the channels of s.
func (s testStreamer) receive() framer.Frame {
	GinkgoHelper()
	for {
		var res framer.StreamerResponse
		Eventually(s.responses).Should(Receive(&res))
		if res.Frame.Get(s.probe).Len() == 0 {
			return res.Frame
		}
	}
}

// brokerStatus returns the status of b, or the zero status when it has none.
func brokerStatus(ctx context.Context, b mqttbroker.Broker) mqttbroker.Status {
	GinkgoHelper()
	var stat mqttbroker.Status
	Expect(errors.Skip(
		statusSvc.NewRetrieve[mqttbroker.StatusDetails]().
			Where(status.MatchOwners[mqttbroker.StatusDetails](b.ResourceID())).
			Entry(&stat).
			Exec(ctx, db),
		query.ErrNotFound,
	)).To(Succeed())
	return stat
}

// storedTimes returns the time of every sample stored in ch.
func storedTimes(ctx context.Context, ch channel.Channel) []telem.TimeStamp {
	GinkgoHelper()
	iter := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
		Keys:   []channel.Key{ch.Key()},
		Bounds: telem.TimeRangeMax,
	}))
	defer func() { Expect(iter.Close()).To(Succeed()) }()
	var times []telem.TimeStamp
	next := func() bool { return iter.Next(iterator.AutoSpan) }
	for ok := iter.SeekFirst() && next(); ok; ok = next() {
		fr := iter.Value()
		for i, key := range fr.RawKeys() {
			if key == ch.Key() && !fr.ShouldExcludeRaw(i) {
				s := MustBeOK(fr.Time(i))
				times = append(times, s.Unmarshal[telem.TimeStamp]()...)
			}
		}
	}
	return times
}

// stored returns every sample stored in ch.
func stored(ctx context.Context, ch channel.Channel) telem.Series {
	GinkgoHelper()
	iter := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
		Keys:   []channel.Key{ch.Key()},
		Bounds: telem.TimeRangeMax,
	}))
	defer func() { Expect(iter.Close()).To(Succeed()) }()
	out := telem.Series{DataType: ch.DataType}
	next := func() bool { return iter.Next(iterator.AutoSpan) }
	for ok := iter.SeekFirst() && next(); ok; ok = next() {
		for _, s := range iter.Value().Get(ch.Key()).Series {
			out.Data = append(out.Data, s.Data...)
		}
	}
	return out
}

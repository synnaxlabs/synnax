// Copyright 2026 Synnax Labs, Inc.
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
	"crypto/tls"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gleak"
	"github.com/synnaxlabs/gorp"
	distcontrol "github.com/synnaxlabs/synnax/pkg/distribution/control"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	db             *gorp.DB
	rackSvc        *rack.Service
	deviceSvc      *device.Service
	calcSvc        *calculation.Service
	channelSvc     *channel.Service
	framerSvc      *framer.Service
	statusSvc      *status.Service
	taskSvc        *task.Service
	icdSvc         *icd.Service
	enumerationSvc *enumeration.Service
	mqttSvc        *mqtt.Service
	controlSvc     *distcontrol.Service
	secretSvc      *secret.Service
	certSvc        *certificate.Service
	// host is the key of the Core that the services run on.
	host node.Key
)

func TestMQTT(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service MQTT Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// containSubstringFold matches a string that holds substr in any case. A task status
// description starts a validation error with an upper case letter.
func containSubstringFold(substr string) OmegaMatcher {
	return WithTransform(strings.ToLower, ContainSubstring(strings.ToLower(substr)))
}

// brokers holds the brokers that the current spec started.
var brokers []*testBroker

// Each spec registers the cleanup that stops its brokers first, so it runs last: a
// broker outlives every task of the spec, also a task configured before the broker
// started. A broker that stops while a task stops can strand a Paho call of the task
// for the write timeout of its client.
var _ = BeforeEach(func() {
	brokers = nil
	DeferCleanup(func() {
		for _, b := range slices.Backward(brokers) {
			b.stop()
		}
	})
})

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	core := testutil.NewNode(ctx)
	host = core.Identity.HostKey
	db = core.DB
	controlSvc = core.Control
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{
		DB: db,
	}))
	rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         db,
		HostKey:    1,
		Status:     statusSvc,
		DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		// No Driver reports for the rack, so a check would overwrite task statuses.
		HealthCheckInterval: telem.Hour,
	}))
	deviceSvc = MustOpen(device.OpenService(ctx, device.ServiceConfig{
		DB:     db,
		Status: statusSvc,
	}))
	groups := channeltestutil.OpenGroups(ctx, db)
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: core.Channel,
		TS:      core.Storage.TS,
		Framer:  core.Framer,
		DB:      db,
		HostKey: core.Identity.HostKey,
		Status:  statusSvc,
		Group:   groups,
	}))
	calcSvc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      db,
		Channel: channelSvc,
	}))
	channelGraph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          db,
		Calculation: calcSvc,
		Channel:     channelSvc,
		Status:      statusSvc,
		Group:       groups,
	}))
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           db,
		Framer:       core.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: channelGraph,
	}))
	StartRun(framerSvc.Run)
	enumerationSvc = MustOpen(enumeration.OpenService(
		ctx,
		enumeration.ServiceConfig{DB: db},
	))
	icdSvc = MustOpen(icd.OpenService(ctx, icd.ServiceConfig{
		DB:          db,
		ImEx:        imex.NewService(),
		Enumeration: enumerationSvc,
		Scale:       MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db})),
	}))
	secretSvc = secrettestutil.OpenService(
		ctx,
		db,
		secret.ServiceConfig{EncryptionKey: secret.NewEncryptionKey()},
	)
	certSvc = MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      db,
		Secret:  secretSvc,
		Status:  statusSvc,
		Rack:    rackSvc.EmbeddedKey,
		HostKey: 1,
	}))
	mqttSvc = MustOpen(mqtt.OpenService(ctx, mqtt.ServiceConfig{
		DB:          db,
		Channel:     channelSvc,
		ICD:         icdSvc,
		Enumeration: enumerationSvc,
		Status:      statusSvc,
		Secret:      secretSvc,
		Certificate: certSvc,
		Rack:        rackSvc,
	}))
	taskSvc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
		DB:      db,
		Rack:    rackSvc,
		Status:  statusSvc,
		Channel: channelSvc,
		ImEx:    imex.NewService(),
		Configs: MustSucceed(taskconfig.NewRegistry(mqttSvc.Stores()...)),
	}))
})

// received is one message that a test broker delivered to a collector.
type received struct {
	topic    string
	payload  string
	retained bool
}

// testBroker is an MQTT broker embedded in the test process.
type testBroker struct {
	server   *mochi.Server
	listener *tcpListener
	port     int
	mu       sync.Mutex
	// messages holds what the collector of the broker received.
	messages []received
	// clientIDs holds the client ID of each connection, in order.
	clientIDs []string
	// keepAlives holds the keep-alive interval in seconds of each connection, in order.
	keepAlives []uint16
	// refusing makes the broker refuse each new connection.
	refusing atomic.Bool
	// refused counts the connections that the broker refused while refusing was set.
	refused atomic.Int64
	// refusedTopics holds the topic filters that an open broker refuses to subscribe
	// to.
	refusedTopics atomic.Pointer[[]string]
	// early is a message that the broker publishes as each client subscribes, before it
	// sends the client its retained messages.
	early atomic.Pointer[received]
	// watching is true once a spec waits on subscribed. Until then the subscribe hook
	// does nothing, so it adds no work to the subscribes of other specs.
	watching atomic.Bool
	// subscribed is closed once the broker has sent the first network client that
	// subscribes each retained message of its filters.
	subscribed chan struct{}
	// subscriber is the ID of the first network client that subscribes.
	subscriber string
	// unsent is the number of retained messages that subscriber has yet to get.
	unsent int
}

// publishEarly makes the broker publish payload to topic as each client subscribes,
// before the broker sends the client its retained messages.
func (b *testBroker) publishEarly(topic, payload string) {
	b.early.Store(&received{topic: topic, payload: payload})
}

// subscribeHook publishes the early message of a test broker as a client subscribes,
// and closes the subscribed channel of the broker once it has sent the first network
// client that subscribes its retained messages. Mochi adds a subscription before it
// sends the retained messages, so a message published between the two reaches the
// client first.
type subscribeHook struct {
	mochi.HookBase
	broker *testBroker
}

func (h *subscribeHook) ID() string { return "subscribe" }

func (h *subscribeHook) Provides(b byte) bool {
	return b == mochi.OnSubscribed || b == mochi.OnRetainPublished
}

// OnSubscribed implements mochi.Hook. The broker calls it, so the offset keeps a
// failure on this line.
func (h *subscribeHook) OnSubscribed(
	cl *mochi.Client,
	pk packets.Packet,
	codes []byte,
) {
	defer GinkgoRecover()
	b := h.broker
	if early := b.early.Load(); early != nil {
		ExpectWithOffset(
			0,
			b.server.Publish(early.topic, []byte(early.payload), false, 0),
		).To(Succeed())
	}
	// Mochi sends the retained messages of an inline subscription without
	// OnRetainPublished.
	if !b.watching.Load() || cl.Net.Inline {
		return
	}
	retained := 0
	for i, sub := range pk.Filters {
		if codes[i] < packets.ErrUnspecifiedError.Code {
			retained += len(b.server.Topics.Messages(sub.Filter))
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subscriber != "" {
		return
	}
	b.subscriber, b.unsent = cl.ID, retained
	if retained == 0 {
		close(b.subscribed)
	}
}

func (h *subscribeHook) OnRetainPublished(cl *mochi.Client, _ packets.Packet) {
	b := h.broker
	b.mu.Lock()
	defer b.mu.Unlock()
	if cl.ID != b.subscriber || b.unsent == 0 {
		return
	}
	b.unsent--
	if b.unsent == 0 {
		close(b.subscribed)
	}
}

// connectHook records the client ID and the keep-alive interval of each connection to a
// test broker. It removes the earlier client of an ID before the new one attaches.
// Mochi can end the cleanup of a client that left after its successor attached, and
// that cleanup then deletes the successor, which drops every message sent to it.
type connectHook struct {
	mochi.HookBase
	broker *testBroker
}

func (h *connectHook) ID() string { return "connect" }

func (h *connectHook) Provides(b byte) bool {
	return b == mochi.OnConnect || b == mochi.OnSessionEstablish
}

// OnSessionEstablish runs only for a client that authenticated. A stopped client that
// did not yet read its DISCONNECT sends its last will, so a refused client must not
// stop it.
func (h *connectHook) OnSessionEstablish(cl *mochi.Client, _ packets.Packet) {
	if old, ok := h.broker.server.Clients.Get(cl.ID); ok && !old.Net.Inline {
		old.Stop(packets.ErrSessionTakenOver)
		h.broker.listener.awaitServed(old.Net.Conn)
	}
}

func (h *connectHook) OnConnect(cl *mochi.Client, pk packets.Packet) error {
	if h.broker.refusing.Load() {
		h.broker.refused.Add(1)
		return packets.ErrServerUnavailable
	}
	h.broker.mu.Lock()
	defer h.broker.mu.Unlock()
	h.broker.clientIDs = append(h.broker.clientIDs, cl.ID)
	h.broker.keepAlives = append(h.broker.keepAlives, pk.Connect.Keepalive)
	return nil
}

// openHook lets every client connect, and refuses each subscription to a topic filter
// that the broker refuses.
type openHook struct {
	mochi.HookBase
	broker *testBroker
}

func (h *openHook) ID() string { return "open" }

func (h *openHook) Provides(b byte) bool {
	return b == mochi.OnConnectAuthenticate || b == mochi.OnACLCheck
}

func (h *openHook) OnConnectAuthenticate(*mochi.Client, packets.Packet) bool {
	return true
}

func (h *openHook) OnACLCheck(_ *mochi.Client, topic string, write bool) bool {
	if write {
		return true
	}
	refused := h.broker.refusedTopics.Load()
	return refused == nil || !slices.Contains(*refused, topic)
}

// refuseTopics makes an open broker refuse each later subscription to one of filters.
func (b *testBroker) refuseTopics(filters ...string) {
	b.refusedTopics.Store(&filters)
}

// refusingHook answers each connect with reason and closes the connection.
type refusingHook struct {
	mochi.HookBase
	broker *testBroker
	reason packets.Code
}

func (h *refusingHook) ID() string { return "refusing" }

func (h *refusingHook) Provides(b byte) bool { return b == mochi.OnConnect }

func (h *refusingHook) OnConnect(cl *mochi.Client, _ packets.Packet) error {
	if err := h.broker.server.SendConnack(cl, h.reason, false, nil); err != nil {
		return err
	}
	return h.reason
}

// unackedHook leaves the publishes on topic unanswered, so that each stays in flight,
// until released is set.
type unackedHook struct {
	mochi.HookBase
	topic    string
	held     atomic.Int64
	released atomic.Bool
}

func (h *unackedHook) ID() string { return "unacked" }

func (h *unackedHook) Provides(b byte) bool { return b == mochi.OnPublish }

func (h *unackedHook) OnPublish(
	_ *mochi.Client,
	pk packets.Packet,
) (packets.Packet, error) {
	if pk.TopicName != h.topic || h.released.Load() {
		return pk, nil
	}
	h.held.Add(1)
	return pk, packets.ErrRejectPacket
}

// tcpListener is a TCP listener that returns from Close only after every connection it
// accepted is done. Mochi counts a connection in Listeners.ClientsWg from the goroutine
// that serves it, so a connection accepted during Server.Close races the Wait of that
// group. listeners.TCP is not used, because it leaves open a connection that it accepts
// during Close, and the client of that connection then waits for a CONNACK.
type tcpListener struct {
	cfg    listeners.Config
	listen net.Listener
	// accepting closes when Serve stops accepting connections.
	accepting chan struct{}
	mu        struct {
		sync.Mutex
		closed bool
		// conns holds each connection that is served, with a channel that closes
		// when mochi is done with it.
		conns map[net.Conn]chan struct{}
	}
	serving sync.WaitGroup
	// closeErr holds the errors of the listener and of the connections that Close
	// closed.
	closeErr error
}

var _ listeners.Listener = (*tcpListener)(nil)

func newTCPListener(cfg listeners.Config) *tcpListener {
	l := &tcpListener{cfg: cfg, accepting: make(chan struct{})}
	l.mu.conns = make(map[net.Conn]chan struct{})
	return l
}

func (l *tcpListener) ID() string { return l.cfg.ID }

func (l *tcpListener) Address() string { return l.listen.Addr().String() }

func (l *tcpListener) Protocol() string { return "tcp" }

func (l *tcpListener) Init(*slog.Logger) (err error) {
	if l.cfg.TLSConfig != nil {
		l.listen, err = tls.Listen("tcp", l.cfg.Address, l.cfg.TLSConfig)
	} else {
		l.listen, err = net.Listen("tcp", l.cfg.Address)
	}
	return err
}

func (l *tcpListener) Serve(establish listeners.EstablishFn) {
	defer close(l.accepting)
	for {
		c, err := l.listen.Accept()
		if err != nil {
			return
		}
		l.mu.Lock()
		if l.mu.closed {
			l.closeErr = errors.Combine(l.closeErr, c.Close())
			l.mu.Unlock()
			continue
		}
		served := make(chan struct{})
		l.mu.conns[c] = served
		l.serving.Add(1)
		l.mu.Unlock()
		go func() {
			// Mochi runs its hooks for c on this goroutine.
			defer GinkgoRecover()
			defer func() {
				l.mu.Lock()
				delete(l.mu.conns, c)
				l.mu.Unlock()
				close(served)
				l.serving.Done()
			}()
			// A client that leaves ends establish with an error, so the error only
			// shows in the output of a failed spec.
			if err := establish(l.cfg.ID, c); err != nil {
				GinkgoWriter.Println(err)
			}
		}()
	}
}

// awaitServed blocks until mochi is done with c.
func (l *tcpListener) awaitServed(c net.Conn) {
	GinkgoHelper()
	l.mu.Lock()
	served, ok := l.mu.conns[c]
	l.mu.Unlock()
	if ok {
		Eventually(served).Should(BeClosed())
	}
}

func (l *tcpListener) Close(closeClients listeners.CloseFn) {
	GinkgoHelper()
	l.mu.Lock()
	l.mu.closed = true
	l.closeErr = l.listen.Close()
	for c := range l.mu.conns {
		l.closeErr = errors.Combine(l.closeErr, errors.Skip(c.Close(), net.ErrClosed))
	}
	l.mu.Unlock()
	Eventually(l.accepting).Should(BeClosed())
	// Clients.GetByListener takes its read lock two times, so mochi deadlocks when it
	// closes its clients while one of them leaves. Every client must be gone first.
	l.serving.Wait()
	closeClients(l.cfg.ID)
}

// brokerOptions selects what a test broker requires of its clients.
type brokerOptions struct {
	// tls makes the listener serve TLS.
	tls *tls.Config
	// username and password, when set, are the only credentials the broker accepts.
	username, password string
	// refusal, when set, is the reason with which the broker refuses each connect.
	refusal packets.Code
}

// startSilentServer starts a TCP server on a free port that never answers, and returns
// the port. The kernel completes connections in its backlog, so a dial succeeds and a
// TLS handshake or an MQTT connect then waits. It stops at the end of the spec.
func startSilentServer() int {
	GinkgoHelper()
	l := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
	DeferCleanup(l.Close)
	addr, ok := l.Addr().(*net.TCPAddr)
	Expect(ok).To(BeTrue())
	return addr.Port
}

// startBroker starts an open broker on a free port. It stops the broker after the tasks
// of the spec.
func startBroker() *testBroker {
	GinkgoHelper()
	return startBrokerWith(brokerOptions{})
}

func startBrokerWith(opts brokerOptions) *testBroker {
	GinkgoHelper()
	b := &testBroker{subscribed: make(chan struct{})}
	b.server = mochi.New(&mochi.Options{
		InlineClient: true,
		Logger:       slog.New(slog.DiscardHandler),
	})
	if opts.username == "" {
		Expect(b.server.AddHook(&openHook{broker: b}, nil)).To(Succeed())
	} else {
		Expect(b.server.AddHook(new(auth.Hook), &auth.Options{
			Ledger: &auth.Ledger{Auth: auth.AuthRules{{
				Username: auth.RString(opts.username),
				Password: auth.RString(opts.password),
				Allow:    true,
			}}},
		})).To(Succeed())
	}
	if opts.refusal != (packets.Code{}) {
		Expect(b.server.AddHook(
			&refusingHook{broker: b, reason: opts.refusal}, nil,
		)).To(Succeed())
	}
	Expect(b.server.AddHook(&connectHook{broker: b}, nil)).To(Succeed())
	Expect(b.server.AddHook(&subscribeHook{broker: b}, nil)).To(Succeed())
	tcp := newTCPListener(listeners.Config{
		ID:        "tcp",
		Address:   "127.0.0.1:0",
		TLSConfig: opts.tls,
	})
	b.listener = tcp
	Expect(b.server.AddListener(tcp)).To(Succeed())
	Expect(b.server.Serve()).To(Succeed())
	_, portText := MustSucceed2(net.SplitHostPort(tcp.Address()))
	b.port = MustSucceed(strconv.Atoi(portText))
	brokers = append(brokers, b)
	return b
}

// stop closes the broker. It is safe to call more than once.
func (b *testBroker) stop() {
	GinkgoHelper()
	if b.server == nil {
		return
	}
	Expect(b.server.Close()).To(Succeed())
	Expect(b.listener.closeErr).ToNot(HaveOccurred())
	b.server = nil
}

var _ = Describe("Test broker", func() {
	It("Should stop while clients keep dialing", func(ctx SpecContext) {
		for range 50 {
			b := startBroker()
			addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(b.port))
			dialCtx, stopDialing := context.WithCancel(ctx)
			var connected sync.Once
			dialing, dialed := make(chan struct{}), make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(dialed)
				var d net.Dialer
				for dialCtx.Err() == nil {
					c, err := d.DialContext(dialCtx, "tcp", addr)
					if err != nil {
						continue
					}
					connected.Do(func() { close(dialing) })
					// The broker drops a connection whose first packet is not CONNECT.
					// Closing second leaves no local port in TIME_WAIT.
					_, err = c.Write([]byte{0xE0, 0})
					for buf := make([]byte, 1); err == nil; {
						_, err = c.Read(buf)
					}
					Expect(c.Close()).To(Succeed())
				}
			}()
			Eventually(dialing).Should(BeClosed())
			b.stop()
			stopDialing()
			Eventually(dialed).Should(BeClosed())
		}
	})

	It("Should stop with a connection that never sends CONNECT", func() {
		b := startBroker()
		c := MustSucceed(net.Dial(
			"tcp",
			net.JoinHostPort("127.0.0.1", strconv.Itoa(b.port)),
		))
		DeferCleanup(c.Close)
		Eventually(func() bool {
			return slices.ContainsFunc(
				gleak.Goroutines(),
				func(g gleak.Goroutine) bool {
					return strings.Contains(
						g.Backtrace,
						"(*Server).readConnectionPacket",
					)
				},
			)
		}).Should(BeTrue())
		stopped := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(stopped)
			b.stop()
		}()
		Eventually(stopped).Should(BeClosed())
	})

	It("Should keep a client through a refused connect with its ID", func() {
		b := startBrokerWith(brokerOptions{username: "operator", password: "valve-7"})
		b.collect("will")
		connect := func(password string) (paho.Client, paho.Token) {
			GinkgoHelper()
			c := paho.NewClient(paho.NewClientOptions().
				AddBroker("tcp://127.0.0.1:"+strconv.Itoa(b.port)).
				SetClientID("edge").
				SetUsername("operator").
				SetPassword(password).
				SetProtocolVersion(4).
				SetAutoReconnect(false).
				SetWill("will", "dead", 1, false))
			token := c.Connect()
			Expect(token.WaitTimeout(5 * time.Second)).To(BeTrue())
			return c, token
		}
		held, token := connect("valve-7")
		Expect(token.Error()).To(Succeed())
		refused, token := connect("wrong")
		Expect(token.Error()).To(
			MatchError(ContainSubstring("not Authorized")),
		)
		Expect(refused.IsConnectionOpen()).To(BeFalse())
		Expect(b.collected()).To(BeEmpty())
		Expect(b.clientCount()).To(Equal(1))
		held.Disconnect(250)
	})

	It("Should stop after every other cleanup of the spec", func() {
		var addr string
		DeferCleanup(func() {
			Expect(MustSucceed(net.Dial("tcp", addr)).Close()).To(Succeed())
		})
		addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(startBroker().port))
	})
})

func (b *testBroker) publish(topic, payload string, retained bool) {
	GinkgoHelper()
	Expect(b.server.Publish(topic, []byte(payload), retained, 0)).To(Succeed())
}

// collect records every message that matches filter.
func (b *testBroker) collect(filter string) {
	GinkgoHelper()
	Expect(b.server.Subscribe(filter, 1, func(
		_ *mochi.Client,
		_ packets.Subscription,
		pk packets.Packet,
	) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.messages = append(b.messages, received{
			topic:    pk.TopicName,
			payload:  string(pk.Payload),
			retained: pk.FixedHeader.Retain,
		})
	})).To(Succeed())
}

// connectedIDs returns the client ID of each connection so far, in order.
func (b *testBroker) connectedIDs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.clientIDs...)
}

// connectedKeepAlives returns the keep-alive interval in seconds of each connection so
// far, in order.
func (b *testBroker) connectedKeepAlives() []uint16 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]uint16(nil), b.keepAlives...)
}

func (b *testBroker) collected() []received {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]received(nil), b.messages...)
}

// retained returns the payloads of the retained messages that match filter.
func (b *testBroker) retained(filter string) []string {
	messages := b.server.Topics.Messages(filter)
	out := make([]string, len(messages))
	for i, pk := range messages {
		out[i] = string(pk.Payload)
	}
	return out
}

// clientCount returns the count of clients connected over the network.
func (b *testBroker) clientCount() int {
	count := 0
	for _, cl := range b.server.Clients.GetAll() {
		if !cl.Net.Inline && !cl.Closed() {
			count++
		}
	}
	return count
}

// subscriptions returns the count of subscriptions that network clients hold.
func (b *testBroker) subscriptions() int {
	return int(atomic.LoadInt64(&b.server.Info.Subscriptions))
}

var testSubject = control.Subject{Name: "test_writer"}

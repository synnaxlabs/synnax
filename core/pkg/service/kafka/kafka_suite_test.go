// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka_test

import (
	"context"
	"encoding/json/v2"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	distcontrol "github.com/synnaxlabs/synnax/pkg/distribution/control"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kcluster "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"github.com/twmb/franz-go/pkg/kversion"
)

var (
	// hookedKV stores the node, so a spec can intercept the commits of db.
	hookedKV *hookkv.DB
	// faultyFS holds the time-series data, so a spec can hold a write in progress.
	faultyFS *FaultyFS
	// disk holds layer, so a spec can take its free space.
	disk           *spaceFS
	layer          *storage.Layer
	db             *gorp.DB
	groupSvc       *group.Service
	statusSvc      *status.Service
	rackSvc        *rack.Service
	deviceSvc      *device.Service
	channelSvc     *channel.Service
	framerSvc      *framer.Service
	taskSvc        *task.Service
	icdSvc         *icd.Service
	enumerationSvc *enumeration.Service
	kafkaSvc       *kafka.Service
	controlSvc     *distcontrol.Service
	secretSvc      *secret.Service
	certSvc        *certificate.Service
	cluster        *kfake.Cluster
)

// spaceFS is a vfs.FS on a disk of 1 TB, which is empty until a spec sets full.
type spaceFS struct {
	vfs.FS
	full atomic.Bool
}

func (f *spaceFS) GetDiskUsage(string) (vfs.DiskUsage, error) {
	usage := vfs.DiskUsage{TotalBytes: uint64(telem.Terabyte)}
	if !f.full.Load() {
		usage.AvailBytes = usage.TotalBytes
	}
	return usage, nil
}

func TestKafka(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Kafka Suite", SuiteConfig())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	hookedKV = DeferClose(hookkv.New())
	faultyFS = WrapFaultyFS(xfs.NewMem())
	clocks := MustSucceed(distchannel.NewClockLease(distchannel.ClockLeaseConfig{
		ErrorHandler: func(err error) { panic(err) },
	}))
	clockKeys := func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
		keys, err := clocks.Take(ctx, n)
		return keys.Uint32(), err
	}
	disk = &spaceFS{FS: vfs.NewMem()}
	layer = MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
		Dirname:   "data",
		Version:   "0.0.0",
		KVFS:      disk,
		TSFS:      faultyFS,
		ClockKeys: clockKeys,
	}))
	layer.KV = hookedKV
	layer.Gorp = gorp.Wrap(hookedKV)
	StartRun(layer.Run)
	node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: layer})
	clocks.Bind(node.Channel)
	db = node.DB
	controlSvc = node.Control
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	groupSvc = MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        db,
		NameRules: channeltestutil.NameRules(),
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
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      db,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	}))
	calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      db,
		Channel: channelSvc,
	}))
	channelGraph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          db,
		Calculation: calcSvc,
		Channel:     channelSvc,
		Status:      statusSvc,
		Group:       groupSvc,
	}))
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           db,
		Framer:       node.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: channelGraph,
	}))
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
	kafkaSvc = MustOpen(kafka.OpenService(ctx, kafka.ServiceConfig{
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
		Configs: MustSucceed(taskconfig.NewRegistry(kafkaSvc.Stores()...)),
	}))
	cluster = MustSucceed(newFakeCluster(
		kfake.NumBrokers(1),
		kfake.AllowAutoTopicCreation(),
	))
	DeferCleanup(cluster.Close)
})

var _ = ShouldNotLeakGoroutinesPerSpec()

// newFakeCluster starts a fake cluster as kfake.NewCluster does, but without the client
// metrics requests. A client of a cluster with them pushes its metrics one last time in
// Close, which waits only 1 s for the push, so on a loaded host the push goroutine
// outlives Close and fails the leak check.
func newFakeCluster(opts ...kfake.Opt) (*kfake.Cluster, error) {
	versions := kversion.Stable()
	versions.SetMaxKeyVersion(int16(kmsg.GetTelemetrySubscriptions), -1)
	versions.SetMaxKeyVersion(int16(kmsg.PushTelemetry), -1)
	opts = append([]kfake.Opt{kfake.MaxVersions(versions)}, opts...)
	return kfake.NewCluster(opts...)
}

var errCommit = errors.New("commit failed")

// refuse fails the commit it intercepts.
func refuse(func() error) error { return errCommit }

func newFactory(cfgs ...kafka.FactoryConfig) driver.Factory {
	GinkgoHelper()
	return MustSucceed(kafka.NewFactory(append([]kafka.FactoryConfig{{
		DB:           db,
		Clusters:     kafkaSvc.Clusters,
		Secret:       secretSvc,
		Certificate:  certSvc,
		Channel:      channelSvc,
		Framer:       framerSvc,
		Status:       statusSvc,
		ICD:          icdSvc,
		PingTimeout:  2 * telem.Second,
		FetchMaxWait: 100 * telem.Millisecond,
	}}, cfgs...)...))
}

// newShortTimeoutFactory returns a factory with a stage timeout of 1 s and a fetch
// timeout of 1.5 s, for a spec that waits out one of them. The two differ, so a spec
// that checks one in a failure text fails when the factory swaps them.
func newShortTimeoutFactory() driver.Factory {
	GinkgoHelper()
	return newFactory(kafka.FactoryConfig{
		StageTimeout: telem.Second,
		FetchTimeout: 1500 * telem.Millisecond,
	})
}

// clusterProperties are device properties pointing at the suite's fake cluster.
func clusterProperties() kafka.Properties {
	return kafka.Properties{Brokers: cluster.ListenAddrs()}
}

// toJSON converts v, marshaled with opts, into the map a stored task config or device
// holds.
func toJSON(v any, opts ...json.Options) msgpack.EncodedJSON {
	GinkgoHelper()
	b := MustSucceed(json.Marshal(v, opts...))
	var m msgpack.EncodedJSON
	Expect(json.Unmarshal(b, &m)).To(Succeed())
	return m
}

// createCluster creates a Kafka cluster on the embedded rack, and makes the rack run
// Kafka. The cluster reaches the brokers of props, over TLS with the system roots when
// props is secure, and with the PLAIN SASL of props. It deletes the cluster when the
// spec ends.
func createCluster(ctx context.Context, props kafka.Properties) kcluster.Cluster {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return rackSvc.NewWriter(tx).Apply(
			ctx,
			rackSvc.EmbeddedKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []string{kcluster.Integration},
			}),
		)
	})).To(Succeed())
	c := kcluster.Cluster{
		Rack: rackSvc.EmbeddedKey,
		Name: "cluster-" + uuid.New().String()[:8],
	}
	c.SetDefaults()
	for _, b := range props.Brokers {
		addr := xnet.Address{Host: b}
		if host, port, err := net.SplitHostPort(b); err == nil {
			p := uint16(MustSucceed(strconv.ParseUint(port, 10, 16)))
			addr = xnet.Address{Host: host, Port: &p}
		}
		c.Brokers = append(c.Brokers, addr)
	}
	if props.Secure {
		var t kcluster.TLSTransport
		t.SetDefaults()
		c.Transport = kcluster.Transport{Variant: t}
	}
	if plain, ok := props.Sasl.Variant.(kafka.PlainSASL); ok {
		password := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return secretSvc.NewWriter(tx).Create(
				ctx,
				&password,
				[]byte(plain.Password),
			)
		})).To(Succeed())
		c.Auth = kcluster.Auth{
			Variant: kcluster.PlainAuth{Credentials: kcluster.Credentials{
				Username: plain.Username,
				Password: password.Base().Key,
			}},
		}
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return kafkaSvc.Clusters.NewWriter(tx).Create(ctx, &c)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return kafkaSvc.Clusters.NewWriter(tx).Delete(ctx, c.Key)
		})).To(Succeed())
	})
	return c
}

// createChannel creates a stored channel of dt.
func createChannel(ctx context.Context, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Name: "data_" + uuid.New().String()[:8], DataType: dt}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// newTask stores and returns a task of typ holding cfg. It leaves out each zero struct
// field, so the factory's decode gives that field its default as it does an absent one.
// To send an explicit zero, pass cfg as a map. newTask skips task.Writer, which writes
// a status of its own, so a spec sees only the statuses the factory writes.
func newTask(ctx context.Context, typ string, cfg any) task.Task {
	GinkgoHelper()
	t := task.Task{
		Key:    uuid.New(),
		Rack:   new(rackSvc.EmbeddedKey),
		Name:   "test-" + typ,
		Type:   typ,
		Config: toJSON(cfg, json.OmitZeroStructFields(true)),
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

// taskStatus retrieves the status of t, which must exist.
func taskStatus(ctx context.Context, t task.Task) task.Status {
	GinkgoHelper()
	return retrieveTaskStatus(ctx, Default, t)
}

// retrieveTaskStatus retrieves the status of t, and fails g when t has none.
func retrieveTaskStatus(ctx context.Context, g Gomega, t task.Task) task.Status {
	GinkgoHelper()
	var stat task.Status
	g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
		Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
		Entry(&stat).
		Exec(ctx, db)).To(Succeed())
	return stat
}

// newKafkaClient opens a franz-go client on the suite's fake cluster.
func newKafkaClient(opts ...kgo.Opt) *kgo.Client {
	GinkgoHelper()
	// A short fetch wait lets the fake broker release a parked fetch, and its
	// connection goroutines, before the leak check runs.
	cl := MustSucceed(kgo.NewClient(append([]kgo.Opt{
		kgo.SeedBrokers(cluster.ListenAddrs()...),
		kgo.FetchMaxWait(100 * time.Millisecond),
	}, opts...)...))
	DeferCleanup(cl.Close)
	return cl
}

// produceJSON produces one JSON record with key to topic and waits for the ack.
func produceJSON(ctx context.Context, cl *kgo.Client, topic, key string, doc any) {
	GinkgoHelper()
	body := MustSucceed(json.Marshal(doc))
	rec := &kgo.Record{Topic: topic, Value: body}
	if key != "" {
		rec.Key = []byte(key)
	}
	Expect(cl.ProduceSync(ctx, rec).FirstErr()).To(Succeed())
}

// produceInTransaction produces count JSON records to topic in one transaction and
// commits it. The commit writes a control record after them.
func produceInTransaction(ctx context.Context, topic string, count int) {
	GinkgoHelper()
	cl := newKafkaClient(kgo.TransactionalID(uniqueTopic()))
	Expect(cl.BeginTransaction()).To(Succeed())
	for i := range count {
		produceJSON(ctx, cl, topic, "", map[string]int{"v": i})
	}
	Expect(cl.EndTransaction(ctx, kgo.TryCommit)).To(Succeed())
}

// newSlowCluster starts a cluster that holds topic with one record and drops every
// fetch.
func newSlowCluster(ctx context.Context, topic string) *kfake.Cluster {
	GinkgoHelper()
	slow := MustSucceed(
		newFakeCluster(kfake.NumBrokers(1), kfake.SeedTopics(1, topic)),
	)
	DeferCleanup(slow.Close)
	cl := newKafkaClient(kgo.SeedBrokers(slow.ListenAddrs()...))
	produceJSON(ctx, cl, topic, "", map[string]int{"v": 1})
	slow.ControlKey(int16(kmsg.Fetch), func(kmsg.Request) (kmsg.Response, error, bool) {
		slow.KeepControl()
		return nil, errors.New("fetch cut"), true
	})
	return slow
}

// newLeaderlessCluster starts a cluster that holds topic with one record and answers
// each offset listing with no leader for each partition.
func newLeaderlessCluster(ctx context.Context, topic string) *kfake.Cluster {
	GinkgoHelper()
	c := MustSucceed(
		newFakeCluster(kfake.NumBrokers(1), kfake.SeedTopics(1, topic)),
	)
	DeferCleanup(c.Close)
	cl := newKafkaClient(kgo.SeedBrokers(c.ListenAddrs()...))
	produceJSON(ctx, cl, topic, "", map[string]int{"v": 1})
	c.ControlKey(
		int16(kmsg.ListOffsets),
		func(kreq kmsg.Request) (kmsg.Response, error, bool) {
			c.KeepControl()
			req, ok := kreq.(*kmsg.ListOffsetsRequest)
			if !ok {
				return nil, errors.Newf("list offsets request is a %T", kreq), true
			}
			res := kmsg.NewPtrListOffsetsResponse()
			res.Version = req.Version
			for _, rt := range req.Topics {
				t := kmsg.NewListOffsetsResponseTopic()
				t.Topic = rt.Topic
				for _, rp := range rt.Partitions {
					p := kmsg.NewListOffsetsResponseTopicPartition()
					p.Partition = rp.Partition
					p.ErrorCode = kerr.LeaderNotAvailable.Code
					t.Partitions = append(t.Partitions, p)
				}
				res.Topics = append(res.Topics, t)
			}
			return res, nil, true
		},
	)
	return c
}

// closedAddress returns a local address that refuses connections. A freed ephemeral
// port can go to the fake cluster of a parallel process, so it uses port 1.
func closedAddress() string { return "127.0.0.1:1" }

// plaintextAddress returns the address of a broker without TLS. As Kafka does with a
// request over its size limit, the broker closes each connection after it reads the
// size of the first request.
func plaintextAddress() string {
	GinkgoHelper()
	l := MustSucceed(net.Listen("tcp", "127.0.0.1:0"))
	done := make(chan struct{})
	go func() {
		defer GinkgoRecover()
		defer close(done)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			MustSucceed(io.ReadFull(conn, make([]byte, 4)))
			Expect(conn.Close()).To(Succeed())
		}
	}()
	DeferCleanup(func() {
		Expect(l.Close()).To(Succeed())
		Eventually(done).Should(BeClosed())
	})
	return l.Addr().String()
}

// consume reads exactly n records from topic.
func consume(ctx context.Context, topic string, n int) []*kgo.Record {
	GinkgoHelper()
	cl := newKafkaClient(
		kgo.ConsumeTopics(topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.FetchMaxBytes(16<<20),
	)
	recs := make([]*kgo.Record, 0, n)
	Eventually(func() int {
		pollCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		recs = append(recs, cl.PollFetches(pollCtx).Records()...)
		return len(recs)
	}).WithTimeout(2 * time.Minute).WithPolling(time.Millisecond).
		Should(BeNumerically(">=", n))
	Expect(recs).To(HaveLen(n))
	return recs
}

// openStreamer streams keys until the spec ends.
func openStreamer(
	ctx context.Context,
	keys ...channel.Key,
) <-chan framer.StreamerResponse {
	GinkgoHelper()
	requests, responses := attachStreamer(ctx, keys...)
	DeferCleanup(requests.Close)
	return responses
}

// attachStreamer streams keys until the caller closes the requests.
func attachStreamer(
	ctx context.Context,
	keys ...channel.Key,
) (confluence.Inlet[framer.StreamerRequest], <-chan framer.StreamerResponse) {
	GinkgoHelper()
	streamer := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
		Keys:        keys,
		SendOpenAck: true,
	}))
	sCtx, cancel := signal.Isolated()
	requests, responses := confluencetestutil.Attach(streamer, 1000)
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	// A streamer left open blocks the relay's close at suite teardown.
	DeferCleanup(func() {
		cancel()
		Expect(sCtx.Wait()).To(Or(Succeed(), MatchError(context.Canceled)))
	})
	Eventually(responses.Outlet()).Should(Receive())
	return requests, responses.Outlet()
}

// stored returns every sample persisted in key.
func stored(ctx context.Context, key channel.Key) telem.Series {
	GinkgoHelper()
	it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
		Keys:   channel.Keys{key},
		Bounds: telem.TimeRangeMax,
	}))
	defer func() { Expect(it.Close()).To(Succeed()) }()
	var s telem.Series
	if !it.SeekFirst() {
		return s
	}
	for it.Next(iterator.AutoSpan) {
		for _, ser := range it.Value().Get(key).Series {
			s.DataType = ser.DataType
			s.Data = append(s.Data, ser.Data...)
		}
	}
	Expect(it.Error()).To(Succeed())
	return s
}

// storedTimes returns the time of every sample persisted in key.
func storedTimes(ctx context.Context, key channel.Key) []telem.TimeStamp {
	GinkgoHelper()
	it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
		Keys:   channel.Keys{key},
		Bounds: telem.TimeRangeMax,
	}))
	defer func() { Expect(it.Close()).To(Succeed()) }()
	var times []telem.TimeStamp
	for ok := it.SeekFirst() && it.Next(iterator.AutoSpan); ok; {
		fr := it.Value()
		for i, k := range fr.RawKeys() {
			if k == key && !fr.ShouldExcludeRaw(i) {
				s := MustBeOK(fr.Time(i))
				times = append(times, s.Unmarshal[telem.TimeStamp]()...)
			}
		}
		ok = it.Next(iterator.AutoSpan)
	}
	Expect(it.Error()).To(Succeed())
	return times
}

// decode returns the JSON value of rec.
func decode(rec *kgo.Record) map[string]any {
	GinkgoHelper()
	var doc map[string]any
	Expect(json.Unmarshal(rec.Value, &doc)).To(Succeed())
	return doc
}

// writeFrame writes values to ch in one frame, with stamps as their times.
func writeFrame(
	ctx context.Context,
	ch channel.Channel,
	stamps []telem.TimeStamp,
	values telem.Series,
) {
	GinkgoHelper()
	w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:           channel.Keys{ch.Key()},
		Start:          stamps[0],
		ControlSubject: testSubject,
	}))
	Expect(MustSucceed(w.Write(timed(w, ch, stamps, values)))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
}

// timed returns a frame of values for ch, a channel of w, with stamps as their times.
func timed(
	w *framer.Writer,
	ch channel.Channel,
	stamps []telem.TimeStamp,
	values telem.Series,
) frame.Frame {
	GinkgoHelper()
	Expect(w.Clocks()).To(HaveKey(ch.Key()))
	return frame.NewMulti(
		[]channel.Key{w.Clocks()[ch.Key()], ch.Key()},
		[]telem.Series{telem.NewSeries(stamps), values},
	)
}

// uniqueTopic returns a topic name no other spec uses.
func uniqueTopic() string { return "topic-" + uuid.New().String()[:8] }

// topicID returns the ID the cluster gave topic. Fetch requests carry the ID in place
// of the name.
func topicID(ctx context.Context, cl *kgo.Client, topic string) [16]byte {
	GinkgoHelper()
	req := kmsg.NewPtrMetadataRequest()
	t := kmsg.NewMetadataRequestTopic()
	t.Topic = new(topic)
	req.Topics = append(req.Topics, t)
	res := MustSucceed(req.RequestWith(ctx, cl))
	Expect(res.Topics).To(HaveLen(1))
	return res.Topics[0].TopicID
}

// control runs fn on requests of key to the suite cluster, as kfake.Cluster.ControlKey
// does, until the spec ends.
func control(key kmsg.Key, fn func(kmsg.Request) (kmsg.Response, error, bool)) {
	var ended atomic.Bool
	DeferCleanup(func() { ended.Store(true) })
	cluster.ControlKey(
		key.Int16(),
		func(req kmsg.Request) (kmsg.Response, error, bool) {
			if ended.Load() {
				cluster.DropControl()
				return nil, nil, false
			}
			return fn(req)
		},
	)
}

// cutConnections closes each connection that sends a request to broker until restore
// runs. broker keeps its state, unlike a kfake.DataDir restart, which fails on Windows
// because kfake renames its files while they are open.
func cutConnections(broker *kfake.Cluster) (restore func()) {
	var cut atomic.Bool
	cut.Store(true)
	broker.Control(func(kmsg.Request) (kmsg.Response, error, bool) {
		broker.KeepControl()
		if cut.Load() {
			return nil, errors.New("connection cut"), true
		}
		return nil, nil, false
	})
	return func() { cut.Store(false) }
}

var testSubject = xcontrol.Subject{Name: "test_writer"}

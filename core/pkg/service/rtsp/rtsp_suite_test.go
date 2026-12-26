// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rtsp_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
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
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	xtls "github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	readTaskType = "rtsp_read"
	scanTaskType = "rtsp_scan"
)

var (
	db *gorp.DB
	// svc never runs its Driver, so a spec configures each task itself.
	svc *service.Layer
	// disk is the disk of the Core, so a spec can take its free space.
	disk *spaceFS
	// diskFull reports whether the Core found disk full.
	diskFull func() bool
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

func TestRTSP(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service RTSP Suite", SuiteConfig())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	clocks := MustSucceed(distchannel.NewClockLease(distchannel.ClockLeaseConfig{
		ErrorHandler: func(err error) { panic(err) },
	}))
	disk = &spaceFS{FS: vfs.NewMem()}
	layer := DeferClose(storagetestutil.OpenLayer(
		GinkgoT().Context(),
		storage.LayerConfig{
			InMemory: new(false),
			Dirname:  "data",
			Version:  "0.0.0",
			KVFS:     disk,
			TSFS:     xfs.NewMem(),
			ClockKeys: func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
				keys, err := clocks.Take(ctx, n)
				return keys.Uint32(), err
			},
		},
	))
	diskFull = layer.DiskFull
	node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: layer.Layer})
	clocks.Bind(node.Channel)
	db = node.DB
	svc = DeferCloseContext(MustSucceed(svclayer.Open(ctx, node)))
})

var _ = ShouldNotLeakGoroutinesPerSpec()

// newFactory returns a factory with a skip warning that a spec can wait out, after each
// override.
func newFactory(overrides ...rtsp.FactoryConfig) driver.Factory {
	GinkgoHelper()
	return MustSucceed(rtsp.NewFactory(append([]rtsp.FactoryConfig{{
		DB:          db,
		Cameras:     svc.RTSP.Cameras,
		Secret:      svc.Secret,
		Certificate: svc.Certificate,
		Channel:     svc.Channel,
		Framer:      svc.Framer,
		Status:      svc.Status,
	}}, overrides...)...))
}

// createRack creates a rack that runs RTSP, for the cameras and tasks of one spec.
func createRack(ctx context.Context) rack.Key {
	GinkgoHelper()
	r := rack.Rack{
		Name:         "rtsp-rack",
		Integrations: []rack.Integration{rack.IntegrationRTSP},
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Rack.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	return r.Key
}

// createVirtual creates a channel that streams samples of dt and stores none.
func createVirtual(ctx context.Context, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	return createChannel(ctx, channel.Channel{DataType: dt, Virtual: true})
}

// createStored creates a channel that stores samples of dt.
func createStored(ctx context.Context, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	return createChannel(ctx, channel.Channel{DataType: dt})
}

func createChannel(ctx context.Context, ch channel.Channel) channel.Channel {
	GinkgoHelper()
	ch.Name = UniqueChannelName()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// createCamera creates a camera at port on the local host, after each edit.
func createCamera(
	ctx context.Context,
	rackKey rack.Key,
	port uint16,
	edits ...func(*camera.Camera),
) camera.Camera {
	GinkgoHelper()
	c := camera.Camera{
		Rack: rackKey,
		Name: "Flame Trench Camera " + uuid.New().String(),
	}
	c.SetDefaults()
	c.Address.Host, c.Address.Port = "127.0.0.1", new(port)
	for _, edit := range edits {
		edit(&c)
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.RTSP.Cameras.NewWriter(tx).Create(ctx, &c)
	})).To(Succeed())
	return c
}

// withRead binds the stream at path to ch.
func withRead(path string, ch channel.Channel) func(*camera.Camera) {
	return func(c *camera.Camera) {
		c.Reads = append(c.Reads, camera.Read{
			Key: path, Path: path, Channel: ch.Key(),
		})
	}
}

// withUncheckedTLS makes the Core connect to the camera over TLS and accept any
// certificate.
func withUncheckedTLS(c *camera.Camera) {
	c.Transport = xtls.Transport{Variant: xtls.TLSTransport{TLS: xtls.TLS{
		ServerTrust: xtls.ServerTrust{Variant: xtls.ValidationDisabledServerTrust{}},
	}}}
}

// withLogin makes the camera log in as viewer with password.
func withLogin(ctx context.Context, password string) func(*camera.Camera) {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: uuid.New().String()},
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Secret.NewWriter(tx).Create(ctx, &s, []byte(password))
	})).To(Succeed())
	return func(c *camera.Camera) {
		c.Auth = camera.Auth{Variant: camera.UsernameAuth{
			Username: "viewer", Password: new(s.Base().Key),
		}}
	}
}

// editCamera sets the field at path of the stored camera with key to value.
func editCamera(ctx context.Context, key camera.Key, path string, value any) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.RTSP.Cameras.NewWriter(tx).Apply(ctx, key, camera.NewSetAction(
			camera.SetPayload{Path: []string{path}, Value: value},
		))
	})).To(Succeed())
}

// newTask stores and returns a task of typ on rackKey. It skips task.Writer, which
// writes a status of its own, so a spec sees only the statuses the factory writes.
func newTask(ctx context.Context, rackKey rack.Key, typ string, cfg any) task.Task {
	GinkgoHelper()
	var config msgpack.EncodedJSON
	Expect(json.Unmarshal(MustSucceed(json.Marshal(cfg)), &config)).To(Succeed())
	t := task.Task{
		Key:    uuid.New(),
		Name:   "rtsp-task",
		Type:   typ,
		Rack:   new(rackKey),
		Config: config,
	}
	Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
		To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Delete(ctx, t.Key, true)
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

// taskStatus returns the status of t, or the zero status when it has none.
func taskStatus(ctx context.Context, t task.Task) task.Status {
	GinkgoHelper()
	var stat task.Status
	Expect(errors.Skip(
		svc.Status.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
			Entry(&stat).
			Exec(ctx, db),
		query.ErrNotFound,
	)).To(Succeed())
	return stat
}

// eventually waits for t to have a status with variant whose description holds text.
func eventually(
	ctx context.Context,
	t task.Task,
	variant status.Variant,
	text string,
) task.Status {
	GinkgoHelper()
	var stat task.Status
	Eventually(func(g Gomega) {
		stat = taskStatus(ctx, t)
		g.Expect(stat.Variant).To(Equal(variant), "%s", stat)
		g.Expect(stat.Message + ": " + stat.Description).To(ContainSubstring(text))
	}).WithTimeout(10 * time.Second).Should(Succeed())
	return stat
}

// viewer receives the samples written to one channel.
type viewer struct {
	responses <-chan framer.StreamerResponse
	channel   channel.Key
}

// view opens a streamer on ch that receives every sample written after it returns. The
// streamer closes at the end of the spec.
func view(ctx context.Context, ch channel.Channel) viewer {
	GinkgoHelper()
	probe := createVirtual(ctx, telem.Int64T).Key()
	streamer := MustSucceed(svc.Framer.NewStreamer(ctx, framer.StreamerConfig{
		Keys: channel.Keys{ch.Key(), probe},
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
	w := MustSucceed(svc.Framer.OpenWriter(ctx, framer.WriterConfig{
		Keys:           channel.Keys{probe},
		Start:          telem.Now(),
		ControlSubject: control.Subject{Name: "probe"},
	}))
	Eventually(func(g Gomega) {
		g.Expect(w.Write(frame.NewUnary(probe, telem.NewSeriesV[int64](1)))).
			To(BeTrue())
		g.Expect(responses.Outlet()).To(Receive())
	}).Should(Succeed())
	Expect(w.Close()).To(Succeed())
	return viewer{responses: responses.Outlet(), channel: ch.Key()}
}

// next returns the next frame of video written to the channel of v.
func (v viewer) next() telem.VideoSample {
	GinkgoHelper()
	sample, _ := v.nextTimed()
	return sample
}

// nextTimed returns the next frame of video written to the channel of v and its time.
func (v viewer) nextTimed() (telem.VideoSample, telem.TimeStamp) {
	GinkgoHelper()
	s, at := v.nextSeries()
	return MustSucceed(telem.DecodeVideoSample(s.At(0))), at
}

// nextDomain returns the domain of the next frame of video written to the channel of v.
func (v viewer) nextDomain() uint32 {
	GinkgoHelper()
	s, _ := v.nextSeries()
	return s.Alignment.DomainIndex()
}

// nextSeries returns the series of the next frame of video written to the channel of v
// and its time.
func (v viewer) nextSeries() (telem.Series, telem.TimeStamp) {
	GinkgoHelper()
	for {
		var res framer.StreamerResponse
		Eventually(v.responses).WithTimeout(10 * time.Second).Should(Receive(&res))
		s := res.Frame.Get(v.channel)
		if s.Len() == 0 {
			continue
		}
		Expect(s.Len()).To(Equal(int64(1)))
		times := res.Frame.TimeOf(v.channel)
		Expect(times.Len()).To(Equal(int64(1)))
		return s.Series[0], times.Series[0].ValueAt[telem.TimeStamp](0)
	}
}

// stored returns the frames of video that ch stores and their times.
func stored(
	ctx context.Context,
	ch channel.Channel,
) (samples []telem.VideoSample, times []telem.TimeStamp) {
	GinkgoHelper()
	it := MustSucceed(svc.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys:   channel.Keys{ch.Key()},
		Bounds: telem.TimeRangeMax,
	}))
	defer func() { Expect(it.Close()).To(Succeed()) }()
	next := func() bool { return it.Next(framer.IteratorAutoSpan) }
	for ok := it.SeekFirst() && next(); ok; ok = next() {
		fr := it.Value()
		for i, key := range fr.RawKeys() {
			if key != ch.Key() || fr.ShouldExcludeRaw(i) {
				continue
			}
			for sample := range fr.RawSeriesAt(i).Samples() {
				samples = append(
					samples, MustSucceed(telem.DecodeVideoSample(bytes.Clone(sample))),
				)
			}
			times = append(
				times, MustBeOK(fr.Time(i)).Unmarshal[telem.TimeStamp]()...,
			)
		}
	}
	return samples, times
}

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// storedChannel returns the record of a stored int64 channel with no index.
func storedChannel(key channel.Key) cesiumtestutil.Channel {
	return cesiumtestutil.Channel{Key: uint32(key), DataType: telem.Int64T}
}

// controlConfig returns the configuration of a sync writer of the subject name that
// starts at 10s with auth on keys and does not auto commit. The key of the subject is
// not its name, so a spec sees a mix of the two.
func controlConfig(
	name string,
	auth control.Authority,
	keys ...channel.Key,
) writer.Config {
	return writer.Config{
		ControlSubject:   control.Subject{Key: name + "-key", Name: name},
		Keys:             keys,
		Start:            10 * telem.SecondTS,
		Authorities:      []control.Authority{auth},
		EnableAutoCommit: new(false),
		Sync:             new(true),
	}
}

// openStoredDB opens a bare DB on fsys that picks a clock for each group of a writer,
// and closes it when the spec ends.
func openStoredDB(
	ctx context.Context,
	fsys xfs.FS,
	opts ...cesium.Option,
) *cesium.DB {
	GinkgoHelper()
	db := MustOpenContext(cesium.Open(ctx, "db", append(
		opts,
		cesium.WithFS(fsys),
		cesium.WithClockKeys(newClockKeys),
	)...))
	StartRun(db.Run)
	db.SetRecordedClocks(nil)
	return db
}

// domainDataFile matches the name of a domain data file of a channel.
var domainDataFile = regexp.MustCompile(`^[0-9a-f]{16}\.seg$`)

// park holds each open, stat, or sync of a data file in the directory dir while it is
// armed, until release runs.
type park struct {
	dir     string
	armed   atomic.Bool
	entered chan struct{}
	release func()
	opened  chan struct{}
}

func newPark(key channel.Key) *park {
	p := &park{
		dir:     strconv.FormatUint(uint64(key), 10),
		entered: make(chan struct{}, 1),
		opened:  make(chan struct{}),
	}
	p.release = sync.OnceFunc(func() { close(p.opened) })
	return p
}

func (p *park) wait(dir, name string) {
	if dir != p.dir || !p.armed.Load() || !domainDataFile.MatchString(name) {
		return
	}
	select {
	case p.entered <- struct{}{}:
	default:
	}
	<-p.opened
}

// parkFS is a file system whose channel directories wait on a park. Cesium opens a data
// file through a channel's sub FS or by its path from the root.
type parkFS struct {
	xfs.FS
	park *park
	dir  string
}

func (f parkFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return parkFS{FS: sub, park: f.park, dir: path.Base(name)}, nil
}

func (f parkFS) Open(name string, flag int) (xfs.File, error) {
	dir, base := f.locate(name)
	f.park.wait(dir, base)
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return parkFile{File: file, park: f.park, dir: dir, name: base}, nil
}

func (f parkFS) Stat(name string) (xfs.FileInfo, error) {
	f.park.wait(f.locate(name))
	return f.FS.Stat(name)
}

// locate returns the channel directory and the base name of the file at name.
func (f parkFS) locate(name string) (dir, base string) {
	if d := path.Dir(name); d != "." {
		return path.Base(d), path.Base(name)
	}
	return f.dir, name
}

type parkFile struct {
	xfs.File
	park *park
	dir  string
	name string
}

func (f parkFile) Sync() error {
	f.park.wait(f.dir, f.name)
	return f.File.Sync()
}

var _ = Describe("Check: write control in the framer keeps main's answers", func() {
	var (
		db    *cesium.DB
		svc   *writer.Service
		p     *park
		dataA = channel.NewKey(1, 2)
		heldA = channel.NewKey(1, 3)
		dataB = channel.NewKey(1, 5)
	)
	BeforeEach(func(ctx SpecContext) {
		p = newPark(dataA)
		db = openStoredDB(ctx, parkFS{FS: xfs.NewMem(), park: p})
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       confluence.NewStream[relay.Response](100),
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
		tdb := &testDB{DB: db}
		Expect(tdb.CreateChannel(
			ctx,
			storedChannel(dataA),
			storedChannel(heldA),
			storedChannel(dataB),
		)).To(Succeed())
		svc.SetChannelResolver(tdb)
	})
	open := func(ctx SpecContext, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(svc.Open(ctx, cfg))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}
	// length returns the number of stored samples of key.
	length := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key)))
		return fr.Get(uint32(key)).Len()
	}

	It("Should answer a set authority after a failed write with the first error",
		func(ctx SpecContext) {
			stream, clocks := MustSucceed2(
				svc.NewTimedStream(ctx, controlConfig("broken", 100, dataA)),
			)
			requests := confluence.NewStream[writer.Request]()
			responses := confluence.NewStream[writer.Response](2)
			stream.InFrom(requests)
			stream.OutTo(responses)
			sCtx, cancel := signal.WithCancel(ctx)
			stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			DeferCleanup(func() {
				requests.Close()
				Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
				cancel()
			})
			requests.Inlet() <- writer.Request{
				Command: writer.CommandWrite,
				Frame: frame.NewMulti(
					channel.Keys{clocks[dataA], dataA},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesV[float64](1, 2),
					},
				),
			}
			var failed writer.Response
			Eventually(ctx, responses.Outlet()).Should(Receive(&failed))
			Expect(failed.Err).To(MatchError(validate.ErrValidation))
			requests.Inlet() <- writer.Request{
				Command: writer.CommandSetAuthority,
				Config:  writer.Config{Authorities: []control.Authority{200}},
			}
			var set writer.Response
			Eventually(ctx, responses.Outlet()).Should(Receive(&set))
			Expect(set.Command).To(Equal(writer.CommandSetAuthority))
			Expect(set.Err).To(MatchError(failed.Err))
		})

	It("Should keep the uncommitted data of a group that a refused end of domain "+
		"does not name", func(ctx SpecContext) {
		keys := channel.Keys{dataA, heldA, dataB}
		cfg := controlConfig("writer", 100, keys...)
		cfg.TimeGroups = []channel.Keys{{dataA, heldA}, {dataB}}
		w := open(ctx, cfg)
		Expect(w.Write(clockedFrame(w, keys, 10, 11))).To(BeTrue())
		holder := open(ctx, controlConfig("holder", 200, heldA))
		Expect(w.EndDomain(clocksOf(w, keys[:1]))).To(BeFalse())
		Expect(length(ctx, dataB)).To(BeZero())
		Expect(holder.Close()).To(Succeed())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		for _, key := range keys {
			Expect(length(ctx, key)).To(Equal(int64(2)))
		}
	})

	It("Should end each domain of a call when another writer takes control of a "+
		"channel while the call syncs the ends", func(ctx SpecContext) {
		keys := channel.Keys{dataA, dataB}
		cfg := controlConfig("ender", 200, keys...)
		cfg.TimeGroups = []channel.Keys{{dataA}, {dataB}}
		ender := open(ctx, cfg)
		taker := open(ctx, controlConfig("taker", 100, dataB))
		DeferCleanup(p.release)
		Expect(ender.Write(clockedFrame(ender, keys, 10, 11, 12))).To(BeTrue())
		p.armed.Store(true)
		ended := make(chan bool, 1)
		go func() {
			defer GinkgoRecover()
			ended <- MustSucceed(ender.EndDomain(clocksOf(ender, keys)))
		}()
		// The ender waits in the file system as it syncs dataA, after it ended both
		// domains.
		Eventually(ctx, p.entered).Should(Receive())
		Expect(taker.SetAuthority(writer.Config{
			Authorities: []control.Authority{255},
		})).To(Succeed())
		// The write MAY wait for the sync that the end holds, as it waits for a slow
		// disk.
		wrote := make(chan bool, 1)
		go func() {
			defer GinkgoRecover()
			wrote <- MustSucceed(taker.Write(
				clockedFrame(taker, channel.Keys{dataB}, 13, 14, 15),
			))
		}()
		select {
		case ok := <-wrote:
			wrote <- ok
		case <-time.After(500 * time.Millisecond):
		}
		p.release()
		Expect(receive(ctx, wrote)).To(BeTrue())
		Expect(receive(ctx, ended)).To(BeTrue())
		_, authorized := MustSucceed2(taker.Commit())
		Expect(authorized).To(BeTrue())
		Expect(taker.Close()).To(Succeed())
		Expect(ender.Close()).To(Succeed())
		Expect(length(ctx, dataB)).To(Equal(int64(6)))
	})

	It("Should let a persist only writer end the domain of its channel while a "+
		"live writer controls it", func(ctx SpecContext) {
		live := controlConfig("live", 200, dataA)
		live.Start = 100 * telem.SecondTS
		liveW := open(ctx, live)
		keys := channel.Keys{dataA}
		persist := controlConfig("persist", 100, keys...)
		persist.Mode = writer.ModePersistOnly
		w := open(ctx, persist)
		Expect(w.Write(clockedFrame(w, keys, 10, 11, 12))).To(BeTrue())
		Expect(w.EndDomain(clocksOf(w, keys))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(liveW.Close()).To(Succeed())
		Expect(length(ctx, dataA)).To(Equal(int64(3)))
	})
})

var _ = Describe("Check: a refused delete names the writer that holds the time range",
	func() {
		var (
			host testutil.Node
			keys channel.Keys
		)
		BeforeEach(func(ctx SpecContext) {
			host = testutil.NewNode(ctx)
			keys = createData(ctx, host, "named_holder")
		})
		open := func(
			ctx SpecContext,
			subject control.Subject,
			start telem.TimeStamp,
			mode writer.Mode,
		) *writer.Writer {
			GinkgoHelper()
			w := MustSucceed(host.Framer.OpenWriter(ctx, writer.Config{
				ControlSubject:   subject,
				Keys:             keys,
				Start:            start,
				Mode:             mode,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			return w
		}
		// write writes one sample at each of seconds.
		write := func(w *writer.Writer, seconds ...telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.Write(clockedFrame(w, keys, seconds...))).To(BeTrue())
		}
		heldBy := func(subject control.Subject) string {
			return fmt.Sprintf("because writer %v holds it", subject)
		}

		It("Should name a writer whose domain starts before the start it opened at",
			func(ctx SpecContext) {
				early := control.Subject{Key: "early", Name: "Early"}
				w := open(ctx, early, 10*telem.SecondTS, 0)
				write(w, 5, 6, 7)
				Expect(host.Framer.OpenWriter(ctx, writer.Config{
					ControlSubject: control.Subject{Key: "backfill", Name: "Backfill"},
					Keys:           keys,
					Start:          8 * telem.SecondTS,
					Mode:           writer.ModePersistOnly,
				})).Error().To(SatisfyAll(
					MatchError(control.ErrUnauthorized),
					MatchError(ContainSubstring(heldBy(early))),
				))
			})

		It("Should name the persist only writer that holds a time range, not a live "+
			"writer that opened before it", func(ctx SpecContext) {
			live := control.Subject{Key: "live", Name: "Live"}
			liveW := open(ctx, live, 10*telem.SecondTS, 0)
			write(liveW, 100, 101)
			backfill := control.Subject{Key: "backfill", Name: "Backfill"}
			backfillW := open(
				ctx,
				backfill,
				1*telem.SecondTS,
				writer.ModePersistOnly,
			)
			write(backfillW, 1, 2, 3)
			_, authorized := MustSucceed2(backfillW.Commit())
			Expect(authorized).To(BeTrue())
			Expect(host.Framer.DeleteTimeRange(
				ctx,
				keys,
				(1 * telem.SecondTS).Range(5*telem.SecondTS),
			)).To(SatisfyAll(
				MatchError(control.ErrUnauthorized),
				MatchError(ContainSubstring(heldBy(backfill))),
				Not(MatchError(ContainSubstring(heldBy(live)))),
			))
		})
	})

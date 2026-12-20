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

func indexChannel(key channel.Key) cesium.Channel {
	return cesium.Channel{Key: uint32(key), IsIndex: true, DataType: telem.TimestampT}
}

func dataChannel(key, idx channel.Key) cesium.Channel {
	return cesium.Channel{Key: uint32(key), Index: uint32(idx), DataType: telem.Int64T}
}

// indexRecord returns the record of the index channel key.
func indexRecord(key channel.Key) channel.Channel {
	return channel.Channel{
		Leaseholder: key.Lease(),
		LocalKey:    key.LocalKey(),
		LocalIndex:  key.LocalKey(),
		IsIndex:     true,
		DataType:    telem.TimestampT,
	}
}

// dataRecord returns the record of the Int64 data channel key on the index idx.
func dataRecord(key, idx channel.Key) channel.Channel {
	return channel.Channel{
		Leaseholder: key.Lease(),
		LocalKey:    key.LocalKey(),
		LocalIndex:  idx.LocalKey(),
		DataType:    telem.Int64T,
	}
}

// leasedVirtual returns the record of the leased virtual channel key.
func leasedVirtual(key channel.Key) channel.Channel {
	return channel.Channel{
		Leaseholder: key.Lease(),
		LocalKey:    key.LocalKey(),
		DataType:    telem.Int64T,
		Virtual:     true,
	}
}

// channelRecords resolves the channel records it holds, as the channel service does
// for a writer service.
type channelRecords map[channel.Key]channel.Channel

func newChannelRecords(chs ...channel.Channel) channelRecords {
	r := make(channelRecords, len(chs))
	for _, ch := range chs {
		r[ch.Key()] = ch
	}
	return r
}

// Resolve implements channel.Resolver.
func (r channelRecords) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	records := make(map[channel.Key]channel.Channel, len(keys))
	for _, k := range keys {
		if ch, ok := r[k]; ok {
			records[k] = ch
		}
	}
	return records, nil
}

// controlConfig returns the configuration of a sync writer of the subject name that
// starts at 10s with auth on keys and does not auto commit.
func controlConfig(
	name string,
	auth control.Authority,
	keys ...channel.Key,
) writer.Config {
	return writer.Config{
		ControlSubject:   control.Subject{Key: name, Name: name},
		Keys:             keys,
		Start:            10 * telem.SecondTS,
		Authorities:      []control.Authority{auth},
		EnableAutoCommit: new(false),
		Sync:             new(true),
	}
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
		idxA  = channel.NewKey(1, 1)
		dataA = channel.NewKey(1, 2)
		heldA = channel.NewKey(1, 3)
		idxB  = channel.NewKey(1, 4)
		dataB = channel.NewKey(1, 5)
	)
	BeforeEach(func(ctx SpecContext) {
		p = newPark(idxA)
		db = MustOpenContext(cesium.Open(
			ctx,
			"db",
			cesium.WithFS(parkFS{FS: xfs.NewMem(), park: p}),
		))
		StartRun(db.Run)
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       confluence.NewStream[relay.Response](100),
			RelayStopped: make(chan struct{}),
			Clock:        xtime.Real,
		}))
		svc.SetChannelResolver(newChannelRecords(
			indexRecord(idxA),
			dataRecord(dataA, idxA),
			dataRecord(heldA, idxA),
			indexRecord(idxB),
			dataRecord(dataB, idxB),
		))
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
			keys := channel.Keys{idxA, dataA}
			stream := MustSucceed(
				svc.NewStream(ctx, controlConfig("broken", 100, keys...)),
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
				Frame: frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[float64](1, 2),
				}),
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
		stamps := open(ctx, controlConfig("stamps", 100, idxB))
		Expect(stamps.Write(frame.NewUnary(
			idxB,
			telem.NewSeriesSecondsTSV(10, 11),
		))).To(BeTrue())
		_, authorized := MustSucceed2(stamps.Commit())
		Expect(authorized).To(BeTrue())
		Expect(stamps.Close()).To(Succeed())
		holder := open(ctx, controlConfig("holder", 100, heldA))
		keys := channel.Keys{idxA, dataA, dataB}
		w := open(ctx, controlConfig("writer", 100, keys...))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
			telem.NewSeriesV[int64](3, 4),
		}))).To(BeTrue())
		Expect(w.EndDomain(channel.Keys{idxA})).To(BeFalse())
		_, authorized = MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(holder.Close()).To(Succeed())
		Expect(length(ctx, dataA)).To(Equal(int64(2)))
		Expect(length(ctx, dataB)).To(Equal(int64(2)))
	})

	It("Should end each domain of a call when another writer takes control of an "+
		"index while the call syncs the ends", func(ctx SpecContext) {
		keys := channel.Keys{idxA, idxB}
		ender := open(ctx, controlConfig("ender", 200, keys...))
		taker := open(ctx, controlConfig("taker", 100, idxB))
		DeferCleanup(p.release)
		Expect(ender.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesSecondsTSV(10, 11, 12),
		}))).To(BeTrue())
		p.armed.Store(true)
		ended := make(chan bool, 1)
		go func() {
			defer GinkgoRecover()
			ended <- MustSucceed(ender.EndDomain(keys))
		}()
		// The ender waits in the file system as it syncs idxA, after it ended both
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
			wrote <- MustSucceed(taker.Write(frame.NewUnary(
				idxB,
				telem.NewSeriesSecondsTSV(13, 14, 15),
			)))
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
		Expect(length(ctx, idxB)).To(Equal(int64(6)))
	})

	It("Should let a persist only writer end the domain of its own index while a "+
		"live writer controls its data channel", func(ctx SpecContext) {
		live := controlConfig("live", 200, dataA)
		live.Start = 100 * telem.SecondTS
		liveW := open(ctx, live)
		keys := channel.Keys{idxA, dataA}
		persist := controlConfig("persist", 100, keys...)
		persist.Mode = writer.ModePersistOnly
		w := open(ctx, persist)
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[int64](1, 2, 3),
		}))).To(BeTrue())
		Expect(w.EndDomain(channel.Keys{idxA})).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		Expect(liveW.Close()).To(Succeed())
		Expect(length(ctx, idxA)).To(Equal(int64(3)))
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
			idx, data := createClock(ctx, host, "named_holder")
			keys = channel.Keys{idx, data}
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
		// write writes stamps at the given seconds and one value for each stamp.
		write := func(w *writer.Writer, seconds ...int) {
			GinkgoHelper()
			stamps := make([]telem.TimeStamp, len(seconds))
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				stamps[i] = telem.TimeStamp(s) * telem.SecondTS
				values[i] = int64(s)
			}
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(values),
			}))).To(BeTrue())
		}
		heldBy := func(subject control.Subject) string {
			return fmt.Sprintf("because writer %v holds it", subject)
		}

		It("Should name a writer whose domain starts before the start it opened at",
			func(ctx SpecContext) {
				early := control.Subject{Key: "early", Name: "Early"}
				w := open(ctx, early, 10*telem.SecondTS, 0)
				write(w, 5, 6, 7)
				Expect(host.Framer.DeleteTimeRange(
					ctx,
					keys[1:],
					(5 * telem.SecondTS).Range(8*telem.SecondTS),
				)).To(SatisfyAll(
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
				keys[1:],
				(1 * telem.SecondTS).Range(5*telem.SecondTS),
			)).To(SatisfyAll(
				MatchError(control.ErrUnauthorized),
				MatchError(ContainSubstring(heldBy(backfill))),
				Not(MatchError(ContainSubstring(heldBy(live)))),
			))
		})
	})

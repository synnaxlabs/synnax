// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"bytes"
	"context"
	"math/rand/v2"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// brkSerial runs the jobs it gets one at a time, in the order they came, on one
// goroutine.
type brkSerial struct {
	mu      sync.Mutex
	cond    *sync.Cond
	jobs    []func()
	stopped bool
	done    chan struct{}
}

func newBrkSerial() *brkSerial {
	s := &brkSerial{done: make(chan struct{})}
	s.cond = sync.NewCond(&s.mu)
	go func() {
		defer close(s.done)
		for {
			s.mu.Lock()
			for len(s.jobs) == 0 && !s.stopped {
				s.cond.Wait()
			}
			if len(s.jobs) == 0 {
				s.mu.Unlock()
				return
			}
			job := s.jobs[0]
			s.jobs = s.jobs[1:]
			s.mu.Unlock()
			job()
		}
	}()
	return s
}

// stop ends the goroutine of s once its queue is empty.
func (s *brkSerial) stop() {
	s.mu.Lock()
	s.stopped = true
	s.mu.Unlock()
	s.cond.Signal()
	<-s.done
}

// waiting returns the count of jobs that wait for the job in progress.
func (s *brkSerial) waiting() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.jobs)
}

func (s *brkSerial) run(f func()) {
	s.mu.Lock()
	s.jobs = append(s.jobs, f)
	s.mu.Unlock()
	s.cond.Signal()
}

// brkFiles returns the bytes of every file under dir of fs, by path.
func brkFiles(fs xfs.FS, dir string, out map[string][]byte) {
	GinkgoHelper()
	for _, info := range MustSucceed(fs.List(dir)) {
		name := path.Join(dir, info.Name())
		if info.IsDir() {
			brkFiles(fs, name, out)
			continue
		}
		out[name] = brkReadFile(fs, name)
	}
}

// brkLogView is what two runs of one workload share in a log file: both copies of its
// header, its entries in log order, and whether its last frame is a clean mark. A step
// of the log owner puts each entry queued at its start in one frame, and an idle step
// adds a mark, so the frames, their offsets, and their links depend on timing.
type brkLogView struct {
	headers [2]log.Header
	entries []byte
	count   uint64
	clean   bool
}

// brkView returns the brkLogView of the log file name with bytes b, or the zero
// brkLogView when no switch started the log. It fails when a byte of the file outside
// its headers and frames is not zero.
func brkView(name string, b []byte) brkLogView {
	GinkgoHelper()
	generation := MustSucceed(
		strconv.ParseUint(strings.TrimSuffix(name, ".log"), 16, 64),
	)
	var v brkLogView
	rest := bytes.Clone(b)
	db := MustBeOK(log.HeaderDB(b))
	if h, err := log.DecodeHeader(b, db, generation, 0); err == nil {
		v.headers = [2]log.Header{
			h,
			MustSucceed(
				log.DecodeHeader(b[log.HeaderCopy:], db, generation, log.HeaderCopy),
			),
		}
		// The link to the log before depends on where its frames went.
		v.headers[0].PrevCRC, v.headers[1].PrevCRC = 0, 0
		clear(rest[:log.HeaderSize])
		clear(rest[log.HeaderCopy : log.HeaderCopy+log.HeaderSize])
		brkLogWalk(b, generation, func(off int64, f log.Frame) {
			v.entries = append(v.entries, f.Entries...)
			v.count += uint64(f.Count)
			v.clean = f.Clean
			clear(rest[off : off+int64(f.Size())])
		})
	}
	Expect(slices.IndexFunc(rest, func(c byte) bool { return c != 0 })).
		To(Equal(-1), "a byte of %s outside its headers and frames is not zero", name)
	return v
}

var _ = Describe("Pointer log replay breaker", func() {
	// workload runs one fixed workload on a new database in fs and returns its files.
	workload := func(ctx context.Context) map[string][]byte {
		GinkgoHelper()
		fs := xfs.NewMem()
		serial := newBrkSerial()
		open := func() *cesium.DB {
			GinkgoHelper()
			return MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithRandom(rand.NewPCG(9, 9)),
				cesium.WithExecutor(serial.run),
			))
		}
		db := open()
		stop := StartRun(db.Run)
		idx, data, other := cesium.ChannelKey(
			1,
		), cesium.ChannelKey(
			2,
		), cesium.ChannelKey(
			3,
		)
		keys := []cesium.ChannelKey{idx, data, other}
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			testutil.Channel{Key: other, Index: idx, DataType: telem.StringT},
		)
		second := telem.TimeStamp(0)
		for range 3 {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    (second + 1) * telem.SecondTS,
				Types:    types,
			}))
			for i := range 40 {
				second++
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(second),
					telem.NewSeriesV(int64(second)),
					telem.NewSeriesV("x"),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				if i%3 == 0 {
					Expect(w.Sync(ctx)).To(Succeed())
				}
				if i%17 == 0 {
					Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				}
			}
			Expect(w.Close(ctx)).To(Succeed())
		}
		Expect(db.Delete([]cesium.ChannelKey{other})).To(Succeed())
		// Run removes the files of other after Delete returns. The stop waits for the
		// removal, so each run logs it at the same point.
		Eventually(db.Keys).ShouldNot(ContainElement(HaveField("Key", other)))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db = open()
		stop = StartRun(db.Run)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		serial.stop()
		files := map[string][]byte{}
		brkFiles(fs, "", files)
		return files
	}

	It("Should log the same entries in two runs of one workload, and write the same "+
		"bytes to every other file", func(ctx SpecContext) {
		first, second := workload(ctx), workload(ctx)
		Expect(second).To(HaveLen(len(first)))
		for name, b := range first {
			Expect(second).To(HaveKey(name))
			if strings.HasSuffix(name, ".log") {
				Expect(brkView(name, second[name])).
					To(Equal(brkView(name, b)), "file %s differs", name)
				continue
			}
			Expect(bytes.Equal(second[name], b)).To(BeTrue(), "file %s differs", name)
		}
	})
})

package cesium_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

type halfWriter struct {
	w      *cesium.Writer
	clock  int
	stored bool
	name   string
}

var _ = Describe("ZZ half state", func() {
	It("Should trace", func(ctx SpecContext) {
		shard, _ := strconv.Atoi(os.Getenv("SHARD"))
		n, _ := strconv.Atoi(os.Getenv("SEEDS"))
		out := MustSucceed(os.Create(os.Getenv("TRACE")))
		defer func() { Expect(out.Close()).To(Succeed()) }()
		counts := map[string]int{}
		for i := range n {
			halfPlay(ctx, uint64(shard*100000+i), out, counts)
		}
		fmt.Fprintln(out, "COUNTS", counts)
	}, SpecTimeout(20*time.Minute))
})

func halfPlay(ctx context.Context, id uint64, out *os.File, counts map[string]int) {
	var (
		rng    = rand.New(rand.NewPCG(id, 5))
		mem    = xfs.NewMem()
		faults syncFaults
		clocks = []cesium.ChannelKey{11, 12, 13}
		data   = []cesium.ChannelKey{21, 22}
		types  = map[cesium.ChannelKey]telem.DataType{
			11: telem.TimestampT, 12: telem.TimestampT, 13: telem.TimestampT,
			21: telem.Int64T, 22: telem.StringT,
		}
		next   = []int{10, 10, 10}
		stamps [3]*cesium.Writer
		open   []*halfWriter
		sample = 0
		db     *cesium.DB
		stop   func()
	)
	say := func(op string, err error) {
		text := "ok"
		if err != nil {
			text = strings.ReplaceAll(err.Error(), "\n", " | ")
			counts[strings.Fields(op)[0]+" error"]++
		} else {
			counts[strings.Fields(op)[0]+" ok"]++
		}
		fmt.Fprintf(out, "%d %s: %s\n", id, op, text)
	}
	start := func() {
		db = MustSucceed(cesium.Open(ctx, "",
			cesium.WithFS(syncFaultFS{FS: mem, faults: &faults}), heldIdentity(mem),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithErrorHandler(func(error) {}),
		))
		stop = StartRun(db.Run)
	}
	read := func() {
		for _, k := range []cesium.ChannelKey{11, 12, 13, 21, 22} {
			fr, err := db.Read(ctx, telem.TimeRangeMax, k)
			fmt.Fprintf(out, "  %d %v", k, err)
			for _, s := range fr.Get(k).Series {
				fmt.Fprintf(out, " [%d %x %d+%d]", s.Alignment, s.Data,
					s.TimeRange.Start/telem.SecondTS, s.TimeRange.Span()/telem.Second)
			}
			fmt.Fprintln(out)
		}
	}
	short := func(do func(context.Context) error) error {
		c, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
		defer cancel()
		return do(c)
	}
	series := func(n int) []telem.Series {
		a, b := make([]int64, n), make([]string, n)
		for i := range n {
			sample++
			a[i], b[i] = int64(sample), strconv.Itoa(sample)
		}
		return []telem.Series{telem.NewSeriesV(a...), telem.NewSeriesV(b...)}
	}
	secs := func(c, n int) telem.Series {
		s := make([]telem.TimeStamp, n)
		for i := range s {
			s[i] = telem.TimeStamp(next[c])
			next[c]++
		}
		return telem.NewSeriesSecondsTSV(s...)
	}
	start()
	for step := range 45 {
		c := rng.IntN(3)
		failing := rng.IntN(8) == 0
		switch op := rng.IntN(20); {
		case op < 5:
			// Stamps of a clock alone, which stay not durable for a while.
			if stamps[c] == nil {
				w, err := db.OpenWriter(ctx, cesium.WriterConfig{
					Clock: clocks[c], Channels: clocks[c : c+1], Types: types,
					Start: telem.TimeStamp(next[c]) * telem.SecondTS,
				})
				say(fmt.Sprintf("stampopen %d", c), err)
				if err != nil {
					break
				}
				stamps[c] = w
			}
			_, _, err := stamps[c].Write(ctx, telem.MultiFrame(clocks[c:c+1],
				[]telem.Series{secs(c, 1+rng.IntN(4))}), nil)
			if err == nil {
				_, _, err = stamps[c].Commit(ctx, nil)
			}
			say(fmt.Sprintf("stamp %d", c), err)
			if rng.IntN(3) == 0 {
				faults.segmentSyncs.Store(failing)
				err = stamps[c].Sync(ctx)
				faults.segmentSyncs.Store(false)
				say(fmt.Sprintf("stampsync %d failing %t", c, failing), err)
			}
			if err != nil || rng.IntN(6) == 0 {
				say(fmt.Sprintf("stampclose %d", c), stamps[c].Close(ctx))
				stamps[c] = nil
			}
		case op < 9 && len(open) < 4:
			h := &halfWriter{clock: c, stored: rng.IntN(4) > 0}
			h.name = fmt.Sprintf("w%d/%d/%t", step, c, h.stored)
			cfg := cesium.WriterConfig{
				Clock: clocks[c], Channels: data, Types: types, Inheriting: true,
				Start: telem.TimeStamp(max(10, next[c]-1-rng.IntN(5))) * telem.SecondTS,
			}
			if !h.stored {
				cfg.Channels = append(clocks[c:c+1:c+1], data...)
				cfg.Start = telem.TimeStamp(next[c]) * telem.SecondTS
			} else if rng.IntN(3) == 0 {
				cfg.SyncClock = func(ctx context.Context) error {
					if stamps[c] == nil {
						return nil
					}
					return stamps[c].Sync(ctx)
				}
			}
			var err error
			h.w, err = db.OpenWriter(ctx, cfg)
			say("open "+h.name, err)
			if err == nil {
				open = append(open, h)
			}
		case len(open) == 0:
		case op < 13:
			h := open[rng.IntN(len(open))]
			n := 1 + rng.IntN(3)
			keys, s := data, series(n)
			if !h.stored {
				keys = append(clocks[h.clock:h.clock+1:h.clock+1], data...)
				s = append([]telem.Series{secs(h.clock, n)}, s...)
			}
			one := rng.IntN(3)
			fr, skipped, err := h.w.Write(ctx, telem.MultiFrame(keys, s),
				func(k cesium.ChannelKey) bool { return one < 2 && k == data[one] })
			say(fmt.Sprintf("write %s skip %d gives %t %d", h.name, one, skipped,
				len(fr.RawKeys())), err)
			if rng.IntN(3) > 0 {
				end, _, err := h.w.Commit(ctx, nil)
				say(fmt.Sprintf("commit %s to %d", h.name, end), err)
			}
		case op < 15:
			h := open[rng.IntN(len(open))]
			faults.segmentSyncs.Store(failing)
			err := short(h.w.Sync)
			faults.segmentSyncs.Store(false)
			say(fmt.Sprintf("sync %s failing %t", h.name, failing), err)
		case op < 18 && len(open) > 1:
			from := rng.IntN(len(open))
			to := (from + 1 + rng.IntN(len(open)-1)) % len(open)
			keys := [][]cesium.ChannelKey{data, data[:1], data[1:]}[rng.IntN(3)]
			faults.segmentSyncs.Store(failing)
			err := short(func(ctx context.Context) error {
				return db.Takeover(ctx, open[from].w, open[to].w, keys...)
			})
			faults.segmentSyncs.Store(false)
			say(fmt.Sprintf("takeover %s to %s of %v failing %t", open[from].name,
				open[to].name, keys, failing), err)
		case op < 19:
			i := rng.IntN(len(open))
			h := open[i]
			faults.segmentSyncs.Store(failing)
			err := h.w.Close(ctx)
			faults.segmentSyncs.Store(false)
			open = append(open[:i:i], open[i+1:]...)
			say(fmt.Sprintf("close %s failing %t", h.name, failing), err)
		default:
			from := telem.TimeStamp(10 + rng.IntN(max(1, next[c]-9)))
			tr := (from * telem.SecondTS).Range(
				(from + telem.TimeStamp(1+rng.IntN(5))) * telem.SecondTS)
			keys, under := clocks[c:c+1], clocks[c:c+1]
			if rng.IntN(2) == 0 {
				keys = data
			}
			say(fmt.Sprintf("delete %v from %d", keys, from),
				db.DeleteTimeRange(ctx, keys, under, tr))
		}
		read()
	}
	for _, h := range open {
		say("lastclose "+h.name, h.w.Close(ctx))
	}
	for c, w := range stamps {
		if w != nil {
			say(fmt.Sprintf("laststamps %d", c), w.Close(ctx))
		}
	}
	stop()
	say("dbclose", db.Close(ctx))
	start()
	read()
	stop()
	Expect(db.Close(ctx)).To(Succeed())
}

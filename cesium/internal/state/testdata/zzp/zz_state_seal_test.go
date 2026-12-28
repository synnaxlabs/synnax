package state_test

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// zzLog is a log that takes or refuses its entries in order, when the test says so.
type zzLog struct {
	mu    sync.Mutex
	s     *state.State
	seq   uint64
	queue [][]log.Record
	from  []*zzWriter
	done  [][]log.Record
}

func (l *zzLog) push(w *zzWriter, recs []log.Record) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.queue, l.from = append(l.queue, recs), append(l.from, w)
}

func (l *zzLog) append(e *log.Entry) {
	recs := decode(append([]byte(nil), e.Bytes()...))
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := recs[0].(*log.Reserve); ok {
		l.seq++
		l.done = append(l.done, recs)
		_ = l.s.Durable(l.seq, recs)
		return
	}
	l.queue, l.from = append(l.queue, recs), append(l.from, nil)
}

// step resolves the oldest entry, and reports false when there is none.
func (l *zzLog) step(refuse bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.queue) == 0 {
		return false
	}
	recs, w := l.queue[0], l.from[0]
	l.queue, l.from = l.queue[1:], l.from[1:]
	if w != nil {
		w.inflight, w.refused = false, refuse
	}
	if refuse {
		_ = l.s.Refused(recs, errors.New("log file is full"))
		return true
	}
	l.seq++
	l.done = append(l.done, recs)
	_ = l.s.Durable(l.seq, recs)
	return true
}

type zzSeg struct {
	id  uint64
	len uint32
}

type zzWriter struct {
	w                 *state.Writer
	keys              []uint32
	segs              map[uint32]*zzSeg
	pending           []log.Record
	inflight, refused bool
}

var _ = Describe("ZZ state seal probe", func() {
	It("logs each seal once", func(ctx SpecContext) {
		out := MustSucceed(os.Create(os.Getenv("PROBE_OUT")))
		defer func() { Expect(out.Close()).To(Succeed()) }()
		var n, seals, refusedSeals, takes, switches, cuts, buried int
		bad := map[string]int{}
		end := time.Now().Add(time.Duration(MustSucceed(strconv.Atoi(os.Getenv("PROBE_SECS")))) * time.Second)
		for k := uint64(1); time.Now().Before(end); k++ {
			n++
			rng := rand.New(rand.NewPCG(k, 97))
			l := &zzLog{}
			cfg := config(&appended{})
			cfg.Append = l.append
			cfg.OnHead = func(uint64, *state.Snapshot) {}
			var dmu sync.Mutex
			cfg.OnDead = func(d []state.Dead) { dmu.Lock(); buried += len(d); dmu.Unlock() }
			s := MustSucceed(state.Open(cfg, head(5, 3)))
			l.s = s
			rctx, cancel := context.WithCancel(ctx)
			ran := make(chan error, 1)
			go func() { ran <- s.Run(rctx) }()
			var trace []string
			say := func(f string, args ...any) { trace = append(trace, fmt.Sprintf(f, args...)) }
			var failed error
			chk := func(what string, err error) bool {
				if err != nil && failed == nil {
					failed = errors.Wrap(err, what)
				}
				return failed == nil
			}
			var (
				at      = int64(100)
				number  uint32
				index   uint32
				gen     = uint64(1)
				last    = map[uint32]int64{}
				clocked []*log.Commit
			)
			open := func(w *zzWriter) {
				c := state.WriterConfig{Clock: 5, Start: telem.TimeStamp(at + 1)}
				if len(w.keys) == 1 && len(clocked) > 0 {
					c.Start = telem.TimeStamp(clocked[0].First)
				}
				for _, key := range w.keys {
					c.Keys = append(c.Keys, state.WriterKey{Key: key, DataType: 4})
				}
				var err error
				if w.w, err = s.OpenWriter(ctx, c); err != nil {
					w.w = nil
					if len(w.keys) == 2 {
						chk("open", err)
					}
					return
				}
				w.segs = map[uint32]*zzSeg{}
				for _, key := range w.keys {
					if h, ok, err := w.w.Held(key); err == nil && ok {
						w.segs[key] = &zzSeg{h.ID, h.Length}
					}
				}
				if len(w.keys) == 2 {
					number, err = w.w.NewAlignment()
					index = 0
					chk("alignment", err)
				}
				say("open %v", w.keys)
			}
			flush := func(w *zzWriter) {
				if len(w.pending) == 0 {
					return
				}
				w.inflight = true
				say("push %v %d records", w.keys, len(w.pending))
				l.push(w, w.pending)
				w.pending = nil
			}
			takeBack := func(w *zzWriter) {
				takes++
				w.refused = false
				ss, taken, err := w.w.TakeBack()
				if !chk("take back", err) {
					return
				}
				say("take back %v: %d seals %d taken", w.keys, len(ss), len(taken))
				w.pending, w.segs = nil, map[uint32]*zzSeg{}
				for i := range ss {
					w.pending = append(w.pending, &ss[i])
				}
				if len(w.keys) == 2 {
					clocked = nil
					for _, t := range taken {
						if t.Key == 7 {
							cuts++
						}
					}
					number, err = w.w.NewAlignment()
					index = 0
					chk("alignment", err)
				}
				flush(w)
			}
			slots := func(w *zzWriter, samples uint32) []log.Slot {
				var sl []log.Slot
				for _, key := range w.keys {
					seg := w.segs[key]
					if seg == nil {
						id, err := w.w.NewSegment(key)
						if !chk("segment", err) {
							return nil
						}
						seg = &zzSeg{id: id}
						w.segs[key] = seg
						w.pending = append(w.pending, &log.Create{Segment: id, Key: key, Clock: 5, Version: 1, DataType: 4})
					}
					seg.len += 4 * samples
					sl = append(sl, slot(seg.id, seg.len))
				}
				slices.SortFunc(sl, func(a, b log.Slot) int { return cmp.Compare(a.Segment, b.Segment) })
				return sl
			}
			w1, w2 := &zzWriter{keys: []uint32{5, 6}}, &zzWriter{keys: []uint32{7}}
			act := func(w *zzWriter) {
				l.mu.Lock()
				busy := w.inflight
				l.mu.Unlock()
				if busy {
					return
				}
				if w.w == nil {
					open(w)
					return
				}
				if w.refused {
					takeBack(w)
					return
				}
				switch x := rng.IntN(10); {
				case x < 4 && w == w1:
					samples := uint32(1 + rng.IntN(2))
					sl := slots(w, samples)
					if failed != nil {
						return
					}
					c := commit(samples, number, index, at+1, at+int64(samples), sl...)
					at += int64(samples)
					index += samples
					if _, err := w.w.Commit(nil, c); !chk("commit", err) {
						return
					}
					say("commit 5 6 to %d", at)
					w.pending = append(w.pending, c)
					clocked = append(clocked, c)
				case x < 4:
					if len(clocked) == 0 {
						return
					}
					i := rng.IntN(len(clocked))
					c1 := clocked[i]
					clocked = clocked[i+1:]
					sl := slots(w, c1.Samples)
					if failed != nil {
						return
					}
					c := *c1
					c.Slots = sl
					if _, err := w.w.Commit(nil, &c); !chk("data commit", err) {
						return
					}
					say("commit 7 to %d", c.Last)
					w.pending = append(w.pending, &c)
				case x < 6:
					key := w.keys[rng.IntN(len(w.keys))]
					if seg := w.segs[key]; seg != nil {
						sl, err := w.w.Seal(key)
						if !chk("seal", err) {
							return
						}
						seals++
						say("seal %d segment %d at %d", key, sl.Segment, sl.Length)
						delete(w.segs, key)
						w.pending = append(w.pending, &sl)
					}
				case x < 9:
					if w == w2 {
						for _, r := range w.pending {
							c, ok := r.(*log.Commit)
							if !ok {
								continue
							}
							if err := w.w.StampsDurable(5, c); errors.Is(err, state.ErrStampsNotDurable) {
								return
							} else if err != nil {
								takeBack(w)
								return
							}
						}
					}
					flush(w)
				default:
					if len(w.pending) == 0 {
						chk("close", w.w.Close())
						say("close %v", w.keys)
						w.w = nil
					}
				}
			}
			resolve := func(refuse bool) bool {
				l.mu.Lock()
				what := ""
				if len(l.queue) > 0 && !refuse {
					for _, r := range l.queue[0] {
						switch r := r.(type) {
						case *log.Commit:
							for _, key := range l.from[0].keys {
								last[key] = max(last[key], r.Last)
							}
						case *log.Tombstone:
							if last[r.Key] < r.End {
								last[r.Key] = 0
							}
						}
					}
				}
				if len(l.queue) > 0 {
					for _, r := range l.queue[0] {
						if _, ok := r.(*log.Seal); ok && refuse {
							refusedSeals++
						}
						what += strings.TrimPrefix(fmt.Sprintf("%T ", r), "*log.")
						if sl, ok := r.(*log.Seal); ok {
							what += fmt.Sprintf("%d@%d ", sl.Segment, sl.Length)
						}
					}
				}
				l.mu.Unlock()
				if !l.step(refuse) {
					return false
				}
				say("refused %v: %s", refuse, what)
				chk("settle", s.Settle())
				return true
			}
			for i := 0; i < 60 && failed == nil; i++ {
				switch x := rng.IntN(20); {
				case x < 9:
					act(w1)
				case x < 12:
					act(w2)
				case x < 16:
					resolve(rng.IntN(5) < 2)
				case x < 17:
					gen++
					switches++
					say("switch")
					chk("switch", s.Switch(gen))
					chk("settle", s.Settle())
				default:
					var recs []log.Record
					keys := [][]uint32{{6}, {7}, {6, 7}, {6, 7, 5}}[rng.IntN(4)]
					if len(keys) == 3 {
						if len(w2.pending) > 0 || len(clocked) > 0 && w2.w != nil {
							continue
						}
						clocked = nil
					}
					for _, key := range keys {
						if last[key] > 0 {
							recs = append(recs, &log.Tombstone{Key: key, Start: 0, End: last[key] + 1})
						}
					}
					if len(recs) > 0 {
						say("delete %v", keys)
						l.push(nil, recs)
					}
				}
			}
			// Everything goes well from here on.
			for i := 0; i < 6 && failed == nil; i++ {
				for resolve(false) && failed == nil {
				}
				for _, w := range []*zzWriter{w1, w2} {
					if w.w == nil || failed != nil {
						continue
					}
					if w.refused || (w == w2 && len(w.pending) > 0) {
						takeBack(w)
					} else {
						flush(w)
					}
				}
			}
			for _, w := range []*zzWriter{w1, w2} {
				if w.w != nil && failed == nil {
					chk("close", w.w.Close())
				}
			}
			for i := 0; i < 2 && failed == nil; i++ {
				gen++
				say("switch")
				chk("switch", s.Switch(gen))
				chk("settle", s.Settle())
				for resolve(false) && failed == nil {
				}
			}
			note := func(what string) {
				bad[what]++
				if bad[what] <= 3 {
					fmt.Fprintf(out, "== key %d %s\n  %s\n", k, what, strings.Join(trace, "\n  "))
				}
			}
			show := func(chs []*state.Channel) string {
				var b strings.Builder
				for _, ch := range chs {
					for _, g := range segments(ch) {
						fmt.Fprintf(&b, "%d/%d sealed %v len %d crc %d %v\n", ch.Key, g.ID, g.Sealed, g.Length, g.TailCRC, pointerList(g.Pointers))
					}
				}
				return b.String()
			}
			if failed != nil {
				t := failed.Error()
				t = strings.Map(func(r rune) rune {
					if r >= '0' && r <= '9' {
						return '#'
					}
					return r
				}, strings.SplitN(t, "\n", 2)[0])
				note(t)
			} else if snap, err := s.Snapshot(); err != nil {
				note("snapshot: " + err.Error())
			} else {
				live := show(snap.Channels)
				if strings.Contains(live, "[]") {
					note("a segment with no sample stays")
				}
				var vis []*state.Channel
				for _, ch := range snap.Channels {
					vis = append(vis, s.Channel(ch.Key))
				}
				if show(vis) != live {
					note("the view differs from the durable state")
				}
				re := MustSucceed(state.Open(config(&appended{}), head(5, 3)))
				var rerr error
				for i, recs := range l.done {
					if rerr = re.Replay(uint64(i+1), recs); rerr != nil {
						break
					}
				}
				if rerr != nil {
					note("the replay refuses: " + strings.Map(func(r rune) rune {
						if r >= '0' && r <= '9' {
							return '#'
						}
						return r
					}, rerr.Error()))
				} else {
					rc, stop := context.WithCancel(ctx)
					rd := make(chan error, 1)
					go func() { rd <- re.Run(rc) }()
					rs, err := re.Snapshot()
					if err != nil || show(rs.Channels) != live {
						note("the replay differs")
					}
					stop()
					<-rd
				}
			}
			cancel()
			<-ran
		}
		fmt.Fprintf(out, "keys %d seals %d refused Seals %d take backs %d cut by another %d switches %d buried %d; bad %v\n",
			n, seals, refusedSeals, takes, cuts, switches, buried, bad)
	}, SpecTimeout(3*time.Minute))
})

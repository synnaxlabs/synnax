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
	"context"
	"fmt"
	"hash/fnv"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var errAttack = errors.New("attack")

// attackTrace appends lines to the file that ATTACK_TRACE names, for a diff of builds.
func attackTrace(name string, lines ...string) {
	GinkgoHelper()
	p := os.Getenv("ATTACK_TRACE")
	if p == "" {
		return
	}
	f := MustSucceed(os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644))
	MustSucceed(f.WriteString("== " + name + "\n" + strings.Join(lines, "\n") + "\n"))
	Expect(f.Close()).To(Succeed())
}

func attackFiles(fs xfs.FS, dir string) (out []string) {
	GinkgoHelper()
	for _, e := range MustSucceed(fs.List(dir)) {
		p := path.Join(dir, e.Name())
		if e.IsDir() {
			out = append(out, attackFiles(fs, p)...)
			continue
		}
		out = append(out, fmt.Sprintf("%s %d", p, e.Size()))
	}
	sort.Strings(out)
	return out
}

func attackSum(m map[cesium.ChannelKey][]byte) string {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, int(k))
	}
	sort.Ints(keys)
	var b strings.Builder
	for _, k := range keys {
		h := fnv.New64a()
		_, _ = h.Write(m[cesium.ChannelKey(k)])
		fmt.Fprintf(&b, "%d:%d:%x ", k, len(m[cesium.ChannelKey(k)]), h.Sum64())
	}
	return b.String()
}

var _ = Describe("time attack 13763", func() {
	const (
		idx   cesium.ChannelKey = 700001
		data  cesium.ChannelKey = 700002
		other cesium.ChannelKey = 700003
	)
	all := []cesium.ChannelKey{idx, data, other}
	types := testutil.Types(
		testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		testutil.Channel{Key: other, Index: idx, DataType: telem.Int64T},
	)
	stamp := func(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }
	frame := func(first, n int, base int64) cesium.Frame {
		stamps, v := make([]telem.TimeStamp, n), make([]int64, n)
		for i := range n {
			stamps[i], v[i] = stamp(first+i), base+int64(i)
		}
		return telem.MultiFrame(all, []telem.Series{
			telem.NewSeries(stamps), telem.NewSeries(v), telem.NewSeries(v),
		})
	}
	write := func(ctx context.Context, db *cesium.DB, first, n int, base int64) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: all, Types: types, Clock: idx, Start: stamp(first),
		}))
		MustSucceed2(w.Write(ctx, frame(first, n, base), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	ints := func(fr cesium.Frame, key cesium.ChannelKey) (out []int64) {
		for _, s := range fr.Get(key).Series {
			out = append(out, s.Unmarshal[int64]()...)
		}
		return out
	}

	It("iterators outlive their DB, and a new DB on the same files reads", func(
		ctx SpecContext,
	) {
		faulty := fstestutil.WrapFaultyFS(xfs.NewMem())
		db := openDBOnFS(ctx, faulty, cesium.WithReadsChecked())
		stop := StartRun(db.Run)
		write(ctx, db, 0, 20000, 0)
		open := func(d *cesium.DB) *cesium.Iterator {
			GinkgoHelper()
			return MustSucceed(d.OpenIterator(cesium.IteratorConfig{
				Bounds: telem.TimeRangeMax, Channels: []cesium.ChannelKey{data, other},
				AutoChunkSize: 1 << 10,
			}))
		}
		var its []*cesium.Iterator
		for k := range 12 {
			it := open(db)
			its = append(its, it)
			if k%3 > 0 {
				Expect(it.SeekFirst(ctx)).To(BeTrue())
			}
			if k%3 > 1 {
				Expect(it.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			}
		}
		stop()
		Expect(its[0].Close()).To(Succeed())
		Expect(db.Close(ctx)).To(Succeed())
		Expect(faulty.OpenFiles()).To(BeZero())
		re := openDBOnFS(ctx, faulty, cesium.WithReadsChecked())
		stop = StartRun(re.Run)
		var wg sync.WaitGroup
		for k, it := range its[1:] {
			wg.Go(func() {
				defer GinkgoRecover()
				if k%2 == 0 {
					Expect(it.Next(ctx, cesium.AutoSpan)).To(BeFalse())
					Expect(it.Close()).To(MatchError(cesium.ErrDBClosed))
				} else {
					Expect(it.Close()).To(Succeed())
				}
				Expect(it.Close()).To(Succeed())
			})
			wg.Go(func() {
				defer GinkgoRecover()
				n := open(re)
				Expect(n.SeekFirst(ctx)).To(BeTrue())
				var got []int64
				for n.Next(ctx, cesium.AutoSpan) {
					got = append(got, ints(n.Value(), data)...)
				}
				Expect(got).To(HaveLen(20000))
				Expect(got[19999]).To(Equal(int64(19999)))
				Expect(n.Close()).To(Succeed())
			})
		}
		wg.Wait()
		stop()
		Expect(re.Close(ctx)).To(Succeed())
		Expect(re.Close(ctx)).To(Succeed())
		Expect(faulty.OpenFiles()).To(BeZero())
	})

	It("a read that opens beside a delete reads one life of the key", func(
		ctx SpecContext,
	) {
		const n, lives = 300, 60
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithReadsChecked())
		var begun, gone atomic.Int64
		var ended atomic.Bool
		var reads, cut, empty, refused atomic.Int64
		write(ctx, db, 0, n, 0)
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				defer GinkgoRecover()
				for !ended.Load() {
					low := gone.Load()
					it, err := db.OpenIterator(cesium.IteratorConfig{
						Bounds: telem.TimeRangeMax, Channels: []cesium.ChannelKey{data},
					})
					if err != nil {
						// A delete of the key runs, or its last write did not come yet.
						Expect(err).To(MatchError(cesium.ErrChannelNotFound))
						refused.Add(1)
						continue
					}
					var got []int64
					for ok := it.SeekFirst(ctx); ok && it.Next(ctx, 40*telem.Second); {
						got = append(got, ints(it.Value(), data)...)
					}
					err = it.Close()
					high := begun.Load()
					for i, v := range got {
						life := v / 1000
						Expect(life).To(BeNumerically(">=", low))
						Expect(life).To(BeNumerically("<=", high))
						Expect(v).To(Equal(got[0]/1000*1000 + int64(i)))
					}
					switch {
					case err != nil:
						Expect(err).To(MatchError(cesium.ErrChannelNotFound))
						cut.Add(1)
					case len(got) == 0:
						empty.Add(1)
					default:
						Expect(got).To(HaveLen(n))
						reads.Add(1)
					}
				}
			})
		}
		for life := range lives {
			time.Sleep(3 * time.Millisecond)
			begun.Store(int64(life + 1))
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			gone.Store(int64(life + 1))
			Eventually(func() error {
				w, err := db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: all, Types: types, Clock: idx,
					Start: stamp((life + 1) * 1000),
				})
				if err != nil {
					return err
				}
				_, _, err = w.Write(ctx,
					frame((life+1)*1000, n, int64(life+1)*1000), nil)
				Expect(err).ToNot(HaveOccurred())
				MustSucceed2(w.Commit(ctx, nil))
				return w.Close(ctx)
			}).Should(Succeed())
		}
		ended.Store(true)
		wg.Wait()
		AddReportEntry(fmt.Sprintf("lives: %d whole, %d cut, %d empty, %d refused",
			reads.Load(), cut.Load(), empty.Load(), refused.Load()))
	})

	It("the error of Run comes from the first Close and from no second one", func(
		ctx SpecContext,
	) {
		faulty := fstestutil.WrapFaultyFS(xfs.NewMem())
		db := openDBOnFS(ctx, faulty)
		stop := StartRun(db.Run, MatchError(fstestutil.ErrFault))
		write(ctx, db, 0, 9000, 0)
		Expect(ints(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)), data)).
			To(HaveLen(9000))
		faulty.SetOptions(fstestutil.WithFailWhere(fstestutil.FaultOpClose,
			func(name string) bool { return strings.HasSuffix(name, ".seg") }))
		stop()
		Expect(db.Run(ctx)).ToNot(MatchError(fstestutil.ErrFault))
		Expect(db.Close(ctx)).To(MatchError(fstestutil.ErrFault))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.Run(ctx)).To(MatchError(cesium.ErrDBClosed))
	})

	It("a conversion that stops at any change converts whole at the next open", func(
		ctx SpecContext,
	) {
		root := oldRootOf("two-writers")
		held := attackSum(heldBy(ctx, root))
		for fail := int64(1); ; fail++ {
			disk := xfs.NewMem()
			Expect(oldlayout.Write(disk, root...)).To(Succeed())
			cut := fstestutil.Intercept(disk)
			var n atomic.Int64
			rule := cut.Add(fstestutil.Changes, func(
				_ *fstestutil.Call, next func() error,
			) error {
				if n.Add(1) >= fail {
					return errAttack
				}
				return next()
			})
			errs := &errorLog{}
			db, err := cesium.Open(ctx, "", cesium.WithFS(cut), heldIdentity(disk),
				cesium.WithLogFileSize(minLogFileSize), errs.handler())
			whole := err == nil && n.Load() < fail
			if err == nil {
				Expect(db.Identity().Converted).To(BeTrue())
				rule.Stop()
				Expect(db.Close(ctx)).To(Succeed())
			} else {
				Expect(err).To(MatchError(errAttack))
			}
			rule.Stop()
			left := attackFiles(disk, "")
			re := openDBOnFS(ctx, disk)
			id := re.Identity()
			stop := StartRun(re.Run)
			Expect(attackSum(bytesOf(ctx, re, keysOf(root)))).To(Equal(held))
			keys := MustSucceed(re.Keys())
			stop()
			Expect(re.Close(ctx)).To(Succeed())
			msg := "ok"
			if err != nil {
				msg = err.Error()
			}
			hide := strings.NewReplacer(strconv.FormatUint(id.DB, 10), "DB")
			attackTrace(fmt.Sprintf("convert %d", fail), append([]string{
				msg,
				fmt.Sprint("converted ", id.Converted, " unread ", id.Unread),
				fmt.Sprint("sent ", errs.sent()), fmt.Sprintf("keys %+v", keys),
			},
				"FILES "+hide.Replace(strings.Join(left, ", ")))...)
			if whole {
				AddReportEntry(fmt.Sprintf("%d stops", fail-1))
				Expect(fail).To(BeNumerically(">", 5))
				return
			}
		}
	})

	// Each takeover meets one damage of each of three files: none, a short tail, a
	// zeroed
	// tail, or a failed open. The trace holds what the DB reported and kept.
	It("takeovers of damaged segments report and keep the same", func(ctx SpecContext) {
		takes := map[string][]cesium.ChannelKey{
			"all": all, "data": {idx, data}, "clock": {idx},
		}
		for _, take := range []string{"all", "data", "clock"} {
			for _, dmg := range []string{
				"sss", "s--", "-s-", "-ss", "z--", "-z-", "zs-",
				"-sz", "f--", "-f-", "sf-", "-sf",
				"zf-", "-zf", "zzf", "zsf", "szf", "fzs", "fsz", "zzz", "szz",
			} {
				mem := xfs.NewMem()
				files := fstestutil.Intercept(mem)
				errs := &errorLog{}
				db := openDBOnFS(ctx, files, errs.handler())
				stop := StartRun(db.Run)
				write(ctx, db, 0, 12000, 0)
				var bad []string
				for i, key := range all {
					dir := strconv.Itoa(int(key))
					var name string
					for _, e := range MustSucceed(mem.List(dir)) {
						if strings.HasSuffix(e.Name(), ".seg") {
							name = path.Join(dir, e.Name())
						}
					}
					Expect(name).ToNot(BeEmpty())
					if dmg[i] == 'f' {
						bad = append(bad, name)
						continue
					}
					if dmg[i] == '-' {
						continue
					}
					f := MustSucceed(mem.Open(name, os.O_RDWR))
					size := MustSucceed(f.Stat()).Size()
					at := size &^ 4095
					if dmg[i] == 's' {
						Expect(f.Truncate(at)).To(Succeed())
					} else {
						MustSucceed(f.WriteAt(make([]byte, size-at), at))
					}
					Expect(f.Close()).To(Succeed())
				}
				var rule *fstestutil.Rule
				if len(bad) > 0 {
					// The rule meets each call, as a takeover can leave the bad file
					// alone.
					rule = files.Add(func(*fstestutil.Call) bool { return true }, func(
						c *fstestutil.Call, next func() error,
					) error {
						if strings.HasPrefix(c.Path, path.Dir(bad[0])+"/") &&
							(c.Op == fstestutil.OpOpen || c.Op == fstestutil.OpReadAt) {
							return errAttack
						}
						return next()
					})
				}
				var got []string
				note := func(what string, err error) {
					if err == nil {
						got = append(got, what+" ok")
						return
					}
					got = append(got, what+" "+err.Error())
				}
				w, err := db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: takes[take],
					Types:    types, Clock: idx, Start: stamp(20000),
				})
				note("open", err)
				if err == nil {
					fr := frame(20000, 3, 20000)
					_, _, err = w.Write(ctx, fr.KeepKeys(set.New(takes[take]...)), nil)
					note("write", err)
					_, _, err = w.Commit(ctx, nil)
					note("commit", err)
					note("close", w.Close(ctx))
				}
				if rule != nil {
					rule.Stop()
				}
				for i, err := range errs.sent() {
					got = append(got, fmt.Sprintf("sent %d: %s", i, err.Error()))
				}
				for _, key := range all {
					fr, err := db.Read(ctx, telem.TimeRangeMax, key)
					note(fmt.Sprintf("read %d %d", key, fr.Get(key).Len()), err)
				}
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				re := openDBOnFS(ctx, mem)
				stop = StartRun(re.Run)
				for _, key := range all {
					fr, err := re.Read(ctx, telem.TimeRangeMax, key)
					note(fmt.Sprintf("again %d %d", key, fr.Get(key).Len()), err)
				}
				stop()
				Expect(re.Close(ctx)).To(Succeed())
				attackTrace("takeover "+take+" "+dmg, got...)
			}
		}
	})
})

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
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// partDropCommits is the number of commits to the keys after the create again, of ten
// samples each.
const partDropCommits = 4

// partDropValues returns the values of the first n commits after the create again.
// Commit i holds the stamps from 2000+100i s to 2009+100i s, and each value is its
// stamp in seconds, negated, so no value equals one from before the drop.
func partDropValues(n int) []float64 {
	out := make([]float64, 0, 10*n)
	for i := range n {
		for j := range 10 {
			out = append(out, -float64(2000+100*i+j))
		}
	}
	return out
}

// partDropRecover opens a DB on fs and reads the data key once the part tags of its
// open apply. It returns missing when the DB does not hold the key.
func partDropRecover(
	ctx context.Context,
	fs xfs.FS,
	sizeCap telem.Size,
) (missing bool, values []float64, err error) {
	clock := timetestutil.NewClock(time.Unix(2_000_000, 0))
	db, err := partDelOpen(ctx, fs, clock, sizeCap)
	if err != nil {
		return false, nil, errors.Wrap(err, "open")
	}
	stop := GoRun(ctx, db.Run)
	defer func() { err = errors.Join(err, stop(), db.Close(ctx)) }()
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{partDelNudge},
		Clock:    partDelNudge,
		Start:    100_000 * telem.SecondTS,
		Types: testutil.Types(testutil.Channel{
			Key:      partDelNudge,
			IsIndex:  true,
			DataType: telem.TimestampT,
		}),
	})
	if err != nil {
		return false, nil, errors.Wrap(err, "open writer")
	}
	if err = w.Close(ctx); err != nil {
		return false, nil, errors.Wrap(err, "close writer")
	}
	stored, err := db.Keys()
	if err != nil {
		return false, nil, errors.Wrap(err, "keys")
	}
	if !slices.ContainsFunc(stored, func(k cesium.StoredKey) bool {
		return k.Key == partDelData && !k.Deleted
	}) {
		return true, nil, nil
	}
	values, err = partDelRead(ctx, db)
	return false, values, err
}

var _ = Describe("Check: a drop of parted keys and a create of them again", func() {
	DescribeTable("Should never read a sample from before the drop again",
		func(ctx SpecContext, headFirst bool) {
			const sizeCap = 1 * telem.Byte
			disk := MustSucceed(fault.New(fault.Config{}))
			im := &partDelImages{disk: disk}
			mark := func() int {
				im.mu.Lock()
				defer im.mu.Unlock()
				return len(im.list)
			}
			clock := timetestutil.NewClock(time.Unix(1_000_000, 0))
			fs := &partDelFS{FS: disk, im: im}
			watch, taken := watchHeads()
			db := MustSucceed(partDelOpen(ctx, fs, clock, sizeCap, watch))
			stop := StartRun(db.Run)
			keys := []cesium.ChannelKey{partDelIndex, partDelData}
			index := testutil.Channel{
				Key:      partDelIndex,
				IsIndex:  true,
				DataType: telem.TimestampT,
			}
			data := testutil.Channel{
				Key:      partDelData,
				Index:    partDelIndex,
				DataType: telem.Float64T,
			}
			types := testutil.Types(index, data, testutil.Channel{
				Key:      partDelNudge,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})
			nudges := 0
			nudge := func() {
				GinkgoHelper()
				nudges++
				stamp := telem.TimeStamp(10_000+nudges) * telem.SecondTS
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{partDelNudge},
					Clock:    partDelNudge,
					Start:    stamp,
					Types:    types,
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{partDelNudge},
					[]telem.Series{telem.NewSeries([]telem.TimeStamp{stamp})},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			// commit writes ten samples from stamp first, each valued by sign times its
			// stamp in seconds.
			commit := func(w *cesium.Writer, first int, sign float64) {
				GinkgoHelper()
				stamps := make([]telem.TimeStamp, 10)
				values := make([]float64, 10)
				for j := range stamps {
					stamps[j] = telem.TimeStamp(first+j) * telem.SecondTS
					values[j] = sign * float64(first+j)
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeries(stamps),
					telem.NewSeries(values),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    partDelIndex,
				Start:    100 * telem.SecondTS,
				Types:    types,
			}))
			for i := range partDelCommits {
				commit(w, (i+1)*100, 1)
			}
			Expect(w.Close(ctx)).To(Succeed())
			partDelSwitch(taken, clock, nudge)
			partDelSwitch(taken, clock, nudge)
			_, parts := partedNewest(disk)
			Expect(parts).To(BeNumerically(">", 0), "parts after two switches")
			old := partDelValues(telem.TimeRange{})
			Expect(partDelRead(ctx, db)).To(Equal(old))

			im.set(true, false)
			Expect(db.Delete(keys)).To(Succeed())
			dropAt := mark()
			Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
				HaveField("Key", partDelData),
				HaveField("Deleted", false),
			)))
			if headFirst {
				partDelSwitch(taken, clock, nudge)
			}
			// A writer of a key waits for the files of its drop to go.
			Eventually(func() error {
				var err error
				w, err = db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    partDelIndex,
					Start:    2000 * telem.SecondTS,
					Types:    types,
				})
				if err != nil && !errors.Is(err, cesium.ErrChannelNotFound) {
					return StopTrying("open refused").Wrap(err)
				}
				return err
			}).Should(Succeed())
			createAt := mark()
			commitAt := make([]int, partDropCommits)
			// A Commit is durable once a Sync returns, so each image after the Sync of
			// a commit must hold its samples.
			for i := range partDropCommits {
				commit(w, 2000+100*i, -1)
				Expect(w.Sync(ctx)).To(Succeed())
				commitAt[i] = mark()
			}
			Expect(w.Close(ctx)).To(Succeed())
			all := partDropValues(partDropCommits)
			Expect(partDelRead(ctx, db)).To(Equal(all), "a read after the create")
			partDelSwitch(taken, clock, nudge)
			Expect(partDelRead(ctx, db)).To(Equal(all), "a read after the next head")
			im.set(false, true)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			missing, got := MustSucceed2(partDropRecover(ctx, disk, sizeCap))
			Expect(missing).To(BeFalse())
			Expect(got).To(Equal(all), "a read after a reopen")

			Expect(im.err).ToNot(HaveOccurred())
			Expect(len(im.list)).To(BeNumerically(">", 10), "crash images")
			var failures []string
			for i, img := range im.list {
				acked := 0
				for _, at := range commitAt {
					if i >= at {
						acked++
					}
				}
				for _, kind := range []string{"strict", "lossy"} {
					image := img.strict
					if kind == "lossy" {
						image = img.lossy
					}
					missing, got, err := partDropRecover(ctx, image, sizeCap)
					fresh := slices.Equal(got, partDropValues(acked)) ||
						(acked < partDropCommits &&
							slices.Equal(got, partDropValues(acked+1)))
					switch {
					case err != nil:
						failures = append(failures,
							fmt.Sprintf("%s image %d: %v", kind, i, err))
					case missing && acked == 0:
					case !missing && i < dropAt && slices.Equal(got, old):
					case !missing && i >= dropAt && fresh:
					default:
						failures = append(failures, fmt.Sprintf(
							"%s image %d (drop at %d, create at %d, %d commits): "+
								"missing %v, %v",
							kind,
							i,
							dropAt,
							createAt,
							acked,
							missing,
							got,
						))
					}
				}
				im.list[i] = partDelImage{}
			}
			Expect(failures).To(BeEmpty())
		},
		Entry("a head between the drop and the create", true),
		Entry("the create before the next head", false),
	)
})

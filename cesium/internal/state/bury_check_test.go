// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"context"
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// emptySealed returns the identities of the sealed segments with no pointer in chs. A
// nil Channel holds none.
func emptySealed(chs ...*state.Channel) []uint64 {
	var ids []uint64
	for _, ch := range chs {
		if ch == nil {
			continue
		}
		for seg := range ch.All() {
			if seg.Sealed && seg.Pointers.Len() == 0 {
				ids = append(ids, seg.ID)
			}
		}
	}
	return ids
}

var _ = Describe("Check: a sealed segment with no pointer", func() {
	It("Should leave none in the state after each event and after the replay of a "+
		"crash at each point", func() {
		for runKey := range uint64(8) {
			rnd := rand.New(rand.NewPCG(runKey, 1))
			fs, images := crashImages(runKey)
			st, l, stop := runLogged(fs, noNextLog)
			// pending holds the appends that no step waited on yet.
			var pending []log.Ack
			settle := func() {
				GinkgoHelper()
				for _, f := range pending {
					MustSucceed(f.Wait())
				}
				pending = pending[:0]
			}
			// The readers' view drops a buried segment once the state applies the
			// durable Seal, which is after its append returns.
			expectNone := func(event string) {
				GinkgoHelper()
				Expect(emptySealed(MustSucceed(st.Snapshot()).Channels...)).To(
					BeEmpty(),
					"run key %d, after %s",
					runKey,
					event,
				)
				Eventually(func() []uint64 { return emptySealed(st.Channel(5)) }).
					Should(BeEmpty(), "run key %d, readers after %s", runKey, event)
			}
			// deleteRange deletes the stamps of the writer that started at start, and
			// covers its pointers whole, so the Tombstone has no cut.
			deleteRange := func(start telem.TimeStamp) {
				GinkgoHelper()
				end := start + telem.TimeStamp(1000)
				d := MustSucceed(beginDelete(st, []uint32{5}, st.Drops(), start, end))
				if len(d.Ends) == 0 {
					Expect(d.Release()).To(Succeed())
					return
				}
				Expect(d.Ends).To(Equal([]state.Ends{
					{Key: 5, TimeRange: start.Range(end)},
				}))
				t := &log.Tombstone{Key: 5, Start: int64(start), End: int64(end)}
				Expect(d.Log([]*log.Tombstone{t})).To(Succeed())
			}
			// Each writer creates a segment and commits zero to two samples, of which
			// the last may not be durable. It then seals the segment, leaves it open
			// with no writer for the next writer or switch to seal, or holds it through
			// the crash, for the Restart of the replay to seal. A delete may then take
			// the samples of a writer that let go of its segment.
			generation := uint64(1)
			for i := range 6 {
				start := telem.TimeStamp(1000 * (i + 1))
				w := MustSucceed(
					st.OpenWriter(
						context.Background(),
						clockWriter(int64(start), true, 5),
					),
				)
				// A writer takes over the open segment that a closed writer left.
				if _, held := MustSucceed2(w.Held(5)); held {
					seal := MustSucceed(w.Seal(5))
					pending = append(pending, appendTo(l, &seal))
				}
				id := MustSucceed(w.NewSegment(5))
				MustSucceed(appendTo(l, create(id, 5, 5)).Wait())
				n := MustSucceed(w.NewAlignment())
				for c := range rnd.IntN(3) {
					first := int64(start) + int64(c)
					cm := commit(
						1,
						n,
						uint32(c),
						first,
						first,
						slot(id, uint32(8*(c+1))),
					)
					Expect(w.Commit(nil, cm)).Error().To(Succeed())
					pending = append(pending, appendTo(l, cm))
				}
				expectNone("the commits")
				mode := rnd.IntN(3)
				switch mode {
				case 0:
					seal := MustSucceed(w.Seal(5))
					pending = append(pending, appendTo(l, &seal))
					settle()
					Expect(w.Close()).To(Succeed())
					expectNone("a Seal")
				case 1:
					settle()
					Expect(w.Close()).To(Succeed())
					expectNone("a close")
				}
				if mode != 2 && rnd.IntN(2) == 0 {
					deleteRange(start)
					expectNone("a delete")
				}
				if rnd.IntN(2) == 0 {
					settle()
					generation++
					Expect(st.Switch(generation)).To(Succeed())
					expectNone("a switch")
				}
			}
			settle()
			expectNone("the last event")
			stop()
			taken := images()
			Expect(len(taken)).To(BeNumerically(">", 6))
			for i, image := range append(taken, fs) {
				s := MustSucceed(state.Open(config(&appended{}), head(1, 1)))
				next := MustSucceed(replayInto(s, image, 1))
				Expect(s.Replay(next, []log.Record{&log.Restart{}})).To(Succeed())
				stop := run(s)
				snapshot := MustSucceed(s.Snapshot())
				stop()
				Expect(emptySealed(snapshot.Channels...)).To(
					BeEmpty(),
					"run key %d, crash image %d of %d",
					runKey,
					i,
					len(taken),
				)
				MustSucceed(state.Open(config(&appended{}), snapshot))
			}
		}
	})
})

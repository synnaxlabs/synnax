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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Rewrite", func() {
	var (
		a *appended
		s *state.State
	)
	BeforeEach(func() {
		a = &appended{}
		s = MustSucceed(state.Open(rewriting(a), sample()))
		Expect(s.Replay(10, []log.Record{sealThree, cutThree})).To(Succeed())
		a.s, a.seq = s, 10
		run(s)
	})
	// replacing starts the Replace of segment 3 by id, edited by edit, waits until it
	// is in the log, and returns its records and the channel of its result.
	replacing := func(id uint64, edit func(r *log.Replace)) ([]log.Record, chan error) {
		GinkgoHelper()
		done := make(chan error, 1)
		go func() {
			done <- s.Replace(replaceThree(func(r *log.Replace) {
				r.New = id
				if edit != nil {
					edit(r)
				}
			}))
		}()
		Eventually(a.replaceEntries).Should(HaveLen(1))
		return a.replaceEntries()[0], done
	}
	// stale matches the error of a Replace that the state refuses as stale.
	stale := func(message string) OmegaMatcher {
		return SatisfyAll(
			MatchError(state.ErrStale),
			MatchError(ContainSubstring(message)),
		)
	}

	Describe("Candidates", func() {
		It("Should return each candidate with its key and durable record", func() {
			Expect(s.Candidates()).To(Equal([]state.Candidate{
				{Key: 6, Segment: segments(s.Channel(6))[0], Reclaimable: true},
			}))
		})

		It("Should leave out a segment whose key has a delete intent", func() {
			Expect(a.durable([]log.Record{&log.Intent{Key: 6}})).To(Succeed())
			Expect(s.Candidates()).To(BeEmpty())
		})
	})

	Describe("NewID", func() {
		It("Should give out each identity once, past those that the state holds",
			func() {
				first := MustSucceed(s.NewID())
				Expect(first).To(BeNumerically(">=", 20))
				Expect(s.NewID()).To(Equal(first + 1))
			})

		It("Should fail with the refusal of the Reserve that it waits for", func() {
			errFull := errors.New("disk full")
			a.refuse(errFull)
			Expect(s.NewID()).Error().To(MatchError(errFull))
		})
	})

	Describe("Replace", func() {
		It("Should log the Create of the new segment and the Replace in one entry, "+
			"and return once the entry applies", func() {
			id := MustSucceed(s.NewID())
			records, done := replacing(id, nil)
			Expect(records).To(HaveLen(2))
			Expect(records[0]).To(Equal(&log.Create{
				Segment: id, Key: 6, Clock: 5, Version: 1, DataType: 4,
			}))
			Expect(records[1]).To(Equal(replaceThree(func(r *log.Replace) {
				r.New = id
			})))
			Consistently(done, 20*time.Millisecond).ShouldNot(Receive())
			Expect(a.durable(records)).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
			Expect(segments(s.Channel(6))).To(HaveExactElements(
				HaveField("ID", id),
			))
			Expect(s.Candidates()).To(BeEmpty())
		})

		It("Should return the error of the log that refused its entry", func() {
			errFull := errors.New("disk full")
			records, done := replacing(MustSucceed(s.NewID()), nil)
			Expect(s.Refused(records, errFull)).To(Succeed())
			Eventually(done).Should(Receive(SatisfyAll(
				MatchError(errFull),
				MatchError(state.ErrNotLogged),
			)))
			Expect(
				segments(s.Channel(6)),
			).To(HaveExactElements(HaveField("ID", uint64(3))))
		})

		It("Should not mark the error of a failed log sync, after which the log can "+
			"hold its entry", func() {
			records, done := replacing(MustSucceed(s.NewID()), nil)
			Expect(s.Refused(records, log.ErrSyncFailed)).To(Succeed())
			Eventually(done).Should(Receive(SatisfyAll(
				MatchError(log.ErrSyncFailed),
				Not(MatchError(state.ErrNotLogged)),
			)))
		})

		It("Should refuse as stale the copy of a segment that a Tombstone cut since",
			func() {
				id := MustSucceed(s.NewID())
				Expect(a.durable([]log.Record{&log.Tombstone{
					Key: 6, Start: 25, End: 35,
				}})).To(Succeed())
				Expect(s.Replace(replaceThree(func(r *log.Replace) { r.New = id }))).
					To(stale("segment 3 changed after its copy"))
				Expect(a.replaceEntries()).To(BeEmpty())
			})

		It("Should refuse as stale the copy of a segment that the state took out",
			func() {
				id := MustSucceed(s.NewID())
				Expect(a.durable([]log.Record{&log.Tombstone{
					Key: 6, Start: 0, End: 100,
				}})).To(Succeed())
				Expect(s.Replace(replaceThree(func(r *log.Replace) { r.New = id }))).
					To(stale("segment 3 changed after its copy"))
			})

		It("Should refuse as stale a segment whose key has a delete intent", func() {
			id := MustSucceed(s.NewID())
			Expect(a.durable([]log.Record{&log.Intent{Key: 6}})).To(Succeed())
			Expect(s.Replace(replaceThree(func(r *log.Replace) { r.New = id }))).
				To(stale("key 6 of segment 3 has a delete intent"))
		})

		DescribeTable(
			"Should refuse as stale a segment while a delete of its key or its clock "+
				"is in flight",
			func(key uint32) {
				id := MustSucceed(s.NewID())
				d := MustSucceed(s.BeginDelete([]uint32{key}, s.Drops(), 100, 200))
				Expect(s.Replace(replaceThree(func(r *log.Replace) { r.New = id }))).
					To(stale("a delete of key"))
				Expect(d.Release()).To(Succeed())
			},
			Entry("of its key", uint32(6)),
			Entry("of its clock", uint32(5)),
		)

		It("Should refuse a segment that is no candidate", func() {
			id := MustSucceed(s.NewID())
			Expect(s.Replace(&log.Replace{
				Old: 2, New: id, Length: 24, TailCRC: 1,
				Pointers: []log.Pointer{{
					Length: 24, Samples: 3,
					Alignment: uint64(telem.NewAlignment(1, 0)), First: 10, Last: 30,
				}},
			})).To(SatisfyAll(
				Not(MatchError(state.ErrStale)),
				MatchError(ContainSubstring(
					"replace of segment 2, which is no candidate of a rewrite",
				)),
			))
		})

		It("Should refuse a second Replace while one is in flight", func() {
			id := MustSucceed(s.NewID())
			records, done := replacing(id, nil)
			Expect(s.Replace(replaceThree(func(r *log.Replace) { r.New = id + 1 }))).
				To(MatchError(ContainSubstring(
					"replace of segment 3 while the replace of segment 3 is in flight",
				)))
			Expect(a.durable(records)).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
		})

		DescribeTable(
			"Should hold a delete of the key or the clock of the old segment until the "+
				"Replace applies, then claim on the view that it leaves",
			func(key uint32) {
				id := MustSucceed(s.NewID())
				records, done := replacing(id, nil)
				began := make(chan *state.Delete, 1)
				go func() {
					defer GinkgoRecover()
					began <- MustSucceed(s.BeginDelete([]uint32{key}, s.Drops(), 0, 100))
				}()
				Consistently(began, 20*time.Millisecond).ShouldNot(Receive())
				Expect(a.durable(records)).To(Succeed())
				Eventually(done).Should(Receive(Succeed()))
				var d *state.Delete
				Eventually(began).Should(Receive(&d))
				Expect(d.Release()).To(Succeed())
			},
			Entry("of its key", uint32(6)),
			Entry("of its clock", uint32(5)),
		)

		It(
			"Should log a delete that waited for a Replace after it, so a replay of the "+
				"log gives the live state",
			func() {
				id := MustSucceed(s.NewID())
				records, done := replacing(id, nil)
				began := make(chan *state.Delete, 1)
				go func() {
					defer GinkgoRecover()
					began <- MustSucceed(s.BeginDelete([]uint32{6}, s.Drops(), 25, 35))
				}()
				Expect(a.durable(records)).To(Succeed())
				Eventually(done).Should(Receive(Succeed()))
				var d *state.Delete
				Eventually(began).Should(Receive(&d))
				deleted := &log.Tombstone{Key: 6, Start: 25, End: 35}
				Expect(d.Log([]*log.Tombstone{deleted})).To(Succeed())
				live := segments(s.Channel(6))
				Expect(live).To(HaveExactElements(SatisfyAll(
					HaveField("ID", id),
					HaveField(
						"Pointers",
						state.NewPointers(pointer(1, 0, 10, 10, 0, 4, 1)),
					),
				)))
				replay := MustSucceed(state.Open(rewriting(&appended{}), sample()))
				Expect(
					replay.Replay(10, []log.Record{sealThree, cutThree}),
				).To(Succeed())
				for i, entry := range a.all() {
					Expect(replay.Replay(uint64(11+i), entry)).To(Succeed())
				}
				Expect(segments(replay.Channel(6))).To(Equal(live))
			},
		)

		It("Should apply a Replace whose key gains a delete intent while it is in "+
			"flight, and then the Drop of the key, as a replay does", func() {
			id := MustSucceed(s.NewID())
			records, done := replacing(id, nil)
			Expect(a.durable([]log.Record{&log.Intent{Key: 6}})).To(Succeed())
			Expect(a.durable(records)).To(Succeed())
			Eventually(done).Should(Receive(Succeed()))
			Expect(a.durable([]log.Record{&log.Drop{Key: 6}})).To(Succeed())
			Expect(s.Settle()).To(Succeed())
			Expect(s.Channel(6)).To(BeNil())
			replay := MustSucceed(state.Open(rewriting(&appended{}), sample()))
			entries := a.all()
			Expect(entries[len(entries)-1]).To(Equal(records))
			entries = append(entries[:len(entries)-1],
				[]log.Record{&log.Intent{Key: 6}},
				records,
				[]log.Record{&log.Drop{Key: 6}},
			)
			Expect(replay.Replay(10, []log.Record{sealThree, cutThree})).To(Succeed())
			for i, entry := range entries {
				Expect(replay.Replay(uint64(11+i), entry)).To(Succeed())
			}
			Expect(replay.Channel(6)).To(BeNil())
		})
	})
})

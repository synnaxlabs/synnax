// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log_test

import (
	"context"
	"encoding/binary"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/testutil/opfs"
	"github.com/synnaxlabs/x/errors"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

const (
	// zeroFill is how long a spec waits for Prepare to zero a log file of logSize
	// bytes, which takes seconds on a loaded host.
	zeroFill = 10 * time.Second
	// retry is the PrepareRetry of each log under test.
	retry = time.Minute
)

// switches records the calls that a log makes to its switch hooks.
type switches struct {
	mu       sync.Mutex
	prepared []uint64
	switched []uint64
}

func (s *switches) prepare(next uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prepared = append(s.prepared, next)
}

func (s *switches) onSwitched(gen uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.switched = append(s.switched, gen)
}

func (s *switches) get() ([]uint64, []uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint64(nil), s.prepared...), append([]uint64(nil), s.switched...)
}

// answer is what the ack of an entry returns.
type answer struct {
	Seq uint64
	Err error
}

var _ = Describe("Switch", func() {
	for fsName, makeFS := range fstestutil.FileSystems {
		Context(fsName, func() {
			var (
				// faulty fails the operations that fs cannot.
				faulty *fstestutil.FaultyFS
				fs     *opfs.FS
				l      *log.Log
				ran    chan error
				hook   *durables
				calls  *switches
				clock  *timetestutil.Clock
				// closed matches the error that Run returns as l stops.
				closed types.GomegaMatcher
				// stop ends the context of Run.
				stop context.CancelFunc
			)

			// open starts log 3 of logSize bytes, and answers each Prepare with answer.
			open := func(answer func(next uint64)) {
				GinkgoHelper()
				var answers sync.WaitGroup
				faulty = fstestutil.WrapFaultyFS(makeFS())
				fs = opfs.New(faulty, "open", "close")
				hook, calls, closed = &durables{}, &switches{}, Succeed()
				clock = timetestutil.NewClock(time.Unix(0, 0))
				Expect(log.Prepare(fs, generation, logSize)).To(Succeed())
				l = MustSucceed(log.Start(log.Config{
					FS:        fs,
					Executor:  goExec,
					OnDurable: hook.on,
					OnRefused: hook.onRefused,
					Prepare: func(next uint64) {
						calls.prepare(next)
						answers.Go(func() { answer(next) })
					},
					OnSwitched:    calls.onSwitched,
					PrepareRetry:  retry,
					Clock:         clock,
					DB:            db,
					Generation:    generation,
					Sequence:      5,
					DeleteReserve: reserve,
				}))
				ran = make(chan error, 1)
				ctx, cancel := context.WithCancel(context.Background())
				stop = cancel
				go func() { ran <- l.Run(ctx) }()
				DeferCleanup(func() {
					cancel()
					Eventually(ran).Should(Receive(closed))
					answers.Wait()
				})
			}

			ready := func(next uint64) {
				l.Prepared(next, log.Prepare(fs, next, logSize))
			}

			// fill appends entries until the log has frames past half of its size.
			fill := func() uint64 {
				GinkgoHelper()
				var seq uint64
				for range 3 {
					seq = MustSucceed(l.Append(deleteEntry(logSize / 4)).Wait())
				}
				return seq
			}

			It(
				"Should write the entries that queue past three quarters in one frame "+
					"while the next file is not ready",
				func() {
					open(func(uint64) {})
					fill()
					fs.Hold()
					first := l.Append(of(&log.Drop{Key: 1}))
					Eventually(fs.Held()).Should(Receive())
					later := make([]log.Ack, 5)
					for i := range later {
						later[i] = l.Append(of(&log.Drop{Key: uint32(i + 2)}))
					}
					fs.Free()
					seq := MustSucceed(first.Wait()) + 1
					seqs := make([]uint64, len(later))
					for i, a := range later {
						seqs[i] = MustSucceed(a.Wait())
						Expect(seqs[i]).To(Equal(seq + uint64(i)))
					}
					// The hold may catch the idle mark after fill instead of the frame
					// of first, so first can share the frame of the later entries.
					frames := walkLog(logBytes(fs, generation), generation)
					Expect(frames).To(ContainElement(Satisfy(func(f log.Frame) bool {
						return f.Sequence <= seqs[0] &&
							seqs[len(seqs)-1] < f.Sequence+uint64(f.Count)
					})), "one frame holds sequences %v", seqs)
				},
			)

			It(
				"Should switch to the next log before a frame passes three quarters, "+
					"and link it to the last frame",
				func() {
					done := make(chan uint64, 4)
					open(func(next uint64) {
						ready(next)
						done <- next
					})
					Eventually(done, zeroFill).
						Should(Receive(Equal(uint64(generation + 1))))
					last := fill()
					Expect(last).To(Equal(uint64(7)))
					old := walkLog(logBytes(fs, generation), generation)
					next := logBytes(fs, generation+1)
					h := MustSucceed(log.DecodeHeader(next, db, generation+1, 0))
					Expect(h.Sequence).To(Equal(uint64(7)))
					Expect(h.PrevCRC).To(Equal(old[len(old)-1].CRC))
					frames := walkLog(next, generation+1)
					Expect(frames[0].Sequence).To(Equal(uint64(7)))
					Expect(frames[0].PrevCRC).
						To(Equal(binary.LittleEndian.Uint32(next[60:])))
					Eventually(func() []uint64 {
						p, _ := calls.get()
						return p
					}).Should(Equal([]uint64{4, 5}))
					_, switched := calls.get()
					Expect(switched).To(Equal([]uint64{4}))
				},
			)

			It(
				"Should go on in the live log past three quarters "+
					"until the next file is ready, then switch",
				func() {
					asked := make(chan uint64, 4)
					open(func(next uint64) { asked <- next })
					Eventually(asked).Should(Receive(Equal(uint64(generation + 1))))
					Expect(fill()).To(Equal(uint64(7)))
					Expect(
						MustSucceed(fs.Exists(log.Name(generation + 1))),
					).To(BeFalse())
					ready(generation + 1)
					Expect(l.Append(bigEntry(logSize / 8)).Wait()).To(Equal(uint64(8)))
					frames := walkLog(logBytes(fs, generation+1), generation+1)
					Expect(frames[0].Sequence).To(Equal(uint64(8)))
					_, switched := calls.get()
					Expect(switched).To(Equal([]uint64{4}))
				},
			)

			It(
				"Should take the next fenced entry in the next log after one did not fit "+
					"in the last",
				func() {
					done := make(chan uint64, 4)
					open(func(next uint64) {
						ready(next)
						done <- next
					})
					Eventually(done, zeroFill).
						Should(Receive(Equal(uint64(generation + 1))))
					Expect(l.Append(commitEntry(log.MaxFrame)).Wait()).Error().
						To(MatchError(ContainSubstring("does not fit in log 3")))
					Expect(l.Append(commitEntry(64)).Wait()).To(Equal(uint64(5)))
					_, switched := calls.get()
					Expect(switched).To(Equal([]uint64{4}))
				},
			)

			// openReady opens the log, and waits until the file of the next log is
			// ready.
			openReady := func() {
				GinkgoHelper()
				prepared := make(chan struct{})
				open(func(next uint64) {
					ready(next)
					if next == generation+1 {
						close(prepared)
					}
				})
				Eventually(prepared, zeroFill).Should(BeClosed())
			}
			switchedTo := func() []uint64 {
				_, s := calls.get()
				return s
			}

			It("Should switch at a Switch when the live log holds an entry", func() {
				openReady()
				MustSucceed(l.Append(commitEntry(64)).Wait())
				Expect(switchedTo()).To(BeEmpty())
				l.Switch()
				Eventually(switchedTo).Should(Equal([]uint64{generation + 1}))
			})

			It(
				"Should close the file of each log, at a switch and as Run ends",
				func() {
					openReady()
					MustSucceed(l.Append(commitEntry(64)).Wait())
					l.Switch()
					Eventually(switchedTo).Should(Equal([]uint64{generation + 1}))
					stop()
					Eventually(ran).Should(HaveLen(1))
					Expect(fs.Ops()).To(ContainElements(
						"open "+log.Name(generation),
						"open "+log.Name(generation+1),
					))
					// The Prepare of the log after them can still hold its file.
					Eventually(func() map[string]int {
						left := map[string]int{}
						for _, op := range fs.Ops() {
							kind, name, _ := strings.Cut(op, " ")
							if kind == "open" {
								left[name]++
							} else if left[name]--; left[name] == 0 {
								delete(left, name)
							}
						}
						return left
					}, zeroFill).Should(BeEmpty())
				},
			)

			It("Should keep an empty log at a Switch, and switch after its next entry",
				func() {
					openReady()
					l.Switch()
					Consistently(switchedTo).Should(BeEmpty())
					MustSucceed(l.Append(commitEntry(64)).Wait())
					Eventually(switchedTo).Should(Equal([]uint64{generation + 1}))
				})

			It("Should switch at a Switch once the file of the next log is ready, "+
				"with no later entry", func() {
				asked := make(chan uint64, 2)
				open(func(next uint64) { asked <- next })
				MustSucceed(l.Append(commitEntry(64)).Wait())
				l.Switch()
				var next uint64
				Eventually(asked).Should(Receive(&next))
				Consistently(switchedTo).Should(BeEmpty())
				ready(next)
				Eventually(switchedTo).Should(Equal([]uint64{generation + 1}))
			})

			// errNoSpace is the error of each Prepare that failing answers.
			errNoSpace := errors.New("no space")
			// failing answers each Prepare with an error, and sends its generation on
			// failed once the log has the answer.
			failing := func(failed chan<- uint64) func(next uint64) {
				return func(next uint64) {
					l.Prepared(next, errNoSpace)
					failed <- next
				}
			}

			prepared := func() []uint64 {
				p, _ := calls.get()
				return p
			}

			// answers waits for each of acks in turn, and sends its answer.
			answers := func(acks ...log.Ack) <-chan answer {
				ch := make(chan answer, len(acks))
				go func() {
					for _, a := range acks {
						seq, err := a.Wait()
						ch <- answer{Seq: seq, Err: err}
					}
				}()
				return ch
			}

			// heldPastEnd opens a log whose Prepare waits, fills it past three
			// quarters, and appends entries, of which the first does not fit before
			// the end limit. It checks that no entry gets an answer before the next
			// file is ready, makes it ready, and returns the answers.
			heldPastEnd := func(entries ...*log.Entry) <-chan answer {
				GinkgoHelper()
				asked := make(chan uint64, 4)
				open(func(next uint64) { asked <- next })
				Eventually(asked).Should(Receive(Equal(uint64(generation + 1))))
				Expect(fill()).To(Equal(uint64(7)))
				acks := make([]log.Ack, len(entries))
				for i, e := range entries {
					acks[i] = l.Append(e)
				}
				got := answers(acks...)
				Consistently(got).WithTimeout(100 * time.Millisecond).
					ShouldNot(Receive())
				ready(generation + 1)
				return got
			}

			It(
				"Should keep an entry that does not fit, and each later one, until the "+
					"next file is ready, then log them in it in queue order",
				func() {
					got := heldPastEnd(commitEntry(logSize/4), commitEntry(64))
					Eventually(got, zeroFill).Should(Receive(Equal(answer{Seq: 8})))
					Eventually(got).Should(Receive(Equal(answer{Seq: 9})))
					Expect(hook.refusals()).To(BeEmpty())
					frames := walkLog(logBytes(fs, generation+1), generation+1)
					Expect(frames[0].Sequence).To(Equal(uint64(8)))
					var count uint32
					for _, f := range frames {
						count += f.Count
					}
					Expect(count).To(Equal(uint32(2)))
					Expect(switchedTo()).To(Equal([]uint64{4}))
				},
			)

			It(
				"Should log an entry of the delete reserve that queues behind an entry "+
					"that waits for the next file after that entry",
				func() {
					got := heldPastEnd(commitEntry(logSize/4), deleteEntry(64))
					Eventually(got, zeroFill).Should(Receive(Equal(answer{Seq: 8})))
					Eventually(got).Should(Receive(Equal(answer{Seq: 9})))
					Expect(hook.refusals()).To(BeEmpty())
					seqs, records := hook.get()
					Expect(seqs[len(seqs)-2:]).To(Equal([]uint64{8, 9}))
					Expect(records[len(records)-2][0]).To(BeAssignableToTypeOf(
						&log.Commit{},
					))
					Expect(records[len(records)-1][0]).To(BeAssignableToTypeOf(
						&log.Drop{},
					))
				},
			)

			It(
				"Should refuse an entry that waits for the next file, and each later "+
					"Commit, when the log closes before the file is ready",
				func() {
					asked := make(chan uint64, 4)
					open(func(next uint64) { asked <- next })
					Eventually(asked).Should(Receive(Equal(uint64(generation + 1))))
					Expect(fill()).To(Equal(uint64(7)))
					got := answers(
						l.Append(commitEntry(logSize/4)),
						l.Append(commitEntry(64)),
					)
					Consistently(got).WithTimeout(100 * time.Millisecond).
						ShouldNot(Receive())
					stop()
					Eventually(got).Should(Receive(HaveField(
						"Err",
						MatchError(ContainSubstring(full)),
					)))
					Eventually(got).Should(Receive(HaveField("Err", MatchError(
						ContainSubstring(
							"log 3 refuses each fenced entry after one that did not fit",
						),
					))))
					Expect(hook.refusals()).To(HaveLen(2))
					Expect(switchedTo()).To(BeEmpty())
				},
			)

			It(
				"Should refuse the first entry that does not fit, and each later "+
					"Commit, while the delete reserve still goes, once the next file "+
					"failed",
				func() {
					failed := make(chan uint64, 4)
					open(failing(failed))
					Eventually(failed).Should(Receive(Equal(uint64(generation + 1))))
					Expect(fill()).To(Equal(uint64(7)))
					got := answers(
						l.Append(commitEntry(logSize/4)),
						l.Append(commitEntry(64)),
						l.Append(deleteEntry(64)),
					)
					Eventually(got).Should(Receive(HaveField(
						"Err",
						SatisfyAll(
							MatchError(ContainSubstring(full)),
							MatchError(errNoSpace),
						),
					)))
					Eventually(got).Should(Receive(HaveField("Err", MatchError(
						ContainSubstring(
							"log 3 refuses each fenced entry after one that did not fit",
						),
					))))
					Eventually(got).Should(Receive(Equal(answer{Seq: 8})))
					Expect(hook.refusals()).To(HaveLen(2))
				},
			)

			It("Should stay in the live log when the next file fails, and not ask "+
				"again before the retry interval passes", func() {
				failed := make(chan uint64, 4)
				open(failing(failed))
				Eventually(failed).Should(Receive(Equal(uint64(generation + 1))))
				Expect(fill()).To(Equal(uint64(7)))
				clock.Advance(retry - time.Nanosecond)
				Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).To(Equal(uint64(8)))
				var entries uint32
				for _, f := range walk(fileBytes(fs)) {
					entries += f.Count
				}
				Expect(entries).To(Equal(uint32(4)))
				Expect(prepared()).To(Equal([]uint64{4}))
				_, switched := calls.get()
				Expect(switched).To(BeEmpty())
			})

			It("Should refuse an entry for space with the last failure of the next "+
				"file, also while the log asks for that file again", func() {
				open(func(uint64) {})
				Expect(l.Append(commitEntry(logSize - reserve)).Wait()).Error().
					To(MatchError(HaveSuffix(full)))
				l.Prepared(generation+1, syscall.ENOSPC)
				By("Leaving that failure out for an entry that no log file takes")
				Expect(l.Append(deleteEntry(log.MaxFrame)).Wait()).Error().
					To(MatchError(HaveSuffix(full)))
				Expect(l.Append(deleteEntry(logSize)).Wait()).Error().
					To(MatchError(HaveSuffix(full)))
				Expect(l.Append(commitEntry(logSize - reserve)).Wait()).Error().
					To(MatchError(HaveSuffix("log file is full")))
				refused := And(
					MatchError(ContainSubstring("log file is full")),
					MatchError(ContainSubstring("the file of log 4 is not ready")),
					MatchError(syscall.ENOSPC),
				)
				Expect(l.Append(commitEntry(64)).Wait()).Error().To(refused)
				clock.Advance(retry)
				Expect(l.Append(commitEntry(64)).Wait()).Error().To(refused)
				Expect(prepared()).To(Equal([]uint64{4, 4}))
			})

			It("Should ask again once for a failed next file, on the first frame past "+
				"three quarters at least the retry interval after the failure", func() {
				failed := make(chan uint64, 4)
				open(failing(failed))
				Eventually(failed).Should(Receive(Equal(uint64(generation + 1))))
				Expect(fill()).To(Equal(uint64(7)))
				clock.Advance(retry)
				Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).To(Equal(uint64(8)))
				Expect(prepared()).To(Equal([]uint64{4, 4}))
				Eventually(failed).Should(Receive(Equal(uint64(generation + 1))))
				Expect(l.Append(of(&log.Drop{Key: 2})).Wait()).To(Equal(uint64(9)))
				Expect(prepared()).To(Equal([]uint64{4, 4}))
			})

			It("Should switch a log that refuses every Commit for space once the next "+
				"file is ready after the retry interval", func() {
				failed, done := make(chan uint64, 4), make(chan uint64, 4)
				var answers atomic.Int32
				open(func(next uint64) {
					if answers.Add(1) == 1 {
						failing(failed)(next)
						return
					}
					ready(next)
					done <- next
				})
				Eventually(failed).Should(Receive(Equal(uint64(generation + 1))))
				Expect(fill()).To(Equal(uint64(7)))
				Expect(l.Append(commitEntry(logSize / 4)).Wait()).Error().
					To(MatchError(ContainSubstring(full)))
				Expect(prepared()).To(Equal([]uint64{4}))
				clock.Advance(retry)
				Expect(l.Append(commitEntry(64)).Wait()).Error().To(MatchError(
					ContainSubstring(
						"log 3 refuses each fenced entry after one that did not fit",
					),
				))
				Eventually(done, zeroFill).
					Should(Receive(Equal(uint64(generation + 1))))
				Expect(l.Append(commitEntry(64)).Wait()).To(Equal(uint64(8)))
				Expect(prepared()).To(Equal([]uint64{4, 4, 5}))
				_, switched := calls.get()
				Expect(switched).To(Equal([]uint64{4}))
			})

			It(
				"Should switch a log under three quarters that refuses every Commit for "+
					"space once the next file is ready after the retry interval",
				func() {
					failed, done := make(chan uint64, 4), make(chan uint64, 4)
					var answers atomic.Int32
					open(func(next uint64) {
						if answers.Add(1) == 1 {
							failing(failed)(next)
							return
						}
						ready(next)
						done <- next
					})
					Eventually(failed).Should(Receive(Equal(uint64(generation + 1))))
					Expect(l.Append(commitEntry(logSize - reserve)).Wait()).Error().
						To(MatchError(ContainSubstring(full)))
					refused := MatchError(ContainSubstring(
						"log 3 refuses each fenced entry after one that did not fit",
					))
					Expect(l.Append(commitEntry(64)).Wait()).Error().To(refused)
					Expect(prepared()).To(Equal([]uint64{4}))
					clock.Advance(retry)
					Expect(l.Append(commitEntry(64)).Wait()).Error().To(refused)
					Eventually(done, zeroFill).
						Should(Receive(Equal(uint64(generation + 1))))
					Expect(l.Append(commitEntry(64)).Wait()).To(Equal(uint64(5)))
					Expect(switchedTo()).To(Equal([]uint64{4}))
				},
			)

			It(
				"Should count the entries ahead in the same frame toward the end of the "+
					"log while the next file is not ready",
				func() {
					failed := make(chan uint64, 4)
					open(failing(failed))
					Eventually(failed).Should(Receive(Equal(uint64(generation + 1))))
					fs.Hold()
					first := l.Append(commitEntry(64))
					Eventually(fs.Held()).Should(Receive())
					fit := []log.Ack{
						l.Append(commitEntry(logSize * 3 / 8)),
						l.Append(commitEntry(logSize * 3 / 8)),
					}
					over := l.Append(commitEntry(logSize / 4))
					fs.Free()
					Expect(first.Wait()).To(Equal(uint64(5)))
					Expect(fit[0].Wait()).To(Equal(uint64(6)))
					Expect(fit[1].Wait()).To(Equal(uint64(7)))
					Expect(over.Wait()).Error().To(MatchError(ContainSubstring(full)))
				},
			)

			// half appends two entries, so the next of their size passes three
			// quarters.
			half := func() {
				GinkgoHelper()
				for range 2 {
					MustSucceed(l.Append(deleteEntry(logSize / 4)).Wait())
				}
			}

			It("Should go on in the live log when the write of the next header fails, "+
				"and switch once the next file is ready again", func() {
				done := make(chan uint64, 4)
				open(func(next uint64) {
					ready(next)
					done <- next
				})
				Eventually(done, zeroFill).
					Should(Receive(Equal(uint64(generation + 1))))
				half()
				fault := errors.New("no space left on device")
				fs.FailWrite(fault)
				Expect(l.Append(deleteEntry(logSize / 4)).Wait()).Error().
					To(MatchError(fault))
				Expect(fs.Exists(log.Name(generation + 1))).To(BeFalse())
				fs.FailWrite(nil)
				Expect(l.Append(deleteEntry(logSize / 4)).Wait()).To(Equal(uint64(7)))
				Expect(prepared()).To(Equal([]uint64{4}))
				clock.Advance(retry)
				Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).To(Equal(uint64(8)))
				Eventually(done, zeroFill).
					Should(Receive(Equal(uint64(generation + 1))))
				Expect(switchedTo()).To(BeEmpty())
				Expect(l.Append(of(&log.Drop{Key: 2})).Wait()).To(Equal(uint64(9)))
				Expect(switchedTo()).To(Equal([]uint64{4}))
				old := walkLog(logBytes(fs, generation), generation)
				h := MustSucceed(log.DecodeHeader(
					logBytes(fs, generation+1), db, generation+1, 0,
				))
				Expect(h.Sequence).To(Equal(uint64(9)))
				Expect(h.PrevCRC).To(Equal(old[len(old)-1].CRC))
			})

			It("Should go on in the live log while the next file does not open, keep "+
				"the file, and switch once it opens", func() {
				done := make(chan uint64, 4)
				open(func(next uint64) {
					ready(next)
					done <- next
				})
				Eventually(done, zeroFill).
					Should(Receive(Equal(uint64(generation + 1))))
				half()
				// Another program holds the file, so it does not go away either.
				next := log.Name(generation + 1)
				faulty.SetOptions(
					fstestutil.WithFailOpen(next),
					fstestutil.WithFailRemove(next),
				)
				Expect(l.Append(deleteEntry(logSize / 4)).Wait()).To(Equal(uint64(7)))
				clock.Advance(retry)
				Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).To(Equal(uint64(8)))
				Eventually(done).Should(Receive(Equal(uint64(generation + 1))))
				Expect(l.Append(of(&log.Drop{Key: 2})).Wait()).To(Equal(uint64(9)))
				Expect(fs.Exists(next)).To(BeTrue())
				Expect(switchedTo()).To(BeEmpty())
				faulty.SetOptions()
				clock.Advance(retry)
				Expect(l.Append(of(&log.Drop{Key: 3})).Wait()).To(Equal(uint64(10)))
				Eventually(done, zeroFill).
					Should(Receive(Equal(uint64(generation + 1))))
				Expect(l.Append(of(&log.Drop{Key: 4})).Wait()).To(Equal(uint64(11)))
				Expect(switchedTo()).To(Equal([]uint64{4}))
			})

			It(
				"Should write every entry ahead of a failed next header once, and those "+
					"after it in the live log",
				func() {
					openReady()
					half()
					fs.Hold()
					first := l.Append(of(&log.Drop{Key: 1}))
					Eventually(fs.Held()).Should(Receive())
					ahead := l.Append(of(&log.Drop{Key: 2}))
					after := l.Append(deleteEntry(logSize / 4))
					faulty.SetOptions(
						fstestutil.WithFailWriteAt(log.Name(generation + 1)),
					)
					fs.Free()
					Expect(first.Wait()).To(Equal(uint64(7)))
					Expect(ahead.Wait()).To(Equal(uint64(8)))
					Expect(after.Wait()).To(Equal(uint64(9)))
					Expect(switchedTo()).To(BeEmpty())
				},
			)

			It(
				"Should keep a Switch whose next header fails, and switch once the "+
					"next file is ready again",
				func() {
					done := make(chan uint64, 4)
					open(func(next uint64) {
						ready(next)
						done <- next
					})
					Eventually(done, zeroFill).
						Should(Receive(Equal(uint64(generation + 1))))
					MustSucceed(l.Append(commitEntry(64)).Wait())
					faulty.SetOptions(
						fstestutil.WithFailWriteAt(log.Name(generation + 1)),
					)
					l.Switch()
					Eventually(func() (bool, error) {
						return fs.Exists(log.Name(generation + 1))
					}).Should(BeFalse())
					faulty.SetOptions()
					// This ack comes after the step of the failed switch.
					MustSucceed(l.Append(commitEntry(64)).Wait())
					Expect(prepared()).To(Equal([]uint64{4}))
					clock.Advance(retry)
					MustSucceed(l.Append(commitEntry(64)).Wait())
					Eventually(switchedTo, zeroFill).Should(Equal([]uint64{4}))
				},
			)

			DescribeTable(
				"Should fail the log until a restart when the switch fails at",
				func(fail func(err error)) {
					openReady()
					half()
					fault := fstestutil.ErrFault
					fail(fault)
					failed := SatisfyAll(
						MatchError(log.ErrSyncFailed),
						MatchError(fault),
						MatchError(ContainSubstring(
							"log 3 failed, and no entry is durable until a restart",
						)),
					)
					closed = failed
					Expect(l.Append(deleteEntry(logSize / 4)).Wait()).Error().To(failed)
					fail(nil)
					fs.FailWrite(nil)
					Expect(l.Append(of(&log.Drop{Key: 1})).Wait()).Error().To(failed)
					Expect(switchedTo()).To(BeEmpty())
				},
				Entry("the sync of the next header", func(err error) {
					fs.FailSync(log.Name(generation+1), err)
				}),
				Entry("the removal of a file whose header failed", func(err error) {
					fs.FailWrite(errors.New("no space left on device"))
					if err == nil {
						faulty.SetOptions()
						return
					}
					faulty.SetOptions(
						fstestutil.WithFailRemove(log.Name(generation + 1)),
					)
				}),
				Entry("the sync of the removal of a file whose header failed", func(
					err error,
				) {
					fs.FailWrite(errors.New("no space left on device"))
					fs.FailSyncDir(err)
				}),
			)
		})
	}
})

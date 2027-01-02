// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package backup_test

import (
	"archive/tar"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/backup"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	xnet "github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Run", func() {
	const interval = time.Hour
	var (
		// start is on a second, as the time of each backup is.
		start   = time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
		a       *coreA
		b       openCore
		key     link.Key
		clock   *timetestutil.Clock
		backups *link.Backups
		// since says for each link since when it was connected at the last look.
		since map[link.Key]telem.TimeStamp
	)
	BeforeEach(func(ctx SpecContext) {
		since = make(map[link.Key]telem.TimeStamp)
		a, b = openCoreA(ctx), open(ctx, "Core B")
		key = b.dial(ctx, a)
		clock = timetestutil.NewClock(start)
		backups = &link.Backups{Interval: telem.TimeSpan(interval), Keep: 3}
	})

	// keep makes the link with key keep backups, or none for nil.
	keep := func(ctx context.Context, key link.Key, backups *link.Backups) {
		GinkgoHelper()
		act := link.NewRemoveAction(link.RemovePayload{Key: "backups"})
		if backups != nil {
			act = link.NewSetAction(link.SetPayload{
				Path: []string{"backups"}, Value: *backups,
			})
		}
		Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
			return b.Link.NewWriter(tx).Apply(ctx, key, act)
		})).To(Succeed())
	}
	awaitLink := func(ctx context.Context, connected bool) {
		GinkgoHelper()
		state := link.StateDisconnected
		if connected {
			state = link.StateConnected
		}
		Eventually(b.linkStatus).WithArguments(ctx, key).
			WithTimeout(10 * time.Second).
			Should(HaveField("Details.State", state))
		if connected {
			since[key] = MustSucceed(b.linkStatus(ctx, key)).Time
		}
	}
	run := func() (stop func()) {
		GinkgoHelper()
		return StartRun(MustSucceed(backup.OpenService(backup.ServiceConfig{
			DB:      b.db,
			Storage: b.storage.Layer,
			Link:    b.Link,
			Status:  b.Status,
			Clock:   clock,
		})).Run)
	}
	// begin runs the service once the link is as connected says and keeps backups.
	begin := func(ctx context.Context, connected bool) (stop func()) {
		GinkgoHelper()
		awaitLink(ctx, connected)
		keep(ctx, key, backups)
		return run()
	}
	// wasCut reports whether the link with key ended by itself since the last call, and
	// fails while it is still down. A link lives on real time: it ends when the
	// computer is so slow that no beat comes back for one second.
	wasCut := func(ctx context.Context, g Gomega, key link.Key) bool {
		GinkgoHelper()
		last := since[key]
		s, err := b.linkStatus(ctx, key)
		if errors.Is(err, query.ErrNotFound) {
			return false
		}
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(s.Details.State).To(Equal(link.StateConnected))
		since[key] = s.Time
		return s.Time != last
	}
	// lookAgain makes each keeper look again, at the same time of the clock, when a cut
	// of its link spoiled its look. It reports whether one does.
	lookAgain := func(g Gomega) bool {
		GinkgoHelper()
		if a.refused.Load() || a.up.Err() != nil {
			return false
		}
		ctx := GinkgoT().Context()
		// Only a keeper whose link is down tries again within a minute. It can know of
		// a cut before the status of the link does.
		isDown := len(since) == clock.Pending() && slices.ContainsFunc(
			clock.Deadlines(),
			func(t time.Time) bool { return t.Before(clock.Now().Add(time.Minute)) },
		)
		looks := false
		for key := range since {
			if !wasCut(ctx, g, key) && !isDown {
				continue
			}
			// Any change of the link makes its keeper look again.
			handle := "cut_" + strings.ReplaceAll(uuid.New().String(), "-", "_")
			g.Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
				return b.Link.NewWriter(tx).Apply(ctx, key, link.NewSetAction(
					link.SetPayload{Path: []string{"handle"}, Value: handle},
				))
			})).To(Succeed())
			looks = true
		}
		return looks
	}
	// settleKeepers waits until n keepers wait for their next look.
	settleKeepers := func(n int) {
		GinkgoHelper()
		settled := func(g Gomega) { g.Expect(clock.Pending()).To(Equal(n)) }
		Eventually(func(g Gomega) {
			settled(g)
			if lookAgain(g) {
				g.Consistently(clock.Pending).Should(Equal(n))
			}
		}).WithTimeout(10 * time.Second).WithPolling(time.Millisecond).Should(Succeed())
	}
	// awaitDownload waits until reached is closed, which says that a download started.
	awaitDownload := func(reached <-chan struct{}) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			if clock.Pending() > 0 {
				lookAgain(g)
			}
			g.Expect(reached).To(BeClosed())
		}).WithTimeout(10 * time.Second).WithPolling(10 * time.Millisecond).
			Should(Succeed())
	}
	// settle waits until the keeper of the link waits for its next look.
	settle := func() {
		GinkgoHelper()
		settleKeepers(1)
	}
	// settleBoth waits until the keepers of two links wait for their next look.
	settleBoth := func() {
		GinkgoHelper()
		settleKeepers(2)
	}
	// pass lets the clock run for d, one look after the other.
	pass := func(d time.Duration) {
		GinkgoHelper()
		for end := clock.Now().Add(d); clock.Now().Before(end); {
			settle()
			now := clock.Now()
			clock.Advance(min(end.Sub(now), clock.Deadlines()[0].Sub(now)))
		}
		settle()
	}
	findStatus := func(
		ctx context.Context,
		key link.Key,
	) (s status.Status[backup.StatusDetails], err error) {
		err = b.Status.NewRetrieve[backup.StatusDetails]().
			Where(status.MatchKeys[backup.StatusDetails](
				"link_backup:"+key.String(),
			)).
			Entry(&s).
			Exec(ctx, b.db)
		return s, err
	}
	statusOf := func(ctx context.Context) status.Status[backup.StatusDetails] {
		GinkgoHelper()
		return MustSucceed(findStatus(ctx, key))
	}
	list := func() []backup.Backup {
		GinkgoHelper()
		return MustSucceed(b.LinkBackup.List())
	}
	times := func() []time.Time {
		GinkgoHelper()
		kept := list()
		out := make([]time.Time, len(kept))
		for i, k := range kept {
			out[i] = k.Time.Time().UTC()
		}
		return out
	}
	haveStatus := func(
		variant status.Variant,
		message, description string,
		last *telem.TimeStamp,
	) OmegaMatcher {
		GinkgoHelper()
		return MatchFields(IgnoreExtras, Fields{
			"Name":        Equal("Core A"),
			"Variant":     Equal(variant),
			"Message":     Equal(message),
			"Description": ContainSubstring(description),
			"Details":     Equal(backup.StatusDetails{Link: key, Last: last}),
		})
	}

	It("Should make the first backup at once", func(ctx SpecContext) {
		begin(ctx, true)
		settle()
		kept := list()
		Expect(kept).To(HaveExactElements(MatchFields(IgnoreExtras, Fields{
			"Key":     Equal(at(a.cluster, start)),
			"Name":    Equal("Core A"),
			"Version": Equal(release),
			"Size":    BeNumerically(">", 0),
		})))
		archive := DeferClose(MustSucceed(b.LinkBackup.Open(kept[0].Key)))
		Expect(storage.CheckBackup(archive)).To(Equal(release))
		Expect(statusOf(ctx)).To(haveStatus(
			status.VariantSuccess, "Backed up Core A", "", &kept[0].Time,
		))
		Expect(a.open.Load()).To(BeZero())
	})

	It("Should show no warning for a link that is down for a moment",
		func(ctx SpecContext) {
			// The link logs in too, so Core A refuses only once the link is up.
			awaitLink(ctx, true)
			a.refused.Store(true)
			begin(ctx, true)
			settle()
			Expect(findStatus(ctx, key)).Error().To(MatchError(query.ErrNotFound))
			a.refused.Store(false)
			clock.Advance(time.Second)
			settle()
			first := start.Add(time.Second)
			Expect(times()).To(HaveExactElements(first))
			backedUp := haveStatus(
				status.VariantSuccess, "Backed up Core A", "", &list()[0].Time,
			)
			Expect(statusOf(ctx)).To(backedUp)

			By("Losing the link for a moment when the next backup is due")
			pass(interval - time.Minute)
			a.refused.Store(true)
			clock.Advance(time.Minute)
			settle()
			Expect(statusOf(ctx)).To(backedUp)
			a.refused.Store(false)
			clock.Advance(time.Second)
			settle()
			Expect(times()).To(HaveExactElements(
				first, first.Add(interval+time.Second),
			))
		},
	)

	It("Should make the next backup after the interval", func(ctx SpecContext) {
		begin(ctx, true)
		settle()
		pass(interval - time.Minute)
		Expect(times()).To(HaveExactElements(start))
		pass(time.Minute)
		Expect(times()).To(HaveExactElements(start, start.Add(interval)))
		Expect(a.asked.Load()).To(BeEquivalentTo(2))
	})

	It("Should go on from the stored backups after a new start",
		func(ctx SpecContext) {
			stop := begin(ctx, true)
			settle()
			pass(10 * time.Minute)
			stop()
			clock.Advance(10 * time.Minute)
			begin(ctx, true)
			settle()
			Expect(times()).To(HaveExactElements(start))
			Expect(statusOf(ctx)).To(haveStatus(
				status.VariantSuccess, "Backed up Core A", "", &list()[0].Time,
			))
			pass(interval - 20*time.Minute)
			Expect(times()).To(HaveExactElements(start, start.Add(interval)))
		},
	)

	It("Should keep only the newest backups", func(ctx SpecContext) {
		backups.Keep = 2
		begin(ctx, true)
		settle()
		pass(3 * interval)
		Expect(times()).To(HaveExactElements(
			start.Add(2*interval), start.Add(3*interval),
		))
	})

	It("Should replace a deleted backup at its next look", func(ctx SpecContext) {
		begin(ctx, true)
		settle()
		Expect(b.LinkBackup.Delete(at(a.cluster, start))).To(Succeed())
		pass(time.Minute)
		Expect(times()).To(HaveExactElements(start.Add(time.Minute)))
	})

	Describe("A clock that was set back", func() {
		// future writes n backups from after start.
		future := func(n int) []time.Time {
			GinkgoHelper()
			made := make([]time.Time, n)
			for i := range made {
				made[i] = start.Add(time.Duration(30+i) * interval)
				b.writeFile(
					a.cluster,
					fmt.Sprintf("%010d_0.63.0_Core A.tar", made[i].Unix()),
					newArchive(),
				)
			}
			return made
		}

		It("Should make the next backup at once and show it", func(ctx SpecContext) {
			made := future(3)
			begin(ctx, true)
			settle()
			Expect(times()).To(HaveExactElements(start, made[1], made[2]))
			backedUp := haveStatus(
				status.VariantSuccess, "Backed up Core A", "", &list()[0].Time,
			)
			Expect(statusOf(ctx)).To(backedUp)
			pass(time.Minute)
			Expect(statusOf(ctx)).To(backedUp)
		})

		It("Should delete the backups from the future first", func(ctx SpecContext) {
			future(3)
			begin(ctx, true)
			settle()
			pass(2 * interval)
			Expect(times()).To(HaveExactElements(
				start, start.Add(interval), start.Add(2*interval),
			))
		})

		It("Should go on after a new start before the interval ends",
			func(ctx SpecContext) {
				made := future(1)
				stop := begin(ctx, true)
				settle()
				pass(interval / 2)
				stop()
				begin(ctx, true)
				settle()
				Expect(times()).To(HaveExactElements(start, made[0]))
				pass(interval / 2)
				Expect(times()).To(HaveExactElements(
					start, start.Add(interval), made[0],
				))
			},
		)
	})

	It("Should delete what an earlier download left", func(ctx SpecContext) {
		b.writeFile(a.cluster, "download.partial", []byte("half"))
		begin(ctx, true)
		settle()
		Expect(b.files(a.cluster)).To(HaveExactElements(HaveSuffix("_Core A.tar")))
	})

	It("Should pass over a stray file when it deletes what a download left",
		func(ctx SpecContext) {
			// Only a real disk refuses to look for a file inside a file.
			b.storage = DeferClose(storagetestutil.OpenLayer(
				GinkgoT().Context(),
				storage.LayerConfig{
					KVFS: vfs.NewMem(), TSFS: fstestutil.FileSystems["osFS"](),
				},
			))
			folder := MustSucceed(b.storage.Folder("linked-backups"))
			Expect(xfs.WriteFile(folder, ".DS_Store", []byte("stray"))).To(Succeed())
			b.writeFile(a.cluster, "download.partial", []byte("half"))
			run()
			Eventually(b.files).WithArguments(a.cluster).Should(BeEmpty())
		},
	)

	Describe("A change of the link", func() {
		It("Should make the first backup once the link says so",
			func(ctx SpecContext) {
				awaitLink(ctx, true)
				run()
				Consistently(clock.Pending).Should(BeZero())
				keep(ctx, key, backups)
				settle()
				Expect(times()).To(HaveExactElements(start))
			},
		)

		It("Should delete those over a smaller number to keep at once",
			func(ctx SpecContext) {
				begin(ctx, true)
				settle()
				pass(2 * interval)
				Expect(times()).To(HaveLen(3))
				backups.Keep = 1
				keep(ctx, key, backups)
				Eventually(times).Should(HaveExactElements(start.Add(2 * interval)))
			},
		)

		It("Should follow a shorter interval at once", func(ctx SpecContext) {
			backups.Interval = telem.Day
			begin(ctx, true)
			settle()
			pass(2 * interval)
			Expect(times()).To(HaveExactElements(start))
			backups.Interval = telem.Hour
			keep(ctx, key, backups)
			Eventually(func() []time.Time {
				settle()
				return times()
			}).WithTimeout(10 * time.Second).Should(
				HaveExactElements(start, start.Add(2*interval)),
			)
		})

		DescribeTable("Should stop, and keep the files, when",
			func(ctx SpecContext, end func(context.Context)) {
				begin(ctx, true)
				settle()
				end(ctx)
				Eventually(clock.Pending).Should(BeZero())
				Eventually(func(ctx context.Context) error {
					_, err := findStatus(ctx, key)
					return err
				}).WithContext(ctx).Should(MatchError(query.ErrNotFound))
				Expect(times()).To(HaveExactElements(start))
			},
			Entry("the link says so", func(ctx context.Context) {
				keep(ctx, key, nil)
			}),
			Entry("the link is deleted", func(ctx context.Context) {
				GinkgoHelper()
				Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
					return b.Link.NewWriter(tx).Delete(ctx, key)
				})).To(Succeed())
			}),
		)

		It("Should delete the status that an earlier run left",
			func(ctx SpecContext) {
				stop := begin(ctx, true)
				settle()
				stop()
				keep(ctx, key, nil)
				Expect(statusOf(ctx).Name).To(Equal("Core A"))
				run()
				Eventually(func(ctx context.Context) error {
					_, err := findStatus(ctx, key)
					return err
				}).WithContext(ctx).Should(MatchError(query.ErrNotFound))
			},
		)

		Describe("in a download", func() {
			var (
				reached chan struct{}
				ended   chan error
				goOn    func()
			)
			BeforeEach(func(ctx SpecContext) {
				reached, ended = make(chan struct{}), make(chan error, 1)
				held := make(chan struct{})
				goOn = sync.OnceFunc(func() { close(held) })
				DeferCleanup(goOn)
				a.set(func(w http.ResponseWriter, r *http.Request) {
					defer GinkgoRecover()
					archive := newArchive()
					MustSucceed(w.Write(archive[:700]))
					Expect(http.NewResponseController(w).Flush()).To(Succeed())
					close(reached)
					select {
					case <-held:
						MustSucceed(w.Write(archive[700:]))
						ended <- nil
					case <-r.Context().Done():
						ended <- r.Context().Err()
					}
				})
				begin(ctx, true)
				awaitDownload(reached)
			})

			It("Should go on with the download for a new name and number",
				func(ctx SpecContext) {
					Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
						return b.Link.NewWriter(tx).Apply(ctx, key, link.NewSetAction(
							link.SetPayload{Path: []string{"name"}, Value: "Engine"},
						))
					})).To(Succeed())
					backups.Keep = 1
					keep(ctx, key, backups)
					Consistently(ended).ShouldNot(Receive())
					goOn()
					Eventually(ended).Should(Receive(BeNil()))
					Eventually(times).Should(HaveExactElements(start))
				},
			)

			It("Should keep as many as a larger number from during the download says",
				func(ctx SpecContext) {
					kept := make([]time.Time, 0, 4)
					for i := range 3 {
						old := start.Add(time.Duration(i-3) * interval)
						b.writeFile(
							a.cluster,
							fmt.Sprintf("%010d_0.63.0_Core A.tar", old.Unix()),
							newArchive(),
						)
						kept = append(kept, old)
					}
					backups.Keep = 10
					keep(ctx, key, backups)
					goOn()
					settle()
					Expect(times()).To(HaveExactElements(append(kept, start)))
				},
			)

			It("Should end the download when the link keeps no backups",
				func(ctx SpecContext) {
					keep(ctx, key, nil)
					Eventually(ended).Should(Receive(MatchError(context.Canceled)))
					Eventually(b.files).WithArguments(a.cluster).Should(BeEmpty())
				},
			)
		})
	})

	Describe("Which Core a backup is of", func() {
		// linkTwice stores one more link to Core A, and returns both by their keys.
		linkTwice := func(ctx context.Context) (first, second link.Key) {
			GinkgoHelper()
			awaitLink(ctx, true)
			second = b.link(ctx, "Core A again", a.route())
			Eventually(b.linkStatus).WithArguments(ctx, second).
				WithTimeout(10 * time.Second).
				Should(HaveField("Details.State", link.StateConnected))
			since[second] = MustSucceed(b.linkStatus(ctx, second)).Time
			if second.Compare(key) < 0 {
				return second, key
			}
			return key, second
		}

		It("Should start anew when the link leads to another Core",
			func(ctx SpecContext) {
				backups.Keep = 1
				begin(ctx, true)
				settle()
				other := uuid.New()
				a.says.Store(&other)
				// Only the login can tell while the link stays up. A link that drops
				// tells earlier, and the backup then comes before the interval ends.
				pass(interval)
				Expect(list()).To(ConsistOf(
					HaveField("Key", at(a.cluster, start)),
					HaveField("Key.Core", other),
				))
			},
		)

		It("Should delete the oldest backup, also when a newer one is of another link",
			func(ctx SpecContext) {
				first, second := linkTwice(ctx)
				keep(ctx, first, &link.Backups{Interval: 4 * telem.Hour, Keep: 2})
				run()
				settle()
				Expect(times()).To(HaveExactElements(start))
				// From here on, only the second link makes backups.
				keep(ctx, second, &link.Backups{Interval: telem.Hour, Keep: 2})
				settleBoth()
				for end := start.Add(2*interval + time.Minute); clock.Now().Before(end); {
					clock.Advance(time.Minute)
					settleBoth()
				}
				Expect(times()).To(HaveExactElements(
					start.Add(interval), start.Add(2*interval),
				))
			},
		)

		DescribeTable("Should delete none that a link that names no Core can ask for",
			func(ctx SpecContext, isLower bool, ofLost uint32, says string) {
				lost, other := linkTwice(ctx)
				if !isLower {
					lost, other = other, lost
				}
				delete(since, lost)
				Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
					return b.Link.NewWriter(tx).Apply(ctx, lost, link.NewSetAction(
						link.SetPayload{Path: []string{"route"}, Value: link.Route{
							Variant: link.DialRoute{
								Address:   MustSucceed(xnet.Parse("127.0.0.1:1")),
								Transport: a.route().Transport,
							},
						}},
					))
				})).To(Succeed())
				Eventually(b.linkStatus).WithArguments(ctx, lost).
					Should(HaveField("Details.Cluster", BeNil()))
				old := start.Add(-interval)
				b.writeFile(
					a.cluster,
					fmt.Sprintf("%010d_0.63.0_Core A.tar", old.Unix()),
					newArchive(),
				)
				keep(ctx, lost, &link.Backups{Interval: telem.Hour, Keep: ofLost})
				keep(ctx, other, &link.Backups{Interval: telem.Hour, Keep: 1})
				run()
				settleBoth()
				Expect(times()).To(HaveExactElements(old, start))
				Expect(findStatus(ctx, other)).To(SatisfyAll(
					HaveField("Variant", status.VariantSuccess),
					HaveField("Description", HavePrefix(says)),
				))
			},
			Entry(
				"with a lower key, whatever it asks for", true, uint32(1),
				"This Core deletes no old backup until the link Core A",
			),
			Entry(
				"with a lower key and a larger number", true, uint32(2),
				"This Core deletes no old backup until the link Core A",
			),
			Entry(
				"with a higher key and a larger number", false, uint32(2),
				"This Core keeps the newest 2 backups, as many as the link Core A",
			),
		)

		It(
			"Should show nothing new while another link downloads",
			func(ctx SpecContext) {
				first, second := linkTwice(ctx)
				reached, held := make(chan struct{}, 2), make(chan struct{})
				goOn := sync.OnceFunc(func() { close(held) })
				DeferCleanup(goOn)
				a.set(func(w http.ResponseWriter, _ *http.Request) {
					defer GinkgoRecover()
					reached <- struct{}{}
					<-held
					MustSucceed(w.Write(newArchive()))
				})
				old := start.Add(-interval)
				b.writeFile(
					a.cluster,
					fmt.Sprintf("%010d_0.63.0_Core A.tar", old.Unix()),
					newArchive(),
				)
				keep(ctx, first, backups)
				run()
				Eventually(reached).Should(Receive())
				keep(ctx, second, backups)
				settle()
				Expect(
					findStatus(ctx, second),
				).Error().
					To(MatchError(query.ErrNotFound))
				Expect(a.asked.Load()).To(BeEquivalentTo(1))
				pass(10 * time.Minute)
				Expect(clock.Deadlines()).To(HaveExactElements(
					clock.Now().Add(time.Minute),
				))
				goOn()
				Eventually(times).Should(HaveExactElements(old, start))
				settleBoth()
				clock.Advance(time.Minute)
				Eventually(findStatus).WithArguments(ctx, second).
					Should(HaveField("Variant", status.VariantSuccess))
			},
		)

		DescribeTable("Should keep the largest number of two links to one Core",
			func(ctx SpecContext, ofFirst, ofSecond uint32) {
				first, second := linkTwice(ctx)
				hour := telem.Hour
				keep(ctx, first, &link.Backups{Interval: hour, Keep: ofFirst})
				keep(ctx, second, &link.Backups{Interval: hour, Keep: ofSecond})
				run()
				for range 3 {
					settleBoth()
					for end := clock.Now().Add(interval); clock.Now().Before(end); {
						clock.Advance(time.Minute)
						settleBoth()
					}
				}
				// A link that found the other one in a download looks again soon.
				clock.Advance(time.Minute)
				settleBoth()
				Expect(a.asked.Load()).To(BeEquivalentTo(4))
				Expect(times()).To(HaveExactElements(
					start.Add(2*interval), start.Add(3*interval),
				))
				most, fewer := first, second
				if ofSecond > ofFirst {
					most, fewer = second, first
				}
				var l link.Link
				Expect(b.Link.NewRetrieve().
					Where(link.MatchKeys(most)).
					Entry(&l).
					Exec(ctx, b.db)).To(Succeed())
				Expect(findStatus(ctx, most)).To(HaveField("Description", ""))
				Expect(findStatus(ctx, fewer)).To(SatisfyAll(
					HaveField("Variant", status.VariantSuccess),
					HaveField("Description", "This Core keeps the newest 2 backups, "+
						"as many as the link "+l.Name+" asks for."),
				))
			},
			Entry("when the one with the lower key has it", uint32(2), uint32(1)),
			Entry("when the one with the higher key has it", uint32(1), uint32(2)),
		)
	})

	Describe("A backup that fails", func() {
		DescribeTable("Should try again soon, then each minute, while it cannot log in",
			func(
				ctx SpecContext, fail func(context.Context), connected bool, reason string,
			) {
				stop := begin(ctx, true)
				settle()
				stop()
				fail(ctx)
				last := list()[0].Time
				backedUp := haveStatus(
					status.VariantSuccess, "Backed up Core A", "", &last,
				)
				clock.Advance(interval)
				begin(ctx, connected)
				look := func(shown OmegaMatcher, seconds int) {
					GinkgoHelper()
					next := time.Duration(seconds) * time.Second
					settle()
					Expect(statusOf(ctx)).To(shown)
					Expect(clock.Deadlines()).To(HaveExactElements(
						clock.Now().Add(next),
					))
					clock.Advance(next)
				}
				for _, seconds := range []int{1, 2, 4} {
					look(backedUp, seconds)
				}
				for _, seconds := range []int{8, 16, 32, 60, 60} {
					look(haveStatus(
						status.VariantWarning, "Not backed up", reason, &last,
					), seconds)
				}
				Expect(times()).To(HaveExactElements(start))
			},
			Entry("because the link is down",
				func(context.Context) { a.cut() }, false,
				"the link is down"),
			Entry(
				"because the other Core refuses its key over a link that is up",
				func(context.Context) { a.refused.Store(true) },
				true,
				"The link to Core A does not work: Core A refused the key of this Core",
			),
			Entry(
				"because the other Core runs another release",
				func(ctx context.Context) {
					a.release.Store(new("0.64.0"))
					a.cut()
					Eventually(b.linkStatus).WithArguments(ctx, key).
						WithTimeout(10 * time.Second).
						Should(HaveField("Description", ContainSubstring("0.64.0")))
				},
				false,
				"The link to Core A does not work: Core A runs 0.64.0 and this Core runs",
			),
		)

		DescribeTable("Should keep nothing, wait longer each time, and recover",
			func(
				ctx SpecContext,
				fail func(),
				variant status.Variant,
				message, description string,
			) {
				fail()
				begin(ctx, true)
				for _, wait := range []time.Duration{
					time.Minute, 2 * time.Minute, 4 * time.Minute,
				} {
					settle()
					Expect(b.files(a.cluster)).To(BeEmpty())
					Expect(statusOf(ctx)).To(
						haveStatus(variant, message, description, nil),
					)
					Expect(clock.Deadlines()).To(HaveExactElements(
						clock.Now().Add(wait),
					))
					Expect(a.open.Load()).To(BeZero())
					clock.Advance(wait)
				}
				settle()
				b.disk.free.Store(uint64(telem.Terabyte))
				a.sendArchive()
				pass(8 * time.Minute)
				Expect(list()).To(HaveLen(1))
				Expect(statusOf(ctx)).To(haveStatus(
					status.VariantSuccess, "Backed up Core A", "", &list()[0].Time,
				))
			},
			Entry("when the download stops", func() {
				a.set(func(w http.ResponseWriter, _ *http.Request) {
					defer GinkgoRecover()
					archive := newArchive()
					// The server cuts an answer that is shorter than this.
					w.Header().Set("Content-Length", strconv.Itoa(len(archive)))
					MustSucceed(w.Write(archive[:700]))
				})
			}, status.VariantWarning, "Not backed up",
				"The download from Core A was cut short."),
			Entry("when the link ends before the download starts", func() {
				a.set(func(w http.ResponseWriter, _ *http.Request) {
					defer GinkgoRecover()
					c, _ := MustSucceed2(http.NewResponseController(w).Hijack())
					Expect(c.Close()).To(Succeed())
				})
			}, status.VariantWarning, "Not backed up",
				"The download from Core A was cut short."),
			Entry("when the archive is not whole", func() {
				a.set(func(w http.ResponseWriter, _ *http.Request) {
					defer GinkgoRecover()
					MustSucceed(w.Write(newArchive()[:1024]))
				})
			}, status.VariantError, "Failed to back up Core A",
				"Core A sent a backup that is not whole."),
			Entry("when this Core has no room", func() {
				b.disk.free.Store(uint64(2 * reserve))
				a.set(func(w http.ResponseWriter, _ *http.Request) {
					defer GinkgoRecover()
					MustSucceed(w.Write(newArchive()))
				})
			}, status.VariantError, "Failed to back up Core A",
				"This Core has no room: a backup needs 2064 MB of free space, and the "+
					"disk of the Core has 2000 MB. Free space on this Core, or delete "+
					"old backups."),
			Entry("when the other Core has no room", func() {
				a.refuseWith(errors.Wrap(storage.ErrDiskFull, "a backup needs 9 MB"))
			}, status.VariantError, "Failed to back up Core A",
				"Core A did not send a backup: a backup needs 9 MB"),
			Entry("when the user of the link has no right", func() {
				a.refuseWith(access.ErrDenied)
			}, status.VariantError, "Not allowed to back up Core A",
				"The user Backup of Core B of Core A may not create backups. Ask an "+
					"admin of Core A to give this user a role with `create` on backups."),
		)

		It("Should start its waits over after the link was down",
			func(ctx SpecContext) {
				a.refuseWith(errors.Wrap(storage.ErrDiskFull, "a backup needs 9 MB"))
				begin(ctx, true)
				settle()
				clock.Advance(time.Minute)
				settle()
				Expect(clock.Deadlines()).To(HaveExactElements(
					clock.Now().Add(2 * time.Minute),
				))
				a.refused.Store(true)
				clock.Advance(2 * time.Minute)
				settle()
				a.refused.Store(false)
				clock.Advance(time.Second)
				settle()
				Expect(clock.Deadlines()).To(HaveExactElements(
					clock.Now().Add(time.Minute),
				))
			},
		)

		It("Should ask for no backup that has no room", func(ctx SpecContext) {
			begin(ctx, true)
			settle()
			// One backup more leaves over one reserve, so this Core would still save.
			b.disk.free.Store(uint64(2*reserve+list()[0].Size) - 1)
			pass(interval)
			Expect(a.asked.Load()).To(BeEquivalentTo(1))
			Expect(times()).To(HaveExactElements(start))
			Expect(statusOf(ctx)).To(haveStatus(
				status.VariantError, "Failed to back up Core A",
				"This Core has no room: a backup needs", &list()[0].Time,
			))
		})

		It("Should say how much of a backup it had when the room ended",
			func(ctx SpecContext) {
				a.set(func(w http.ResponseWriter, _ *http.Request) {
					defer GinkgoRecover()
					const size = 100
					archive := tar.NewWriter(w)
					Expect(archive.WriteHeader(&tar.Header{
						Name: "kv/000001.sst", Mode: 0o600,
						Size: int64(size * telem.Megabyte),
					})).To(Succeed())
					for i := range size {
						if i == size/2 {
							// By now, the first check of the room is over.
							b.disk.free.Store(uint64(2 * reserve))
						}
						if _, err := archive.Write(
							make([]byte, telem.Megabyte),
						); err != nil {
							return
						}
					}
				})
				begin(ctx, true)
				Eventually(clock.Pending).WithTimeout(time.Minute).Should(Equal(1))
				settle()
				Expect(statusOf(ctx)).To(haveStatus(
					status.VariantError, "Failed to back up Core A",
					"This Core has no room: after 64 MB of the backup: a backup needs "+
						"2064 MB of free space, and the disk of the Core has 2000 MB.",
					nil,
				))
				Expect(b.files(a.cluster)).To(BeEmpty())
			},
		)

		It("Should recover when it cannot read the backups that it holds",
			func(ctx SpecContext) {
				begin(ctx, true)
				settle()
				b.fs.SetOptions(fstestutil.WithFailList(a.cluster.String()))
				pass(time.Minute)
				Expect(statusOf(ctx)).To(haveStatus(
					status.VariantError, "Failed to back up Core A",
					"This Core cannot keep the backup: faulty file system", nil,
				))
				b.fs.SetOptions()
				pass(2 * time.Minute)
				Expect(times()).To(HaveExactElements(start))
				Expect(statusOf(ctx)).To(haveStatus(
					status.VariantSuccess, "Backed up Core A", "", &list()[0].Time,
				))
			},
		)

		It("Should say that it cannot delete an old backup until it can",
			func(ctx SpecContext) {
				backups.Keep = 1
				begin(ctx, true)
				settle()
				b.fs.SetOptions(fstestutil.WithFailWhere(
					fstestutil.FaultOpRemove,
					func(name string) bool {
						return strings.HasPrefix(name, a.cluster.String())
					},
				))
				pass(interval + 5*time.Minute)
				Expect(times()).To(HaveExactElements(start, start.Add(interval)))
				Expect(statusOf(ctx)).To(haveStatus(
					status.VariantError, "Failed to delete an old backup of Core A",
					"This Core has a new backup", &list()[1].Time,
				))
				b.fs.SetOptions()
				pass(time.Minute)
				Expect(times()).To(HaveExactElements(start.Add(interval)))
				Expect(statusOf(ctx).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should keep its waits when another link changes", func(ctx SpecContext) {
			a.refuseWith(access.ErrDenied)
			begin(ctx, true)
			pass(3 * time.Minute)
			next := clock.Now().Add(4 * time.Minute)
			Expect(clock.Deadlines()).To(HaveExactElements(next))
			asked := a.asked.Load()
			b.link(ctx, "Core A again", a.route())
			Consistently(clock.Deadlines).Should(HaveExactElements(next))
			Expect(a.asked.Load()).To(Equal(asked))
		})

		It("Should wait one hour at most", func(ctx SpecContext) {
			a.refuseWith(access.ErrDenied)
			begin(ctx, true)
			pass(3 * time.Hour)
			Expect(clock.Deadlines()[0]).
				To(BeTemporally("<=", clock.Now().Add(time.Hour)))
			Expect(a.asked.Load()).To(BeNumerically("<", 12))
		})

		It("Should stop in the middle of a download", func(ctx SpecContext) {
			reached := make(chan struct{})
			a.set(func(w http.ResponseWriter, r *http.Request) {
				defer GinkgoRecover()
				MustSucceed(w.Write(newArchive()[:700]))
				Expect(http.NewResponseController(w).Flush()).To(Succeed())
				close(reached)
				<-r.Context().Done()
			})
			stop := begin(ctx, true)
			awaitDownload(reached)
			stop()
			Expect(b.files(a.cluster)).To(BeEmpty())
			Expect(a.open.Load()).To(BeZero())
			Expect(findStatus(ctx, key)).Error().To(MatchError(query.ErrNotFound))
		})
	})
})

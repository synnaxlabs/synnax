// Copyright 2026 Synnax Labs, Inc.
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
	"strconv"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/backup"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Task", func() {
	const interval = time.Hour
	var (
		// start is on a second, as the time of each backup is.
		start  = time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
		a      *coreA
		b      openCore
		key    link.Key
		clock  *timetestutil.Clock
		cfg    backup.TaskConfig
		stored task.Task
	)
	BeforeEach(func(ctx SpecContext) {
		a, b = openCoreA(ctx), open(ctx, "Core B")
		key = b.dial(ctx, a)
		clock = timetestutil.NewClock(start)
		cfg = backup.TaskConfig{
			Link: key, Interval: telem.TimeSpan(interval), Keep: 3,
		}
		stored = task.Task{}
	})

	newTask := func(ctx context.Context) driver.Task {
		GinkgoHelper()
		if stored.Key == uuid.Nil() {
			stored = task.Task{
				Name:   "Backups of Core A",
				Type:   "link_backup",
				Config: MustSucceed(msgpack.NewEncodedJSON(cfg)),
			}
			Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
				return b.Task.NewWriter(tx).Create(ctx, &stored)
			})).To(Succeed())
		}
		factory := MustSucceed(backup.NewFactory(backup.FactoryConfig{
			DB:      b.db,
			Status:  b.Status,
			Channel: b.Channel,
			Link:    b.Link,
			Backup:  b.LinkBackup,
			Clock:   clock,
		}))
		return MustSucceed(factory.ConfigureTask(ctx, stored, driver.NoCommand))
	}
	awaitLink := func(ctx context.Context, connected bool) {
		GinkgoHelper()
		state := link.StateDisconnected
		if connected {
			state = link.StateConnected
		}
		Eventually(b.linkStatus).WithArguments(ctx, key).
			Should(HaveField("Details.State", state))
	}
	// begin starts the task once the link is as connected says, and returns what stops
	// the task.
	begin := func(ctx context.Context, connected bool) (stop func()) {
		GinkgoHelper()
		awaitLink(ctx, connected)
		t := newTask(ctx)
		stopRun := StartRun(t.Run)
		Expect(t.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
		return func() {
			GinkgoHelper()
			Expect(t.Stop(ctx)).To(Succeed())
			stopRun()
		}
	}
	// settle waits until the task waits for its next look.
	settle := func() {
		GinkgoHelper()
		Eventually(clock.Pending).WithPolling(time.Millisecond).Should(Equal(1))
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
	statusOf := func(ctx context.Context) task.Status {
		GinkgoHelper()
		var s task.Status
		Expect(b.Status.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](stored.ResourceID())).
			Entry(&s).
			Exec(ctx, b.db)).To(Succeed())
		return s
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
			"Variant":     Equal(variant),
			"Message":     Equal(message),
			"Description": ContainSubstring(description),
			"Details": MatchFields(IgnoreExtras, Fields{
				"Running": BeTrue(),
				"Data": WithTransform(
					func(data msgpack.EncodedJSON) (s backup.StatusData, err error) {
						err = data.Unmarshal(&s)
						return s, err
					},
					Equal(backup.StatusData{Last: last}),
				),
			}),
		})
	}

	DescribeTable("Should store the task on the rack of the Core itself",
		func(ctx SpecContext, given func() *rack.Key) {
			var own rack.Rack
			Expect(b.Rack.NewRetrieve().
				Where(rack.MatchNames(
					fmt.Sprintf("Node %d", b.Rack.EmbeddedKey.Node()),
				)).
				Entry(&own).
				Exec(ctx, b.db)).To(Succeed())
			Expect(own.Key).ToNot(Equal(b.Rack.EmbeddedKey))
			t := task.Task{
				Name:   "Backups of Core A",
				Type:   "link_backup",
				Rack:   given(),
				Config: MustSucceed(msgpack.NewEncodedJSON(cfg)),
			}
			Expect(b.db.WithTx(ctx, func(tx gorp.Tx) error {
				return b.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			Expect(b.Task.NewRetrieve().
				Where(task.MatchKeys(t.Key)).
				Entry(&stored).
				Exec(ctx, b.db)).To(Succeed())
			Expect(stored.Rack).To(HaveValue(Equal(own.Key)))
		},
		Entry("when a client names the rack of the Driver", func() *rack.Key {
			return new(b.Rack.EmbeddedKey)
		}),
		Entry("when a client names no rack", func() *rack.Key { return nil }),
	)

	It("Should make the first backup at once", func(ctx SpecContext) {
		begin(ctx, true)
		settle()
		kept := list()
		Expect(kept).To(HaveExactElements(MatchFields(IgnoreExtras, Fields{
			"Key":     Equal(at(key, start)),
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
			Expect(statusOf(ctx)).To(HaveField("Message", "Started task"))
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
		cfg.Keep = 2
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
		Expect(b.LinkBackup.Delete(at(key, start))).To(Succeed())
		pass(time.Minute)
		Expect(times()).To(HaveExactElements(start.Add(time.Minute)))
	})

	It("Should wait one interval at most after a clock was set back",
		func(ctx SpecContext) {
			future := start.Add(30 * interval)
			b.writeFile(
				key,
				fmt.Sprintf("%010d_0.63.0_Core A.tar", future.Unix()),
				newArchive(),
			)
			cfg.Keep = 1
			begin(ctx, true)
			settle()
			Expect(times()).To(HaveExactElements(future))
			pass(interval)
			Expect(times()).To(HaveExactElements(start.Add(interval)))
		},
	)

	It("Should delete what an earlier download left", func(ctx SpecContext) {
		b.writeFile(key, "1700000000.partial", []byte("half"))
		begin(ctx, true)
		settle()
		Expect(b.files(key)).To(HaveExactElements(HaveSuffix("_Core A.tar")))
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
					look(HaveField("Message", "Started task"), seconds)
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
					Expect(b.files(key)).To(BeEmpty())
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
				Expect(statusOf(ctx)).To(haveStatus(
					status.VariantError, "Failed to back up Core A",
					"This Core has no room: after 64 MB of the backup: a backup needs "+
						"2064 MB of free space, and the disk of the Core has 2000 MB.",
					nil,
				))
				Expect(b.files(key)).To(BeEmpty())
			},
		)

		It("Should recover when it cannot read the backups that it holds",
			func(ctx SpecContext) {
				begin(ctx, true)
				settle()
				b.fs.SetOptions(fstestutil.WithFailList(key.String()))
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

		It("Should name no Core when it cannot read the link", func(ctx SpecContext) {
			newTask(ctx)
			cfg.Link = uuid.New()
			stored.Config = MustSucceed(msgpack.NewEncodedJSON(cfg))
			begin(ctx, true)
			settle()
			Expect(statusOf(ctx)).To(haveStatus(
				status.VariantError,
				"Failed to back up the linked Core",
				"not found",
				nil,
			))
		})

		It("Should say that it cannot delete an old backup until it can",
			func(ctx SpecContext) {
				cfg.Keep = 1
				begin(ctx, true)
				settle()
				b.fs.SetOptions(fstestutil.WithFailWhere(
					fstestutil.FaultOpRemove,
					func(name string) bool {
						return strings.HasPrefix(name, key.String())
					},
				))
				pass(interval + 5*time.Minute)
				Expect(times()).To(HaveExactElements(start, start.Add(interval)))
				Expect(statusOf(ctx)).To(haveStatus(
					status.VariantError, "Failed to delete an old backup of Core A",
					"This Core made a new backup", &list()[1].Time,
				))
				b.fs.SetOptions()
				pass(interval - 5*time.Minute)
				Expect(times()).To(HaveExactElements(start.Add(2 * interval)))
				Expect(statusOf(ctx).Variant).To(Equal(status.VariantSuccess))
			},
		)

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
			Eventually(reached).Should(BeClosed())
			stop()
			Expect(b.files(key)).To(BeEmpty())
			Expect(a.open.Load()).To(BeZero())
			Expect(statusOf(ctx).Variant).To(Equal(status.VariantSuccess))
		})
	})
})

var _ = Describe("NewFactory", func() {
	var full backup.FactoryConfig
	BeforeEach(func(ctx SpecContext) {
		b := open(ctx, "Core B")
		full = backup.FactoryConfig{
			DB: b.db, Status: b.Status, Channel: b.Channel, Link: b.Link,
			Backup: b.LinkBackup,
		}
	})

	DescribeTable("Should refuse a config with no",
		func(unset func(*backup.FactoryConfig), msg string) {
			unset(&full)
			Expect(backup.NewFactory(full)).Error().To(MatchError(msg))
		},
		Entry("database", func(c *backup.FactoryConfig) { c.DB = nil },
			"db: must be non-nil"),
		Entry("status service", func(c *backup.FactoryConfig) { c.Status = nil },
			"status: must be non-nil"),
		Entry("channel service", func(c *backup.FactoryConfig) { c.Channel = nil },
			"channel: must be non-nil"),
		Entry("link service", func(c *backup.FactoryConfig) { c.Link = nil },
			"link: must be non-nil"),
		Entry("backup service", func(c *backup.FactoryConfig) { c.Backup = nil },
			"backup: must be non-nil"),
	)

	It("Should leave a task of another type to its factory", func(ctx SpecContext) {
		factory := MustSucceed(backup.NewFactory(full))
		Expect(factory.ConfigureTask(ctx, task.Task{Type: "other"}, "")).Error().
			To(MatchError(driver.ErrTaskNotHandled))
	})
})

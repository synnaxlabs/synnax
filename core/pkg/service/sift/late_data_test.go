// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift_test

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

// closeMarker marks the ctx that a spec gives to Close.
type closeMarker struct{}

// The Driver opens a live writer after an outage, then stores the samples of the outage
// behind it. These specs write samples at milliseconds after base, a time after the
// first start of the task.
var _ = Describe("Late data", func() {
	var (
		f        *sift.Factory
		server   *fake.Server
		dev      environment.Environment
		ch       channel.Channel
		t        task.Task
		dt       driver.Task
		base     telem.TimeStamp
		channels channel.Keys
	)

	start := func(ctx context.Context) {
		GinkgoHelper()
		t.Config = toJSON(map[string]any{
			"device":     dev.Key,
			"asset":      "stand",
			"channels":   channels,
			"auto_start": true,
		})
		Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
			To(Succeed())
		dt = MustSucceed(f.ConfigureTask(ctx, t, driver.NoCommand))
		started := dt
		DeferCleanup(func(ctx SpecContext) { Expect(started.Stop(ctx)).To(Succeed()) })
		StartRun(started.Run)
		Eventually(taskStatus).WithArguments(ctx, t).
			Should(HaveField("Message", "Started task"))
	}

	at := func(ms int) telem.TimeStamp {
		return base.Add(telem.TimeSpan(ms) * telem.Millisecond)
	}

	openWriter := func(
		ctx context.Context,
		ms int,
		mode framer.WriterMode,
		keys ...channel.Key,
	) *framer.Writer {
		GinkgoHelper()
		return MustSucceed(framerSvc.OpenWriter(
			context.WithoutCancel(ctx),
			framer.WriterConfig{
				Keys:             keys,
				Start:            at(ms),
				Mode:             mode,
				ControlSubject:   testSubject,
				EnableAutoCommit: new(true),
			},
		))
	}

	// put writes one sample of ch at each time. The value is the time.
	put := func(w *framer.Writer, times ...int) {
		GinkgoHelper()
		var (
			stamps = make([]telem.TimeStamp, len(times))
			values = make([]float64, len(times))
		)
		for i, ms := range times {
			stamps[i], values[i] = at(ms), float64(ms)
		}
		Expect(MustSucceed(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		)))).To(BeTrue())
	}

	// store stores samples of ch with a writer that does not stream them.
	store := func(ctx context.Context, times ...int) {
		GinkgoHelper()
		w := openWriter(
			ctx, times[0], framer.WriterModePersistOnly, ch.Key(),
		)
		put(w, times...)
		Expect(w.Close()).To(Succeed())
	}

	// remove deletes the samples of ch from one time to before another.
	remove := func(ctx context.Context, from, to int) {
		GinkgoHelper()
		Expect(framerSvc.DeleteTimeRange(
			ctx, channel.Keys{ch.Key()}, at(from).Range(at(to)),
		)).To(Succeed())
	}

	// segmentFiles returns each segment file, relative to the folder of Cesium.
	segmentFiles := func() []string {
		GinkgoHelper()
		var files []string
		for _, dir := range MustSucceed(tsFS.List("cesium")) {
			if !dir.IsDir() {
				continue
			}
			for _, info := range MustSucceed(
				tsFS.List(path.Join("cesium", dir.Name())),
			) {
				if strings.HasSuffix(info.Name(), ".seg") {
					files = append(files, path.Join(dir.Name(), info.Name()))
				}
			}
		}
		Expect(files).ToNot(BeEmpty())
		return files
	}

	values := func() []any {
		points := server.Points("stand", ch.Name)
		vs := make([]any, len(points))
		for i, p := range points {
			vs[i] = p.Value
		}
		return vs
	}

	// expectOnce asserts that Sift gets each value, and none of them twice. The server
	// keeps one value for each time, so only the count of requests shows a repeat.
	expectOnce := func(want ...any) {
		GinkgoHelper()
		Eventually(values).WithTimeout(5 * time.Second).Should(ConsistOf(want...))
		Consistently(server.Received).WithTimeout(200 * time.Millisecond).
			Should(Equal(len(want)))
		Expect(values()).To(ConsistOf(want...))
	}

	progressOf := func(ctx context.Context) (sift.ProgressStatus, error) {
		var s sift.ProgressStatus
		err := statusSvc.NewRetrieve[sift.StreamDetails]().
			Where(status.MatchKeys[sift.StreamDetails](sift.ProgressKey(t.Key))).
			Entry(&s).
			Exec(ctx, db)
		return s, err
	}

	fillsOf := func(ctx context.Context) ([]sift.Fill, error) {
		s, err := progressOf(ctx)
		return s.Details.Fills, err
	}

	// expectSent asserts that Sift confirms n samples, and no more, of the last start.
	expectSent := func(ctx context.Context, n int) {
		GinkgoHelper()
		description := func() (string, error) {
			s, err := progressOf(ctx)
			return s.Description, err
		}
		want := HavePrefix(fmt.Sprintf("Sent %d samples ", n))
		Eventually(description).Should(want)
		Consistently(description).WithTimeout(200 * time.Millisecond).Should(want)
	}

	// lateFill is the fill of the late samples at 5, 6, and 7 ms.
	lateFill := func() sift.Fill {
		return sift.Fill{Channel: ch.Key(), TimeRange: at(5).Range(at(7) + 1)}
	}

	BeforeEach(func(ctx SpecContext) {
		f = openFactory(factoryConfig())
		server = MustOpen(fake.Open(fake.Config{APIKey: fakeKey}))
		dev = createEnvironment(ctx, sift.Properties{
			URI:    server.Address(),
			APIKey: createAPIKey(ctx, fakeKey),
		})
		ch = createData(ctx)
		channels = channel.Keys{ch.Key()}
		t = newTask(ctx, sift.StreamTaskType, nil)
	})

	// startLive starts the task, then streams samples at 10 and 11 ms.
	startLive := func(ctx context.Context) *framer.Writer {
		GinkgoHelper()
		start(ctx)
		base = telem.Now()
		live := openWriter(
			ctx, 10, framer.WriterModePersistStream, ch.Key(),
		)
		DeferCleanup(func() { Expect(live.Close()).To(Succeed()) })
		put(live, 10, 11)
		Eventually(values).Should(ConsistOf(10.0, 11.0))
		return live
	}

	It("Should send the samples of an outage that a writer stores behind the live one",
		func(ctx SpecContext) {
			live := startLive(ctx)
			store(ctx, 5, 6)
			store(ctx, 7)
			put(live, 12)
			expectOnce(5.0, 6.0, 7.0, 10.0, 11.0, 12.0)
			Eventually(fillsOf).WithArguments(ctx).Should(BeEmpty())
			Expect(progressOf(ctx)).To(HaveField(
				"Details.Positions",
				HaveExactElements(sift.Position{Channel: ch.Key(), Time: at(12) + 1}),
			))
		})

	It("Should send the samples that a streaming writer stores at an earlier time",
		func(ctx SpecContext) {
			live := startLive(ctx)
			Expect(live.Close()).To(Succeed())
			w := openWriter(
				ctx, 5, framer.WriterModePersistStream, ch.Key(),
			)
			put(w, 5, 6, 7)
			Expect(w.Close()).To(Succeed())
			expectOnce(5.0, 6.0, 7.0, 10.0, 11.0)
		})

	It("Should not send them again after a restart", func(ctx SpecContext) {
		live := startLive(ctx)
		store(ctx, 5, 6, 7)
		expectOnce(5.0, 6.0, 7.0, 10.0, 11.0)
		Expect(dt.Stop(ctx)).To(Succeed())
		put(live, 12)
		start(ctx)
		expectOnce(5.0, 6.0, 7.0, 10.0, 11.0, 12.0)
	})

	It("Should send the samples stored while the task is stopped",
		func(ctx SpecContext) {
			startLive(ctx)
			Expect(dt.Stop(ctx)).To(Succeed())
			store(ctx, 5, 6, 7)
			start(ctx)
			expectOnce(5.0, 6.0, 7.0, 10.0, 11.0)
			Eventually(fillsOf).WithArguments(ctx).Should(BeEmpty())
		})

	It("Should save within a second or so the late data of a stopped task",
		func(ctx SpecContext) {
			startLive(ctx)
			Expect(dt.Stop(ctx)).To(Succeed())
			store(ctx, 5, 6, 7)
			Eventually(fillsOf).WithArguments(ctx).WithTimeout(5 * time.Second).
				Should(HaveExactElements(lateFill()))
			Expect(progressOf(ctx)).To(HaveField("Message", "Sent to Sift"))
		})

	It("Should send after it opens the samples stored just before the Core closes",
		func(ctx SpecContext) {
			startLive(ctx)
			Expect(dt.Stop(ctx)).To(Succeed())
			store(ctx, 5, 6, 7)
			Expect(f.Close(ctx)).To(Succeed())
			Expect(fillsOf(ctx)).To(HaveExactElements(lateFill()))
			f = openFactory(factoryConfig())
			start(ctx)
			expectOnce(5.0, 6.0, 7.0, 10.0, 11.0)
		})

	It("Should leave a late commit at the end of a channel to the stream",
		func(ctx SpecContext) {
			start(ctx)
			Expect(dt.Stop(ctx)).To(Succeed())
			Expect(f.Close(ctx)).To(Succeed())
			// The stream started an hour ago, so samples after its start can be late.
			s := MustSucceed(progressOf(ctx))
			base = telem.Now().Add(-telem.Hour)
			s.Details.Start = base
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(ctx, &s)
			})).To(Succeed())
			f = openFactory(factoryConfig())
			w := MustSucceed(framerSvc.OpenWriter(
				context.WithoutCancel(ctx),
				framer.WriterConfig{
					Keys:             channels,
					Start:            at(10),
					ControlSubject:   testSubject,
					EnableAutoCommit: new(false),
				},
			))
			var kinds []cesium.HistoryKind
			DeferCleanup(framerSvc.OnHistoryChange(
				func(_ context.Context, c framer.HistoryChange) {
					if c.Key == ch.Key() {
						kinds = append(kinds, c.Kind)
					}
				},
			))
			put(w, 10, 11)
			MustCommit(w)
			Expect(w.Close()).To(Succeed())
			Expect(kinds).To(Equal([]cesium.HistoryKind{framer.HistoryCommitted}))
			Expect(f.Close(ctx)).To(Succeed())
			Expect(fillsOf(ctx)).To(BeEmpty())
		})

	It("Should save under the ctx of Close the late data that no save holds yet",
		func(ctx SpecContext) {
			startLive(ctx)
			Expect(dt.Stop(ctx)).To(Succeed())
			Expect(f.Close(ctx)).To(Succeed())
			// Only Run saves at an interval, so a factory that does not run leaves the
			// save to Close.
			idle := MustOpenContext(sift.OpenFactory(ctx, factoryConfig()))
			store(ctx, 5, 6, 7)
			var saves []bool
			disconnect := db.Observe().OnChange(
				func(ctx context.Context, c gorp.Commit) {
					for _, change := range c.Changes {
						if change.Record.Key == sift.ProgressKey(t.Key) {
							saves = append(saves, ctx.Value(closeMarker{}) != nil)
						}
					}
				},
			)
			defer disconnect()
			Expect(fillsOf(ctx)).To(BeEmpty())
			Expect(idle.Close(context.WithValue(ctx, closeMarker{}, true))).
				To(Succeed())
			Expect(saves).To(HaveExactElements(BeTrue()))
			Expect(fillsOf(ctx)).To(HaveExactElements(lateFill()))
		})

	Describe("Unsent", func() {
		// sent waits until the saved position is after the live samples.
		sent := func(ctx context.Context) {
			GinkgoHelper()
			Eventually(progressOf).WithArguments(ctx).Should(HaveField(
				"Details.Positions",
				HaveExactElements(HaveField("Time", at(11)+1)),
			))
		}
		unsent := func(tr telem.TimeRange) sift.Unsent {
			return sift.Unsent{Task: t.Name, Channel: ch.Key(), TimeRange: tr}
		}
		tail := func() sift.Unsent {
			return unsent((at(11) + 1).Range(telem.TimeStampMax))
		}

		It("Should return the time after the samples that Sift confirmed",
			func(ctx SpecContext) {
				startLive(ctx)
				sent(ctx)
				Expect(f.Unsent(ctx)).To(HaveExactElements(tail()))
				Expect(dt.Stop(ctx)).To(Succeed())
				Expect(f.Unsent(ctx)).To(HaveExactElements(tail()))
			})

		It("Should return at once the late data of a stopped task",
			func(ctx SpecContext) {
				startLive(ctx)
				sent(ctx)
				Expect(dt.Stop(ctx)).To(Succeed())
				store(ctx, 5, 6, 7)
				Eventually(f.Unsent).WithArguments(ctx).Should(HaveExactElements(
					tail(), unsent(lateFill().TimeRange),
				))
			})

		It("Should return nothing for a task that never started",
			func(ctx SpecContext) {
				store(ctx, 5, 6, 7)
				Expect(f.Unsent(ctx)).To(BeEmpty())
			})

		It("Should return nothing for a channel that the config leaves out",
			func(ctx SpecContext) {
				startLive(ctx)
				sent(ctx)
				Expect(dt.Stop(ctx)).To(Succeed())
				t.Config = toJSON(map[string]any{
					"device":   dev.Key,
					"asset":    "stand",
					"channels": channel.Keys{createData(ctx).Key()},
				})
				Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
					To(Succeed())
				Expect(f.Unsent(ctx)).To(BeEmpty())
			})

		It("Should return nothing once a person deletes the task",
			func(ctx SpecContext) {
				startLive(ctx)
				sent(ctx)
				Expect(dt.Stop(ctx)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskSvc.NewWriter(tx).Delete(ctx, t.Key, false)
				})).To(Succeed())
				Expect(f.Unsent(ctx)).To(BeEmpty())
			})

		It("Should return nothing once a person deletes the saved progress",
			func(ctx SpecContext) {
				startLive(ctx)
				sent(ctx)
				Expect(dt.Stop(ctx)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).
						Delete(ctx, sift.ProgressKey(t.Key))
				})).To(Succeed())
				Expect(f.Unsent(ctx)).To(BeEmpty())
			})
	})

	It("Should send the samples stored between the saved position and the live one",
		func(ctx SpecContext) {
			// A second writer leaves a gap in storage for the late sample.
			Expect(startLive(ctx).Close()).To(Succeed())
			Eventually(progressOf).WithArguments(ctx).Should(HaveField(
				"Details.Positions",
				HaveExactElements(HaveField("Time", at(11)+1)),
			))
			// Sift confirms nothing now, so only the position of the reader moves.
			server.Pause()
			DeferCleanup(server.Resume)
			live := DeferClose(openWriter(
				ctx, 30, framer.WriterModePersistStream, ch.Key(),
			))
			put(live, 30)
			Consistently(progressOf).WithArguments(ctx).
				WithTimeout(200 * time.Millisecond).
				Should(HaveField(
					"Details.Positions",
					HaveExactElements(HaveField("Time", at(11)+1)),
				))
			store(ctx, 20)
			server.Resume()
			expectOnce(10.0, 11.0, 20.0, 30.0)
		})

	It("Should keep late data that Sift does not confirm for the next start",
		func(ctx SpecContext) {
			f = openFactory(heldRetryConfig(timetestutil.NewClock(time.Now())))
			startLive(ctx)
			server.Fail(grpcstatus.Error(codes.Unavailable, "Sift is down"))
			store(ctx, 5, 6, 7)
			Eventually(taskStatus).WithArguments(ctx, t).
				Should(HaveField("Message", "Failed to send data to Sift"))
			Expect(dt.Stop(ctx)).To(Succeed())
			Eventually(fillsOf).WithArguments(ctx).WithTimeout(5 * time.Second).
				Should(HaveExactElements(lateFill()))
			start(ctx)
			Eventually(values).WithTimeout(5 * time.Second).
				Should(ConsistOf(5.0, 6.0, 7.0, 10.0, 11.0))
			Eventually(fillsOf).WithArguments(ctx).Should(BeEmpty())
			// The server also counts the requests of the failed attempt, so this counts
			// the confirmed samples of the second start.
			expectSent(ctx, 3)
		})

	It("Should send only the channel that is written alone on old times",
		func(ctx SpecContext) {
			other := createData(ctx)
			channels = append(channels, other.Key())
			startLive(ctx)
			store(ctx, 5, 6)
			expectOnce(5.0, 6.0, 10.0, 11.0)
			alone := func(ms int, values ...float64) {
				GinkgoHelper()
				w := openWriter(
					ctx, ms, framer.WriterModePersistOnly, other.Key(),
				)
				stamps := make([]telem.TimeStamp, len(values))
				for i := range stamps {
					stamps[i] = at(ms + i)
				}
				Expect(MustSucceed(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks()[other.Key()], other.Key()},
					[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
				)))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			alone(10, 100, 110)
			alone(5, 50, 60)
			otherPoints := func() []fake.Point {
				return server.Points("stand", other.Name)
			}
			Eventually(otherPoints).Should(ContainElements(
				HaveField("Value", 50.0), HaveField("Value", 60.0),
			))
			Expect(values()).To(ConsistOf(5.0, 6.0, 10.0, 11.0))
			// A value of ch that goes out again would add to the count.
			expectSent(ctx, 4+len(otherPoints()))
		})

	It("Should send nothing for a delete behind its position", func(ctx SpecContext) {
		startLive(ctx)
		store(ctx, 5, 6, 7)
		expectOnce(5.0, 6.0, 7.0, 10.0, 11.0)
		Expect(framerSvc.DeleteTimeRange(
			ctx,
			channel.Keys{ch.Key()},
			at(6).Range(at(7)),
		)).To(Succeed())
		expectOnce(5.0, 6.0, 7.0, 10.0, 11.0)
		Eventually(fillsOf).WithArguments(ctx).Should(BeEmpty())
	})

	It("Should send samples that an import stores in place of the newest", func(
		ctx SpecContext,
	) {
		Expect(startLive(ctx).Close()).To(Succeed())
		expectOnce(10.0, 11.0)
		remove(ctx, 10, 12)
		store(ctx, 8, 9)
		expectOnce(8.0, 9.0, 10.0, 11.0)
	})

	It("Should send samples that an import stores after a failed sync lost the newest",
		func(ctx SpecContext) {
			Expect(startLive(ctx).Close()).To(Succeed())
			// This writer commits at once, and syncs only when it closes.
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Keys:                     channels,
				Start:                    at(20),
				ControlSubject:           testSubject,
				EnableAutoCommit:         new(true),
				AutoIndexPersistInterval: telem.Hour,
				Sync:                     new(true),
			}))
			put(w, 20, 21)
			expectOnce(10.0, 11.0, 20.0, 21.0)
			DeferCleanup(func() { tsFS.SetOptions() })
			tsFS.SetOptions(WithFailSync(segmentFiles()...))
			Expect(w.Close()).To(MatchError(ErrFault))
			tsFS.SetOptions()
			Expect(channelSvc.End(ch.Key())).To(Equal(at(11) + 1))
			store(ctx, 15)
			expectOnce(10.0, 11.0, 15.0, 20.0, 21.0)
		})

	DescribeTable("Should send samples that an import stores after a delete while the "+
		"task is stopped",
		func(ctx SpecContext, reopen bool) {
			live := startLive(ctx)
			put(live, 20)
			Expect(live.Close()).To(Succeed())
			expectOnce(10.0, 11.0, 20.0)
			Expect(dt.Stop(ctx)).To(Succeed())
			remove(ctx, 20, 21)
			store(ctx, 15)
			if reopen {
				Expect(f.Close(ctx)).To(Succeed())
				f = openFactory(factoryConfig())
			}
			start(ctx)
			expectOnce(10.0, 11.0, 15.0, 20.0)
		},
		Entry("in one Core", false),
		Entry("and the Core restarts", true),
	)

	It("Should save the end that a delete left as the position of a stopped task",
		func(ctx SpecContext) {
			Expect(startLive(ctx).Close()).To(Succeed())
			expectOnce(10.0, 11.0)
			Expect(dt.Stop(ctx)).To(Succeed())
			remove(ctx, 11, 12)
			store(ctx, 12)
			Eventually(progressOf).WithArguments(ctx).WithTimeout(5 * time.Second).
				Should(HaveField("Details.Positions", HaveExactElements(
					sift.Position{Channel: ch.Key(), Time: at(10) + 1},
				)))
		})

	It("Should send nothing from before its first start after a delete of all samples",
		func(ctx SpecContext) {
			Expect(startLive(ctx).Close()).To(Succeed())
			expectOnce(10.0, 11.0)
			remove(ctx, 10, 12)
			store(ctx, -3_600_000)
			store(ctx, 8)
			expectOnce(8.0, 10.0, 11.0)
		})

	It("Should keep its position after a delete of samples in the middle",
		func(ctx SpecContext) {
			live := startLive(ctx)
			put(live, 12, 13)
			expectOnce(10.0, 11.0, 12.0, 13.0)
			remove(ctx, 11, 12)
			put(live, 14)
			expectOnce(10.0, 11.0, 12.0, 13.0, 14.0)
			Eventually(progressOf).WithArguments(ctx).Should(HaveField(
				"Details.Positions",
				HaveExactElements(sift.Position{Channel: ch.Key(), Time: at(14) + 1}),
			))
		})

	It("Should send an import and the live samples that follow it", func(
		ctx SpecContext,
	) {
		Expect(startLive(ctx).Close()).To(Succeed())
		expectOnce(10.0, 11.0)
		remove(ctx, 10, 12)
		store(ctx, 8, 9)
		live := openWriter(ctx, 20, framer.WriterModePersistStream, ch.Key())
		put(live, 20, 21)
		Expect(live.Close()).To(Succeed())
		// The live samples go out twice when they stream before the reader moves back.
		Eventually(values).WithTimeout(5 * time.Second).
			Should(ConsistOf(8.0, 9.0, 10.0, 11.0, 20.0, 21.0))
	})

	It("Should leave out a channel whose late data has a type that Sift cannot take",
		func(ctx SpecContext) {
			mixed := createData(ctx)
			channels = append(channels, mixed.Key())
			Expect(startLive(ctx).Close()).To(Succeed())
			Expect(dt.Stop(ctx)).To(Succeed())
			write(ctx, mixed, []telem.TimeStamp{at(5)}, telem.NewSeriesV("late"))
			// The warning replaces the status that says the task started, so this
			// waits for the warning instead.
			dt = MustSucceed(f.ConfigureTask(ctx, t, driver.NoCommand))
			DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
			StartRun(dt.Run)
			Eventually(taskStatus).WithArguments(ctx, t).Should(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Left channels out of the Sift stream"),
				HaveField("Description", ContainSubstring(mixed.Name)),
			))
			Eventually(fillsOf).WithArguments(ctx).Should(BeEmpty())
			Expect(server.Points("stand", mixed.Name)).To(BeEmpty())
			Expect(values()).To(ConsistOf(10.0, 11.0))
		})

	It("Should not send samples from before its first start", func(ctx SpecContext) {
		startLive(ctx)
		store(ctx, -60_000, -50_000)
		expectOnce(10.0, 11.0)
		Expect(fillsOf(ctx)).To(BeEmpty())
	})

	It("Should not bring back a progress status that the user deleted",
		func(ctx SpecContext) {
			startLive(ctx)
			Expect(dt.Stop(ctx)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Delete(ctx, sift.ProgressKey(t.Key))
			})).To(Succeed())
			store(ctx, 5, 6)
			// The close saves what no save holds yet.
			Expect(f.Close(ctx)).To(Succeed())
			Expect(progressOf(ctx)).Error().To(MatchError(query.ErrNotFound))
			f = openFactory(factoryConfig())
			Eventually(telem.Now).Should(BeNumerically(">", at(12)))
			start(ctx)
			Consistently(values).WithTimeout(200 * time.Millisecond).
				Should(ConsistOf(10.0, 11.0))
		})

	It("Should drop the late data of a channel that its config leaves out",
		func(ctx SpecContext) {
			startLive(ctx)
			Expect(dt.Stop(ctx)).To(Succeed())
			store(ctx, 5, 6)
			kept := createData(ctx)
			channels = channel.Keys{kept.Key()}
			start(ctx)
			Eventually(fillsOf).WithArguments(ctx).Should(BeEmpty())
			Expect(values()).To(ConsistOf(10.0, 11.0))
		})

	It("Should save nothing for a task that was deleted", func(ctx SpecContext) {
		startLive(ctx)
		Expect(dt.Stop(ctx)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return taskSvc.NewWriter(tx).Delete(ctx, t.Key, false)
		})).To(Succeed())
		store(ctx, 5, 6)
		Eventually(func() error {
			_, err := progressOf(ctx)
			return err
		}).Should(MatchError(query.ErrNotFound))
		Expect(f.Close(ctx)).To(Succeed())
		Expect(progressOf(ctx)).Error().To(MatchError(query.ErrNotFound))
	})
})

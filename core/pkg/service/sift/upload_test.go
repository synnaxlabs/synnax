// Copyright 2026 Synnax Labs, Inc.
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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	xuuid "github.com/synnaxlabs/x/uuid"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

// at returns the timestamp s seconds after the epoch.
func at(s int) telem.TimeStamp { return telem.TimeStamp(s) * telem.SecondTS }

var _ = Describe("Upload", func() {
	var (
		f      driver.Factory
		server *fake.Server
		t      task.Task
		dt     driver.Task
		dev    environment.Environment
		ch     channel.Channel
		rng    ranger.Range
	)

	configure := func(ctx context.Context) {
		GinkgoHelper()
		dt = MustSucceed(f.ConfigureTask(ctx, t, driver.NoCommand))
		StartRun(dt.Run)
	}

	// holdRetries configures the task again under a factory whose retries wait on the
	// returned clock, so the spec can see or act on an upload while it waits to retry.
	holdRetries := func(ctx context.Context) *timetestutil.Clock {
		GinkgoHelper()
		Expect(dt.Stop(ctx)).To(Succeed())
		clock := timetestutil.NewClock(time.Now())
		f = openFactory(heldRetryConfig(clock))
		configure(ctx)
		DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
		return clock
	}

	BeforeEach(func(ctx SpecContext) {
		f = openFactory(factoryConfig())
		server = MustOpen(fake.Open(fake.Config{APIKey: fakeKey}))
		t = newTask(ctx, sift.ScanTaskType, msgpack.EncodedJSON{"rate": 1})
		configure(ctx)
		DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
		dev = createEnvironment(ctx, sift.Properties{
			URI:    server.Address(),
			APIKey: createAPIKey(ctx, fakeKey),
		})
		ch = createData(ctx)
		write(ctx, ch,
			[]telem.TimeStamp{at(1), at(2), at(3), at(4)},
			telem.NewSeriesV(1.0, 2.0, 3.0, 4.0),
		)
		rng = createRange(ctx, telem.TimeRange{Start: at(1), End: at(5)})
	})

	// upload queues an upload of ch in rng and returns the key of its status.
	upload := func(ctx context.Context) status.Key {
		GinkgoHelper()
		stat := execCommand(ctx, dt, t, "upload", map[string]any{
			"environment": dev.Key,
			"range":       rng.Key,
			"channels":    []channel.Key{ch.Key()},
			"asset":       "stand",
		})
		Expect(stat.Variant).To(Equal(status.VariantSuccess))
		key, ok := stat.Details.Data["status"].(string)
		Expect(ok).To(BeTrue())
		return key
	}

	// onOtherRack creates an environment like dev on a new rack, and deletes it after
	// the spec.
	onOtherRack := func(ctx context.Context) environment.Environment {
		GinkgoHelper()
		other := rack.Rack{
			Name:         "other",
			Integrations: []rack.Integration{environment.Integration},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Create(ctx, &other)
		})).To(Succeed())
		moved := dev
		moved.Key = uuid.New()
		moved.Handle = ""
		moved.Name = "other-" + uuid.New().String()[:8]
		moved.Rack = other.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return siftSvc.Environments.NewWriter(tx).Create(ctx, &moved)
		})).To(Succeed())
		deleteAfterSpec(moved)
		return moved
	}

	statusOf := func(ctx context.Context, key status.Key) AsyncAssertion {
		GinkgoHelper()
		return Eventually(func() (sift.UploadStatus, error) {
			return uploadStatus(ctx, key)
		}).WithTimeout(10 * time.Second)
	}

	It("Should name each channel that it leaves out", func(ctx SpecContext) {
		mixed := createData(ctx)
		write(ctx, mixed, []telem.TimeStamp{at(1)}, telem.NewSeriesV(1.0))
		write(ctx, mixed, []telem.TimeStamp{at(2)}, telem.NewSeriesV("open"))
		stat := execCommand(ctx, dt, t, "upload", map[string]any{
			"environment": dev.Key,
			"range":       rng.Key,
			"channels":    []channel.Key{ch.Key(), mixed.Key()},
			"asset":       "stand",
		})
		Expect(stat.Variant).To(Equal(status.VariantSuccess))
		key, ok := stat.Details.Data["status"].(string)
		Expect(ok).To(BeTrue())
		statusOf(ctx, key).Should(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Details.Ended", BeTrue()),
			HaveField("Message", "Uploaded to Sift without some channels"),
			HaveField("Description", "Sent 4 samples to asset stand. Sift did not "+
				"get these channels: channel "+mixed.Handle+" holds samples of the "+
				"data types float64, string, which Sift cannot take as one type."),
		))
		Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
		Expect(server.Points("stand", mixed.Handle)).To(BeEmpty())
	})

	It("Should not run an upload again once it ends without some channels", func(
		ctx SpecContext,
	) {
		mixed := createData(ctx)
		write(ctx, mixed, []telem.TimeStamp{at(1)}, telem.NewSeriesV(1.0))
		write(ctx, mixed, []telem.TimeStamp{at(2)}, telem.NewSeriesV("open"))
		stat := execCommand(ctx, dt, t, "upload", map[string]any{
			"environment": dev.Key,
			"range":       rng.Key,
			"channels":    []channel.Key{ch.Key(), mixed.Key()},
			"asset":       "stand",
		})
		Expect(stat.Variant).To(Equal(status.VariantSuccess))
		key, ok := stat.Details.Data["status"].(string)
		Expect(ok).To(BeTrue())
		statusOf(ctx, key).Should(HaveField(
			"Message",
			"Uploaded to Sift without some channels",
		))
		ended := MustSucceed(uploadStatus(ctx, key))
		Consistently(func() (sift.UploadStatus, error) {
			return uploadStatus(ctx, key)
		}).WithTimeout(time.Second).Should(HaveField("Time", ended.Time))
	})

	It("Should send the data of the range and make a run of it", func(ctx SpecContext) {
		key := upload(ctx)
		statusOf(ctx, key).Should(SatisfyAll(
			HaveField("Name", rng.Name),
			HaveField("Variant", status.VariantSuccess),
			HaveField("Message", "Uploaded to Sift"),
			HaveField("Description", "Sent 4 samples to asset stand."),
		))
		Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
		Expect(server.Runs()).To(HaveExactElements(SatisfyAll(
			HaveField("Name", rng.Name),
			HaveField(
				"ClientKey",
				HaveValue(Equal(xuuid.NewV5(rng.Key, "stand").String())),
			),
			HaveField("AssetIds", ConsistOf("asset-stand")),
		)))
		Expect(
			uploadStatus(ctx, key),
		).To(HaveField("Details.Range", HaveValue(Equal(rng.Key))))
	})

	It("Should send a plain time span without a run", func(ctx SpecContext) {
		stat := execCommand(ctx, dt, t, "upload", map[string]any{
			"environment": dev.Key,
			"time_range":  telem.TimeRange{Start: at(2), End: at(4)},
			"channels":    []channel.Key{ch.Key()},
			"asset":       "stand",
		})
		Expect(stat.Variant).To(Equal(status.VariantSuccess))
		key, ok := stat.Details.Data["status"].(string)
		Expect(ok).To(BeTrue())
		statusOf(ctx, key).Should(SatisfyAll(
			HaveField("Name", "stand"),
			HaveField("Variant", status.VariantSuccess),
			HaveField("Description", "Sent 2 samples to asset stand."),
		))
		Expect(server.Runs()).To(BeEmpty())
		Expect(uploadStatus(ctx, key)).To(HaveField("Details.Range", BeNil()))
	})

	It("Should tag the run with the labels of the range", func(ctx SpecContext) {
		l := label.Label{Name: "hotfire", Color: labelColor}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := labelSvc.NewWriter(tx).Create(ctx, &l); err != nil {
				return err
			}
			return rangerSvc.NewWriter(tx).Apply(ctx, rng.Key, insertRangeLabel(l.Key))
		})).To(Succeed())
		key := upload(ctx)
		statusOf(ctx, key).Should(HaveField("Variant", status.VariantSuccess))
		Expect(server.Runs()).To(HaveExactElements(
			HaveField("Tags", ConsistOf("hotfire")),
		))
	})

	It("Should upload while scanning is off", func(ctx SpecContext) {
		Expect(dt.Stop(ctx)).To(Succeed())
		t = newTask(ctx, sift.ScanTaskType, msgpack.EncodedJSON{"disabled": true})
		configure(ctx)
		key := upload(ctx)
		statusOf(ctx, key).Should(HaveField("Message", "Uploaded to Sift"))
		Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
	})

	It("Should count a single sample in the singular", func(ctx SpecContext) {
		ch = createData(ctx)
		write(ctx, ch, []telem.TimeStamp{at(10)}, telem.NewSeriesV(1.0))
		rng = createRange(ctx, telem.TimeRange{Start: at(10), End: at(12)})
		key := upload(ctx)
		statusOf(ctx, key).Should(
			HaveField("Description", "Sent 1 sample to asset stand."),
		)
	})

	It("Should group the digits of the sample count", func(ctx SpecContext) {
		ch = createData(ctx)
		stamps := make([]telem.TimeStamp, 1234)
		for i := range stamps {
			stamps[i] = at(10) + telem.TimeStamp(i)*telem.MillisecondTS
		}
		write(ctx, ch, stamps, telem.NewSeries(make([]float64, len(stamps))))
		rng = createRange(ctx, telem.TimeRange{Start: at(10), End: at(12)})
		key := upload(ctx)
		statusOf(ctx, key).Should(
			HaveField("Description", "Sent 1,234 samples to asset stand."),
		)
	})

	It(
		"Should run the uploads of one environment one at a time",
		func(ctx SpecContext) {
			server.Pause()
			first := upload(ctx)
			statusOf(ctx, first).Should(HaveField("Message", "Uploading to Sift"))
			second := upload(ctx)
			Consistently(func() (sift.UploadStatus, error) {
				return uploadStatus(ctx, second)
			}).WithTimeout(200 * time.Millisecond).
				Should(HaveField("Message", "Waiting to upload to Sift"))
			server.Resume()
			statusOf(ctx, first).Should(HaveField("Variant", status.VariantSuccess))
			statusOf(ctx, second).Should(HaveField("Variant", status.VariantSuccess))
			Expect(server.Runs()).To(HaveLen(1))
		},
	)

	It("Should start the waiting uploads of an environment oldest first",
		func(ctx SpecContext) {
			server.Pause()
			want := append(make([]string, 0, 4), rng.Name)
			upload(ctx)
			Eventually(server.Streams).Should(Equal(1))
			for range 3 {
				rng = createRange(ctx, telem.TimeRange{Start: at(1), End: at(5)})
				want = append(want, rng.Name)
				upload(ctx)
			}
			server.Resume()
			Eventually(func() []string {
				runs := server.Runs()
				names := make([]string, len(runs))
				for i, r := range runs {
					names[i] = r.Name
				}
				return names
			}).WithTimeout(10 * time.Second).Should(Equal(want))
		})

	It("Should not run the uploads of an environment on another rack",
		func(ctx SpecContext) {
			moved := onOtherRack(ctx)
			foreign := createRange(ctx, telem.TimeRange{Start: at(1), End: at(5)})
			s := sift.UploadStatus{
				Key:     "sift_upload:" + uuid.NewV7().String(),
				Name:    foreign.Name,
				Variant: status.VariantLoading,
				Message: "Waiting to upload to Sift",
				Time:    telem.Now(),
				Details: sift.UploadDetails{
					Device:    moved.Key,
					Range:     &foreign.Key,
					TimeRange: foreign.TimeRange,
					Channels:  []channel.Key{ch.Key()},
					Asset:     "stand",
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(ctx, &s)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).Delete(ctx, s.Key)
				})).To(Succeed())
			})
			upload(ctx)
			Eventually(server.Runs).WithTimeout(10 * time.Second).
				Should(ContainElement(HaveField("Name", rng.Name)))
			Consistently(server.Runs, 300*time.Millisecond).
				Should(HaveExactElements(HaveField("Name", rng.Name)))
			Expect(uploadStatus(ctx, s.Key)).
				To(HaveField("Message", "Waiting to upload to Sift"))
		})

	It("Should start a waiting upload whose environment moves to this rack",
		func(ctx SpecContext) {
			moved := onOtherRack(ctx)
			s := sift.UploadStatus{
				Key:     "sift_upload:" + uuid.NewV7().String(),
				Name:    rng.Name,
				Variant: status.VariantLoading,
				Message: "Waiting to upload to Sift",
				Time:    telem.Now(),
				Details: sift.UploadDetails{
					Device:    moved.Key,
					Range:     &rng.Key,
					TimeRange: rng.TimeRange,
					Channels:  []channel.Key{ch.Key()},
					Asset:     "stand",
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(ctx, &s)
			})).To(Succeed())
			Consistently(server.Runs, 300*time.Millisecond).Should(BeEmpty())
			move := environment.NewSetAction(environment.SetPayload{
				Path:  []string{"rack"},
				Value: dev.Rack,
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return siftSvc.Environments.NewWriter(tx).Apply(ctx, moved.Key, move)
			})).To(Succeed())
			statusOf(ctx, s.Key).Should(HaveField("Variant", status.VariantSuccess))
		})

	It("Should cancel an upload whose status is deleted", func(ctx SpecContext) {
		server.Pause()
		key := upload(ctx)
		statusOf(ctx, key).Should(HaveField("Message", "Uploading to Sift"))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statusSvc.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
		server.Resume()
		Eventually(func() error {
			_, err := uploadStatus(ctx, key)
			return err
		}).Should(MatchError(query.ErrNotFound))
		Consistently(func() error {
			_, err := uploadStatus(ctx, key)
			return err
		}).WithTimeout(300 * time.Millisecond).Should(MatchError(query.ErrNotFound))
		Expect(server.Runs()).To(BeEmpty())
	})

	It("Should finish without a run when its range is deleted during the upload",
		func(ctx SpecContext) {
			server.Pause()
			key := upload(ctx)
			Eventually(server.Streams).Should(Equal(1))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rangerSvc.NewWriter(tx).Delete(ctx, rng.Key)
			})).To(Succeed())
			server.Resume()
			statusOf(ctx, key).Should(SatisfyAll(
				HaveField("Variant", status.VariantSuccess),
				HaveField("Message", "Uploaded to Sift"),
			))
			Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
			Expect(server.Runs()).To(BeEmpty())
		})

	It("Should not write back the status of an upload deleted as it ends",
		func(ctx SpecContext) {
			clock := holdRetries(ctx)
			server.FailRuns(grpcstatus.Error(codes.Unavailable, "runs are down"))
			key := upload(ctx)
			statusOf(ctx, key).Should(HaveField("Variant", status.VariantWarning))
			// The open transaction holds the write lock, so the final status write
			// waits for the delete to commit.
			tx := DeferClose(db.OpenTx())
			Expect(statusSvc.NewWriter(tx).Delete(ctx, key)).To(Succeed())
			Eventually(advancing(clock, func(g Gomega) {
				g.Expect(server.Runs()).To(HaveLen(1))
			})).WithTimeout(10 * time.Second).Should(Succeed())
			// Lets the upload reach the final status write.
			Consistently(server.Runs, 100*time.Millisecond).Should(HaveLen(1))
			Expect(tx.Commit(ctx)).To(Succeed())
			Consistently(func() error {
				_, err := uploadStatus(ctx, key)
				return err
			}).WithTimeout(300 * time.Millisecond).Should(MatchError(query.ErrNotFound))
		})

	It("Should not start a waiting upload whose status is deleted",
		func(ctx SpecContext) {
			server.Pause()
			first := upload(ctx)
			statusOf(ctx, first).Should(HaveField("Message", "Uploading to Sift"))
			second := upload(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Delete(ctx, second)
			})).To(Succeed())
			server.Resume()
			statusOf(ctx, first).Should(HaveField("Variant", status.VariantSuccess))
			Consistently(func() error {
				_, err := uploadStatus(ctx, second)
				return err
			}).WithTimeout(300 * time.Millisecond).Should(MatchError(query.ErrNotFound))
			Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
		})

	It("Should warn while it retries a temporary Sift failure", func(ctx SpecContext) {
		clock := holdRetries(ctx)
		server.Fail(grpcstatus.Error(codes.Unavailable, "Sift is down"))
		key := upload(ctx)
		statusOf(ctx, key).Should(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Retrying upload to Sift"),
			HaveField("Details.Ended", BeFalse()),
			HaveField("Description", ContainSubstring("Sift is down")),
		))
		Eventually(advancing(clock, func(g Gomega) {
			g.Expect(uploadStatus(ctx, key)).
				To(HaveField("Variant", status.VariantSuccess))
		})).WithTimeout(10 * time.Second).Should(Succeed())
		Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
	})

	It("Should send the data written so far of a range that has not ended",
		func(ctx SpecContext) {
			rng = createRange(ctx, telem.TimeRange{
				Start: at(1),
				End:   telem.Now().Add(telem.Hour),
			})
			before := telem.Now()
			key := upload(ctx)
			statusOf(ctx, key).Should(HaveField("Variant", status.VariantSuccess))
			Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
			Expect(uploadStatus(ctx, key)).To(HaveField(
				"Details.TimeRange.End",
				SatisfyAll(
					BeNumerically(">=", before),
					BeNumerically("<=", telem.Now()),
				),
			))
		})

	It("Should resume an upload after the task restarts", func(ctx SpecContext) {
		// The upload cannot finish before the stop: Sift holds its run.
		server.PauseRuns()
		key := upload(ctx)
		statusOf(ctx, key).Should(HaveField("Details.Samples", BeEquivalentTo(4)))
		Expect(dt.Stop(ctx)).To(Succeed())
		Expect(uploadStatus(ctx, key)).To(HaveField("Variant", status.VariantLoading))
		server.ResumeRuns()
		configure(ctx)
		statusOf(ctx, key).Should(HaveField("Variant", status.VariantSuccess))
		Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
		Expect(server.Runs()).To(HaveLen(1))
	})

	It("Should resume from its saved positions an upload that was retrying",
		func(ctx SpecContext) {
			clock := holdRetries(ctx)
			server.FailRuns(
				grpcstatus.Error(codes.Unavailable, "runs are down"),
				grpcstatus.Error(codes.Unavailable, "runs are down"),
			)
			key := upload(ctx)
			statusOf(ctx, key).Should(HaveField("Variant", status.VariantWarning))
			Expect(dt.Stop(ctx)).To(Succeed())
			Expect(uploadStatus(ctx, key)).To(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Details.Samples", BeEquivalentTo(4)),
				HaveField(
					"Details.Positions",
					HaveExactElements(HaveField("Channel", ch.Key())),
				),
			))
			received := server.Received()
			configure(ctx)
			Eventually(advancing(clock, func(g Gomega) {
				g.Expect(uploadStatus(ctx, key)).To(SatisfyAll(
					HaveField("Variant", status.VariantSuccess),
					HaveField("Description", "Sent 4 samples to asset stand."),
				))
			})).WithTimeout(10 * time.Second).Should(Succeed())
			Expect(server.Received()).To(Equal(received))
			Expect(server.Runs()).To(HaveLen(1))
		},
	)

	It(
		"Should fail a waiting upload whose environment is deleted",
		func(ctx SpecContext) {
			server.Pause()
			first := upload(ctx)
			statusOf(ctx, first).Should(HaveField("Message", "Uploading to Sift"))
			second := upload(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return siftSvc.Environments.NewWriter(tx).Delete(ctx, dev.Key)
			})).To(Succeed())
			server.Resume()
			statusOf(ctx, second).Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Failed to upload to Sift"),
				HaveField("Description", ContainSubstring(
					dev.Key.String(),
				)),
			))
		},
	)

	It("Should hand the uploads to a scan task configured while the last one stops",
		func(ctx SpecContext) {
			server.Pause()
			key := upload(ctx)
			// The stop waits for Sift to confirm only what the upload sent.
			Eventually(server.Streams).Should(Equal(1))
			last := dt
			stopped := make(chan error, 1)
			go func() { stopped <- last.Stop(ctx) }()
			// Lets the stop start before the next scan task configures.
			Consistently(stopped, 50*time.Millisecond).ShouldNot(Receive())
			scan := newTask(ctx, sift.ScanTaskType, msgpack.EncodedJSON{"rate": 1})
			var next driver.Task
			configured := make(chan error, 1)
			go func() {
				var err error
				next, err = f.ConfigureTask(ctx, scan, driver.NoCommand)
				configured <- err
			}()
			Consistently(configured, 50*time.Millisecond).ShouldNot(Receive())
			server.Resume()
			Eventually(stopped).WithTimeout(10 * time.Second).Should(Receive(Succeed()))
			Eventually(configured).Should(Receive(Succeed()))
			dt = next
			StartRun(dt.Run)
			statusOf(ctx, key).Should(HaveField("Variant", status.VariantSuccess))
			Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
		})

	It("Should end a claim at its deadline while the last scan task stops", func(
		ctx SpecContext,
	) {
		server.Pause()
		DeferCleanup(server.Resume)
		upload(ctx)
		Eventually(server.Streams).Should(Equal(1))
		last := dt
		stopped := make(chan error, 1)
		go func() { stopped <- last.Stop(ctx) }()
		Consistently(stopped, 50*time.Millisecond).ShouldNot(Receive())
		scan := newTask(ctx, sift.ScanTaskType, msgpack.EncodedJSON{"rate": 1})
		claimCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		configured := make(chan error, 1)
		go func() {
			_, err := f.ConfigureTask(claimCtx, scan, driver.NoCommand)
			configured <- err
		}()
		Eventually(configured).Should(Receive(MatchError(context.DeadlineExceeded)))
		server.Resume()
		Eventually(stopped).WithTimeout(10 * time.Second).Should(Receive(Succeed()))
		dt = MustSucceed(f.ConfigureTask(ctx, scan, driver.NoCommand))
		StartRun(dt.Run)
	})

	It("Should finish a stop whose ctx ended before Run returns", func(
		ctx SpecContext,
	) {
		Expect(dt.Stop(ctx)).To(Succeed())
		dt = MustSucceed(f.ConfigureTask(ctx, t, driver.NoCommand))
		stopRun := GoRun(ctx, dt.Run)
		server.Pause()
		DeferCleanup(server.Resume)
		upload(ctx)
		Eventually(server.Streams).Should(Equal(1))
		errLimit := errors.New("out of time")
		stopCtx, cancel := context.WithCancelCause(ctx)
		cancel(errLimit)
		Expect(dt.Stop(stopCtx)).To(MatchError(errLimit))
		By("Holding the rack until the stop ends")
		scan := newTask(ctx, sift.ScanTaskType, msgpack.EncodedJSON{"rate": 1})
		claimCtx, cancelClaim := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancelClaim()
		Expect(f.ConfigureTask(claimCtx, scan, driver.NoCommand)).Error().
			To(MatchError(context.DeadlineExceeded))
		returned := make(chan error, 1)
		go func() { returned <- stopRun() }()
		Consistently(returned, 50*time.Millisecond).ShouldNot(Receive())
		server.Resume()
		Eventually(returned).WithTimeout(10 * time.Second).Should(Receive(Succeed()))
	})

	It("Should fail an upload that Sift rejects", func(ctx SpecContext) {
		dev = createEnvironment(ctx, sift.Properties{
			URI:    server.Address(),
			APIKey: createAPIKey(ctx, "wrong"),
		})
		key := upload(ctx)
		statusOf(ctx, key).Should(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Failed to upload to Sift"),
			HaveField("Description", ContainSubstring("Sift rejected the API key")),
		))
	})

	It("Should fail an upload to an environment with no API key", func(
		ctx SpecContext,
	) {
		dev = createEnvironment(ctx, sift.Properties{URI: server.Address()})
		key := upload(ctx)
		statusOf(ctx, key).Should(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Failed to upload to Sift"),
			HaveField("Description", Equal(
				"Sift environment "+dev.Name+" has no API key. Set an API key on "+
					"the environment, then try again.",
			)),
		))
		Expect(server.Points("stand", ch.Handle)).To(BeEmpty())
		Expect(server.Runs()).To(BeEmpty())
	})

	It("Should fail an upload whose API key the Core cannot read", func(
		ctx SpecContext,
	) {
		file := secret.Secret{Variant: secret.FileSecret{
			Base:     secret.Base{Name: "sift-" + uuid.New().String()[:8]},
			Filename: "sift-key.txt",
			Rack:     rackSvc.EmbeddedKey,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return secretSvc.NewWriter(tx).Create(ctx, &file, nil)
		})).To(Succeed())
		dev = createEnvironment(ctx, sift.Properties{
			URI:    server.Address(),
			APIKey: file.Base().Key,
		})
		key := upload(ctx)
		statusOf(ctx, key).Should(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Message", "Failed to upload to Sift"),
			HaveField("Description", Equal(fmt.Sprintf(
				"read secret %q: the Core has no secrets folder", file.Base().Name,
			))),
		))
	})

	It("Should reject upload arguments that do not decode", func(ctx SpecContext) {
		stat := execCommand(ctx, dt, t, "upload", map[string]any{
			"environment": dev.Key,
			"range":       "not-a-uuid",
			"channels":    []channel.Key{ch.Key()},
			"asset":       "stand",
		})
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Message).To(Equal("Failed to upload to Sift"))
		// The JSON decoder words the start of its errors in more than one way.
		Expect(stat.Description).To(SatisfyAll(
			HavePrefix("invalid arguments: json: "),
			HaveSuffix(`JSON string into Go uuid.UUID within "/range": invalid uuid`),
		))
	})

	missingEnvironment, missingRange := uuid.New(), uuid.New()

	DescribeTable("Should reject an invalid upload",
		func(ctx SpecContext, args func() map[string]any, msg string) {
			stat := execCommand(ctx, dt, t, "upload", args())
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Failed to upload to Sift"))
			Expect(stat.Description).To(ContainSubstring(msg))
		},
		Entry("no environment", func() map[string]any {
			return map[string]any{
				"range":    rng.Key,
				"channels": []channel.Key{ch.Key()},
				"asset":    "stand",
			}
		}, "environment: required"),
		Entry("an environment that does not exist", func() map[string]any {
			return map[string]any{
				"environment": missingEnvironment,
				"range":       rng.Key,
				"channels":    []channel.Key{ch.Key()},
				"asset":       "stand",
			}
		}, missingEnvironment.String()),
		Entry("a range that does not exist", func() map[string]any {
			return map[string]any{
				"environment": dev.Key,
				"range":       missingRange,
				"channels":    []channel.Key{ch.Key()},
				"asset":       "stand",
			}
		}, fmt.Sprintf("Ranges with keys [%s] not found", missingRange)),
		Entry("no asset", func() map[string]any {
			return map[string]any{
				"environment": dev.Key,
				"range":       rng.Key,
				"channels":    []channel.Key{ch.Key()},
			}
		}, "asset: required"),
		Entry("no channels", func() map[string]any {
			return map[string]any{
				"environment": dev.Key,
				"range":       rng.Key,
				"asset":       "stand",
			}
		}, "channels: must be non-empty"),
		Entry("no range or time range", func() map[string]any {
			return map[string]any{
				"environment": dev.Key,
				"channels":    []channel.Key{ch.Key()},
				"asset":       "stand",
			}
		}, "a range or a time range is required"),
		Entry("a range and a time range", func() map[string]any {
			return map[string]any{
				"environment": dev.Key,
				"range":       rng.Key,
				"time_range":  telem.TimeRange{Start: at(1), End: at(2)},
				"channels":    []channel.Key{ch.Key()},
				"asset":       "stand",
			}
		}, "cannot be set with a range"),
		Entry("a time range in the future", func() map[string]any {
			return map[string]any{
				"environment": dev.Key,
				"time_range": telem.TimeRange{
					Start: telem.Now().Add(telem.Hour),
					End:   telem.Now().Add(2 * telem.Hour),
				},
				"channels": []channel.Key{ch.Key()},
				"asset":    "stand",
			}
		}, "time range starts in the future, so it has no data yet"),
		Entry("a channel that Sift cannot take", func() map[string]any {
			GinkgoHelper()
			ctx := context.Background()
			virtual := channel.Channel{
				Handle:   "virtual_" + uuid.New().String()[:8],
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &virtual)
			})).To(Succeed())
			return map[string]any{
				"environment": dev.Key,
				"range":       rng.Key,
				"channels":    []channel.Key{virtual.Key()},
				"asset":       "stand",
			}
		}, "is virtual, and the Core stores no data for virtual channels"),
		Entry("an environment on another rack", func() map[string]any {
			GinkgoHelper()
			ctx := context.Background()
			moved := onOtherRack(ctx)
			return map[string]any{
				"environment": moved.Key,
				"range":       rng.Key,
				"channels":    []channel.Key{ch.Key()},
				"asset":       "stand",
			}
		}, "belongs to another rack"),
		Entry("a range that has not started", func() map[string]any {
			future := createRange(context.Background(), telem.TimeRange{
				Start: telem.Now().Add(telem.Hour),
				End:   telem.Now().Add(2 * telem.Hour),
			})
			return map[string]any{
				"environment": dev.Key,
				"range":       future.Key,
				"channels":    []channel.Key{ch.Key()},
				"asset":       "stand",
			}
		}, "starts in the future, so it has no data yet"),
		Entry("a range with no time span", func() map[string]any {
			now := telem.Now()
			empty := createRange(context.Background(), telem.TimeRange{
				Start: now,
				End:   now,
			})
			return map[string]any{
				"environment": dev.Key,
				"range":       empty.Key,
				"channels":    []channel.Key{ch.Key()},
				"asset":       "stand",
			}
		}, "has no time span to upload"),
	)

	Describe("Factory Run", func() {
		// idle stops the scan task and opens a factory that does not run yet.
		idle := func(ctx context.Context) *sift.Factory {
			GinkgoHelper()
			Expect(dt.Stop(ctx)).To(Succeed())
			idle := MustOpenContext(sift.OpenFactory(ctx, factoryConfig()))
			f = idle
			return idle
		}

		// claim configures the scan task t on f, and stops it when the spec ends.
		claim := func(ctx context.Context) {
			GinkgoHelper()
			configure(ctx)
			DeferCleanup(func(ctx SpecContext) { Expect(dt.Stop(ctx)).To(Succeed()) })
		}

		waiting := func(ctx context.Context, key status.Key) {
			GinkgoHelper()
			Consistently(func() (sift.UploadStatus, error) {
				return uploadStatus(ctx, key)
			}, 100*time.Millisecond).Should(SatisfyAll(
				HaveField("Variant", status.VariantLoading),
				HaveField("Message", "Waiting to upload to Sift"),
			))
		}

		It("Should run the uploads of a claim made before Run", func(ctx SpecContext) {
			run := idle(ctx)
			claim(ctx)
			key := upload(ctx)
			waiting(ctx, key)
			StartRun(run.Run)
			statusOf(ctx, key).Should(HaveField("Variant", status.VariantSuccess))
			Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
		})

		It(
			"Should run the uploads of a claim made while Run runs",
			func(ctx SpecContext) {
				StartRun(idle(ctx).Run)
				claim(ctx)
				key := upload(ctx)
				statusOf(ctx, key).Should(HaveField("Variant", status.VariantSuccess))
				Expect(server.Points("stand", ch.Handle)).To(HaveLen(4))
			},
		)

		It("Should wait in the last release until Sift confirms what was sent",
			func(ctx SpecContext) {
				server.Pause()
				DeferCleanup(server.Resume)
				key := upload(ctx)
				Eventually(server.Streams).Should(Equal(1))
				stopped := make(chan error, 1)
				go func() { stopped <- dt.Stop(ctx) }()
				Consistently(stopped, 100*time.Millisecond).ShouldNot(Receive())
				server.Resume()
				Eventually(stopped).WithTimeout(10 * time.Second).
					Should(Receive(Succeed()))
				Expect(uploadStatus(ctx, key)).To(HaveField(
					"Variant",
					BeElementOf(status.VariantLoading, status.VariantWarning),
				))
			})

		It("Should end the last release when Run never starts", func(ctx SpecContext) {
			idle(ctx)
			claim(ctx)
			key := upload(ctx)
			stopped := make(chan error, 1)
			go func() { stopped <- dt.Stop(ctx) }()
			Eventually(stopped).Should(Receive(Succeed()))
			waiting(ctx, key)
		})

		It("Should resume a stopped upload in the next claim of the rack",
			func(ctx SpecContext) {
				// The upload cannot finish before the stop: Sift holds its run.
				server.PauseRuns()
				key := upload(ctx)
				statusOf(
					ctx,
					key,
				).Should(HaveField("Details.Samples", BeEquivalentTo(4)))
				Expect(dt.Stop(ctx)).To(Succeed())
				Expect(uploadStatus(ctx, key)).
					To(HaveField("Variant", status.VariantLoading))
				server.ResumeRuns()
				t = newTask(ctx, sift.ScanTaskType, msgpack.EncodedJSON{"rate": 1})
				claim(ctx)
				statusOf(ctx, key).Should(SatisfyAll(
					HaveField("Variant", status.VariantSuccess),
					HaveField("Description", "Sent 4 samples to asset stand."),
				))
				Expect(server.Runs()).To(HaveLen(1))
			})

		It(
			"Should end its uploads and return when its ctx ends",
			func(ctx SpecContext) {
				run := idle(ctx)
				stopRun := StartRun(run.Run)
				claim(ctx)
				server.Pause()
				DeferCleanup(server.Resume)
				key := upload(ctx)
				Eventually(server.Streams).Should(Equal(1))
				stopRun()
				Expect(uploadStatus(ctx, key)).To(HaveField(
					"Variant",
					BeElementOf(status.VariantLoading, status.VariantWarning),
				))
				stopped := make(chan error, 1)
				go func() { stopped <- dt.Stop(ctx) }()
				Eventually(stopped).Should(Receive(Succeed()))
				Expect(
					run.Run(ctx),
				).To(MatchError(ContainSubstring("run called twice")))
			},
		)

		It("Should return an error from a Run after Close", func(ctx SpecContext) {
			run := idle(ctx)
			Expect(run.Close(ctx)).To(Succeed())
			Expect(
				run.Run(ctx),
			).To(MatchError(ContainSubstring("run called after close")))
		})
	})
})

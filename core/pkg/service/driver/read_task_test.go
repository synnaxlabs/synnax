// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

type readResult struct {
	err error
	// frame returns the frame of the result, with its time under clocks. Nil for none.
	frame func(clocks framer.PickedClocks) framer.Frame
	// ended holds the channels whose clocks end their domains.
	ended         channel.Keys
	heldUntilStop bool
}

// queueSource is a driver.Source whose Reader returns the results a spec queues.
type queueSource struct {
	openErr error
	results chan readResult
	// clocks holds the clocks of the last Start.
	clocks atomic.Pointer[framer.PickedClocks]
	opens  atomic.Int32
	closes atomic.Int32
}

func newQueueSource() *queueSource {
	return &queueSource{results: make(chan readResult, 10)}
}

func (s *queueSource) Open(context.Context) (driver.Reader, error) {
	s.opens.Add(1)
	if s.openErr != nil {
		return nil, s.openErr
	}
	return s, nil
}

func (s *queueSource) Start(clocks framer.PickedClocks) { s.clocks.Store(&clocks) }

func (s *queueSource) Read(ctx context.Context) (driver.Batch, error) {
	select {
	case <-ctx.Done():
		return driver.Batch{}, ctx.Err()
	case r := <-s.results:
		if r.heldUntilStop {
			<-ctx.Done()
		}
		var (
			b      driver.Batch
			clocks = *s.clocks.Load()
		)
		if r.frame != nil {
			b.Frame = r.frame(clocks)
		}
		for _, key := range r.ended {
			b.EndDomains = append(b.EndDomains, clocks[key])
		}
		return b, r.err
	}
}

func (s *queueSource) Close() error {
	s.closes.Add(1)
	return nil
}

// secondsOf returns a frame that holds a float32 sample of key at each of seconds, with
// its second as its value and its time under clocks.
func secondsOf(
	clocks framer.PickedClocks,
	key channel.Key,
	seconds ...telem.TimeStamp,
) framer.Frame {
	values := make([]float32, len(seconds))
	for i, s := range seconds {
		values[i] = float32(s)
	}
	return frame.NewMulti(channel.Keys{clocks[key], key}, []telem.Series{
		telem.NewSeriesSecondsTSV(seconds...),
		telem.NewSeries(values),
	})
}

var _ = Describe("ReadTask", func() {
	var (
		t      task.Task
		src    *queueSource
		dataCh channel.Channel
	)
	create := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}

	BeforeEach(func(ctx SpecContext) {
		t = task.Task{Key: uuid.New(), Name: "read-task-test", Type: "mock"}
		createTask(ctx, t)
		src = newQueueSource()
		dataCh = create(ctx)
	})

	openWithBreaker := func(brk breaker.Config) *driver.ReadTask {
		GinkgoHelper()
		rt := MustSucceed(driver.NewReadTask(driver.ReadTaskConfig{
			Source: src,
			DB:     db, Status: statusSvc,
			Framer:   framerSvc,
			Channel:  channelSvc,
			Channels: channel.Keys{dataCh.Key()},
			Task:     t,
			Breaker:  brk,
		}))
		DeferCleanup(func(ctx SpecContext) { Expect(rt.Stop(ctx)).To(Succeed()) })
		StartRun(rt.Run)
		return rt
	}

	open := func(maxRetries int) *driver.ReadTask {
		GinkgoHelper()
		return openWithBreaker(breaker.Config{
			BaseInterval: time.Millisecond,
			MaxRetries:   maxRetries,
		})
	}

	retrieve := func(ctx context.Context) task.Status {
		GinkgoHelper()
		return retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
	}

	// name formats ch as a task status names it.
	name := func(ch channel.Channel) string { return fmt.Sprintf("%q", ch.Name) }

	// written returns every sample committed to ch.
	written := func(
		ctx context.Context,
		fs *framer.Service,
		ch channel.Channel,
	) telem.Series {
		GinkgoHelper()
		iter := MustSucceed(fs.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   []channel.Key{ch.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(iter.Close()).To(Succeed()) }()
		Expect(iter.SeekFirst()).To(BeTrue())
		all := telem.Series{DataType: ch.DataType}
		for iter.Next(iterator.AutoSpan) {
			all.Data = append(all.Data, DataOf(iter.Value().Get(ch.Key()))...)
		}
		return all
	}

	samples := func(seconds ...telem.TimeStamp) readResult {
		return readResult{frame: func(clocks framer.PickedClocks) framer.Frame {
			return secondsOf(clocks, dataCh.Key(), seconds...)
		}}
	}

	DescribeTable("Batch.Empty",
		func(b func() driver.Batch, expected bool) {
			Expect(b().Empty()).To(Equal(expected))
		},
		Entry("no frame and no domains", func() driver.Batch {
			return driver.Batch{}
		}, true),
		Entry("a frame", func() driver.Batch {
			return driver.Batch{
				Frame: frame.NewUnary(dataCh.Key(), telem.NewSeriesV[float32](1)),
			}
		}, false),
		Entry("domains to end", func() driver.Batch {
			return driver.Batch{EndDomains: channel.Keys{dataCh.Key()}}
		}, false),
		Entry("a frame and domains to end", func() driver.Batch {
			return driver.Batch{
				Frame:      frame.NewUnary(dataCh.Key(), telem.NewSeriesV[float32](1)),
				EndDomains: channel.Keys{dataCh.Key()},
			}
		}, false),
	)

	Describe("NewReadTask", func() {
		It("Should reject a configuration with no source", func() {
			Expect(driver.NewReadTask(driver.ReadTaskConfig{
				Channel:  channelSvc,
				DB:       db,
				Status:   statusSvc,
				Framer:   framerSvc,
				Channels: channel.Keys{dataCh.Key()},
				Task:     t,
			})).Error().To(MatchError(ContainSubstring("source: must be non-nil")))
		})
		It("Should reject a task with no key", func() {
			Expect(driver.NewReadTask(driver.ReadTaskConfig{
				Channel: channelSvc,
				Source:  src,
				DB:      db, Status: statusSvc,
				Framer:   framerSvc,
				Channels: channel.Keys{dataCh.Key()},
			})).Error().To(MatchError(ContainSubstring("task: must have a key")))
		})
		It("Should reject a breaker whose base interval exceeds its maximum", func() {
			Expect(driver.NewReadTask(driver.ReadTaskConfig{
				Channel: channelSvc,
				Source:  src,
				DB:      db, Status: statusSvc,
				Framer:   framerSvc,
				Channels: channel.Keys{dataCh.Key()},
				Task:     t,
				Breaker:  breaker.Config{BaseInterval: time.Hour},
			})).Error().To(MatchError(ContainSubstring(
				"max_interval: must be zero or at least base_interval",
			)))
		})
	})

	Describe("Exec", func() {
		It("Should write the frames of the source between a start and a stop",
			func(ctx SpecContext) {
				rt := open(breaker.InfiniteRetries)
				Expect(rt.Exec(ctx, task.Command{Type: "start", Key: "cmd-1"})).
					To(Succeed())
				started := retrieve(ctx)
				Expect(started.Variant).To(Equal(status.VariantSuccess))
				Expect(started.Message).To(Equal("Started task"))
				Expect(started.Details.Running).To(BeTrue())
				Expect(started.Details.Cmd).To(Equal("cmd-1"))

				src.results <- samples(1, 2)
				src.results <- readResult{}
				src.results <- samples(3)
				Eventually(src.results).Should(BeEmpty())

				Expect(rt.Exec(ctx, task.Command{Type: "stop", Key: "cmd-2"})).
					To(Succeed())
				stopped := retrieve(ctx)
				Expect(stopped.Message).To(Equal("Stopped task"))
				Expect(stopped.Details.Running).To(BeFalse())
				Expect(stopped.Details.Cmd).To(Equal("cmd-2"))
				Expect(src.closes.Load()).To(BeEquivalentTo(1))
				Expect(written(ctx, framerSvc, dataCh)).
					To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 2, 3)))
			},
		)

		It("Should control its channels as the task", func(ctx SpecContext) {
			rt := open(breaker.InfiniteRetries)
			Expect(rt.Exec(ctx, task.Command{Type: "start"})).To(Succeed())
			Eventually(node.Framer.ControlStates).Should(ContainElement(SatisfyAll(
				HaveField("Resource", dataCh.Key()),
				HaveField("Subject.Name", t.Name),
				HaveField("Subject.Source", framer.SubjectReference(t.ResourceID())),
			)))
		})

		It("Should write a frame that the source returns during a stop",
			func(ctx SpecContext) {
				rt := open(breaker.InfiniteRetries)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				held := samples(1, 2)
				held.heldUntilStop = true
				src.results <- held
				Eventually(src.results).Should(BeEmpty())
				Expect(rt.Stop(ctx)).To(Succeed())
				Expect(written(ctx, framerSvc, dataCh)).
					To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 2)))
			},
		)

		// openGroups opens a task whose channels a and b each take their own time.
		openGroups := func(ctx SpecContext, a, b channel.Key) *driver.ReadTask {
			GinkgoHelper()
			rt := MustSucceed(driver.NewReadTask(driver.ReadTaskConfig{
				Channel:    channelSvc,
				Source:     src,
				DB:         db,
				Status:     statusSvc,
				Framer:     framerSvc,
				Channels:   channel.Keys{a, b},
				TimeGroups: []channel.Keys{{a}, {b}},
				Task:       t,
			}))
			DeferCleanup(func(ctx SpecContext) { Expect(rt.Stop(ctx)).To(Succeed()) })
			StartRun(rt.Run)
			Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
			return rt
		}

		It("Should write a frame whose second group starts before its first", func(
			ctx SpecContext,
		) {
			second := create(ctx)
			a, b := dataCh.Key(), second.Key()
			rt := openGroups(ctx, a, b)
			src.results <- readResult{
				frame: func(clocks framer.PickedClocks) framer.Frame {
					return secondsOf(clocks, a, 5, 6).
						Extend(secondsOf(clocks, b, 3))
				},
				ended: channel.Keys{a},
			}
			Eventually(src.results).Should(BeEmpty())
			Expect(rt.Stop(ctx)).To(Succeed())
			clocks := *src.clocks.Load()
			Expect(clocks).To(HaveLen(2))
			Expect(clocks[a]).ToNot(Equal(clocks[b]))
			Expect(written(ctx, framerSvc, dataCh)).
				To(MatchWrittenSeries(telem.NewSeriesV[float32](5, 6)))
			Expect(written(ctx, framerSvc, second)).
				To(MatchWrittenSeries(telem.NewSeriesV[float32](3)))
			Expect(driver.LastStored(ctx, framerSvc, a)).To(Equal(6 * telem.SecondTS))
			Expect(driver.LastStored(ctx, framerSvc, b)).To(Equal(3 * telem.SecondTS))
		})

		It("Should write a group that starts inside the stored data of another group",
			func(ctx SpecContext) {
				behind := create(ctx)
				a, b := dataCh.Key(), behind.Key()
				stored := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{a},
					Start:          telem.SecondTS,
					ControlSubject: testSubject,
				}))
				Expect(stored.Write(secondsOf(stored.Clocks(), a, 1, 10))).To(BeTrue())
				Expect(stored.Close()).To(Succeed())
				rt := openGroups(ctx, a, b)
				src.results <- readResult{
					frame: func(clocks framer.PickedClocks) framer.Frame {
						return secondsOf(clocks, a, 20, 21).
							Extend(secondsOf(clocks, b, 5, 6))
					},
				}
				Eventually(src.results).Should(BeEmpty())
				Expect(rt.Stop(ctx)).To(Succeed())
				Expect(written(ctx, framerSvc, dataCh)).
					To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 10, 20, 21)))
				Expect(written(ctx, framerSvc, behind)).
					To(MatchWrittenSeries(telem.NewSeriesV[float32](5, 6)))
			},
		)

		DescribeTable(
			"Should end domains after it writes the frame of their batch",
			func(ctx SpecContext, results func() []readResult) {
				rt := open(0)
				DeferCleanup(
					func(ctx SpecContext) { Expect(rt.Stop(ctx)).To(Succeed()) },
				)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				for _, r := range results() {
					src.results <- r
				}
				Eventually(src.results).Should(BeEmpty())
				Expect(rt.Stop(ctx)).To(Succeed())
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:              channel.Keys{dataCh.Key()},
					Start:             5 * telem.SecondTS,
					Mode:              framer.WriterModePersistOnly,
					ErrOnUnauthorized: new(true),
					ControlSubject:    testSubject,
				}))
				Expect(w.Write(secondsOf(w.Clocks(), dataCh.Key(), 5))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Expect(written(ctx, framerSvc, dataCh)).To(
					MatchWrittenSeries(telem.NewSeriesV[float32](1, 5, 10)),
				)
			},
			Entry("in a batch with a frame", func() []readResult {
				first := samples(1)
				first.ended = channel.Keys{dataCh.Key()}
				return []readResult{first, samples(10)}
			}),
			Entry("in a batch with no frame", func() []readResult {
				end := readResult{ended: channel.Keys{dataCh.Key()}}
				return []readResult{samples(1), end, samples(10)}
			}),
		)

		It("Should answer a start for a running task without a second source open",
			func(ctx SpecContext) {
				rt := open(breaker.InfiniteRetries)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				Expect(rt.Exec(ctx, task.Command{Type: "start", Key: "cmd-3"})).
					To(Succeed())
				Expect(src.opens.Load()).To(BeEquivalentTo(1))
				stat := retrieve(ctx)
				Expect(stat.Details.Cmd).To(Equal("cmd-3"))
				Expect(stat.Details.Running).To(BeTrue())
			},
		)

		It("Should answer a stop for a stopped task", func(ctx SpecContext) {
			rt := open(breaker.InfiniteRetries)
			Expect(rt.Exec(ctx, task.Command{Type: "stop", Key: "cmd-4"})).
				To(Succeed())
			stat := retrieve(ctx)
			Expect(stat.Details.Cmd).To(Equal("cmd-4"))
			Expect(stat.Details.Running).To(BeFalse())
			Expect(src.closes.Load()).To(BeZero())
		})

		DescribeTable("Should answer the start with the error of a source that fails "+
			"to open",
			func(ctx SpecContext, openErr error, description string) {
				src.openErr = openErr
				rt := open(breaker.InfiniteRetries)
				Expect(rt.Exec(ctx, task.Command{Type: "start", Key: "cmd-5"})).
					To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Description).To(Equal(description))
				Expect(stat.Details.Cmd).To(Equal("cmd-5"))
				Expect(stat.Details.Running).To(BeFalse())
			},
			Entry("the text of an error",
				errors.New("broker refused the connection"),
				"broker refused the connection",
			),
			Entry("the description of a Failure",
				driver.Failure{
					Message:     "Invalid broker settings",
					Description: "The port must be 1 to 65535. Edit the broker settings.",
				},
				"The port must be 1 to 65535. Edit the broker settings.",
			),
		)

		It("Should reject a command it does not support", func(ctx SpecContext) {
			rt := open(breaker.InfiniteRetries)
			Expect(rt.Exec(ctx, task.Command{Type: "tare"})).
				To(MatchError(driver.ErrUnsupportedCommand))
		})
	})

	Describe("Stop", func() {
		It("Should write no status when stopped", func(ctx SpecContext) {
			rt := open(breaker.InfiniteRetries)
			Expect(rt.Start(ctx, "cmd-6")).To(Succeed())
			Expect(rt.Stop(ctx)).To(Succeed())
			Expect(src.closes.Load()).To(BeEquivalentTo(1))
			stat := retrieve(ctx)
			Expect(stat.Message).To(Equal("Started task"))
		})

		It("Should write the last frame when it comes with a warning", func(
			ctx SpecContext,
		) {
			rt := open(breaker.InfiniteRetries)
			Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
			held := samples(1, 2)
			held.heldUntilStop = true
			held.err = errors.Mark(
				errors.New("dropped 4 messages"), driver.ErrDegraded,
			)
			src.results <- held
			Eventually(src.results).Should(BeEmpty())
			Expect(rt.Stop(ctx)).To(Succeed())
			Expect(written(ctx, framerSvc, dataCh)).
				To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 2)))
		})
	})

	Describe("Note", func() {
		It("Should show the note after each read", func(ctx SpecContext) {
			notes := make(chan string, 2)
			rt := MustSucceed(driver.NewReadTask(driver.ReadTaskConfig{
				Source: src,
				DB:     db, Status: statusSvc,
				Framer:   framerSvc,
				Channel:  channelSvc,
				Channels: channel.Keys{dataCh.Key()},
				Task:     t,
				Note:     func() string { return <-notes },
			}))
			DeferCleanup(func(ctx SpecContext) { Expect(rt.Stop(ctx)).To(Succeed()) })
			StartRun(rt.Run)
			Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
			description := func() string { return retrieve(ctx).Description }
			notes <- "Waiting for a value."
			src.results <- samples(1)
			Eventually(description).Should(Equal("Waiting for a value."))
			notes <- ""
			src.results <- samples(2)
			Eventually(description).Should(BeEmpty())
		})
	})

	Describe("Scaler", func() {
		var (
			scaler    *scale.Scaler
			converter *scale.Converter
			rt        *driver.ReadTask
		)
		BeforeEach(func(ctx SpecContext) {
			// The scale has a slope of 125.
			key := MustSucceed(scaletestutil.Create(ctx, db, scales, ""))
			scaler = MustSucceed(scales.NewScaler(ctx, db, []scale.Key{key}))
			converter = MustSucceed(scaler.Converter(key, "PT", telem.Int8T))
			rt = MustSucceed(driver.NewReadTask(driver.ReadTaskConfig{
				Source: src,
				DB:     db, Status: statusSvc,
				Framer:   framerSvc,
				Channel:  channelSvc,
				Channels: channel.Keys{dataCh.Key()},
				Task:     t,
				Scaler:   scaler,
			}))
			DeferCleanup(func(ctx SpecContext) { Expect(rt.Stop(ctx)).To(Succeed()) })
			StartRun(rt.Run)
		})
		expectMessage := func(ctx context.Context, message string) {
			GinkgoHelper()
			Eventually(func(g Gomega) {
				stat := retrieve(ctx)
				g.Expect(stat.Variant).To(Equal(status.VariantWarning))
				g.Expect(stat.Message).To(Equal(message))
				g.Expect(stat.Details.Running).To(BeTrue())
			}).Should(Succeed())
		}
		const lossy, misfit = "Scaled values lose their fraction",
			"Scaled values do not fit"

		It("Should show the warning of the scaler from the start of each run", func(
			ctx SpecContext,
		) {
			Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
			expectMessage(ctx, lossy)
			converter.Convert(telem.NewSeriesV(10.0).Data)
			src.results <- samples(1)
			expectMessage(ctx, misfit)
			src.results <- samples(2)
			Eventually(src.results).Should(BeEmpty())
			expectMessage(ctx, misfit)
			Expect(rt.Stop(ctx)).To(Succeed())
			Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
			expectMessage(ctx, lossy)
		})

		It("Should hide the warning of the scaler behind one of the source", func(
			ctx SpecContext,
		) {
			Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
			degraded := samples(1)
			degraded.err = errors.Mark(errors.New("dropped 4"), driver.ErrDegraded)
			src.results <- degraded
			expectMessage(ctx, "Failed to read some data")
			src.results <- samples(2)
			expectMessage(ctx, lossy)
		})
	})

	Describe("Source errors", func() {
		It("Should warn on a temporary error and recover on the next read",
			func(ctx SpecContext) {
				rt := open(breaker.InfiniteRetries)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				src.results <- readResult{
					err: errors.Mark(
						errors.New("broker connection lost"), driver.ErrTemporary,
					),
				}
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Failed to read data"))
					g.Expect(stat.Description).To(Equal("broker connection lost"))
					g.Expect(stat.Details.Running).To(BeTrue())
				}).Should(Succeed())
				src.results <- readResult{}
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantSuccess))
					g.Expect(stat.Message).To(Equal("Started task"))
				}).Should(Succeed())
			},
		)

		It("Should warn on a degraded read and still write its frame",
			func(ctx SpecContext) {
				rt := open(breaker.InfiniteRetries)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				degraded := samples(1)
				degraded.err = errors.Mark(
					errors.New("dropped 4 messages"), driver.ErrDegraded,
				)
				src.results <- degraded
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Failed to read some data"))
					g.Expect(stat.Description).To(Equal("dropped 4 messages"))
					g.Expect(stat.Details.Running).To(BeTrue())
				}).Should(Succeed())
				src.results <- samples(2)
				Eventually(func(g Gomega) {
					g.Expect(retrieve(ctx).Variant).To(Equal(status.VariantSuccess))
				}).Should(Succeed())
				Expect(rt.Stop(ctx)).To(Succeed())
				Expect(written(ctx, framerSvc, dataCh)).
					To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 2)))
			},
		)

		It("Should stop without an error while it waits out a temporary error",
			func(ctx SpecContext) {
				rt := openWithBreaker(breaker.Config{
					BaseInterval: time.Hour,
					MaxInterval:  time.Hour,
					MaxRetries:   breaker.InfiniteRetries,
				})
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				src.results <- readResult{
					err: errors.Mark(
						errors.New("broker connection lost"), driver.ErrTemporary,
					),
				}
				Eventually(func() status.Variant { return retrieve(ctx).Variant }).
					Should(Equal(status.VariantWarning))
				Expect(rt.Exec(ctx, task.Command{Type: "stop", Key: "cmd-stop"})).
					To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Details.Running).To(BeFalse())
			},
		)

		It("Should stop when temporary errors exceed the retry limit",
			func(ctx SpecContext) {
				rt := open(1)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				lost := errors.Mark(
					errors.New("broker connection lost"), driver.ErrTemporary,
				)
				src.results <- readResult{err: lost}
				src.results <- readResult{err: lost}
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to run task"))
					g.Expect(stat.Description).To(Equal("broker connection lost"))
					g.Expect(stat.Details.Running).To(BeFalse())
				}).Should(Succeed())
				Expect(src.closes.Load()).To(BeEquivalentTo(1))
			},
		)

		It("Should stop on any other error and start again on command",
			func(ctx SpecContext) {
				rt := open(breaker.InfiniteRetries)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				src.results <- readResult{err: errors.New("payload decoder failed")}
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to run task"))
					g.Expect(stat.Description).To(Equal("payload decoder failed"))
					g.Expect(stat.Details.Running).To(BeFalse())
					g.Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
				}).Should(Succeed())
				Eventually(src.closes.Load).Should(BeEquivalentTo(1))

				Expect(rt.Exec(ctx, task.Command{Type: "start", Key: "cmd-7"})).
					To(Succeed())
				Expect(src.opens.Load()).To(BeEquivalentTo(2))
				Expect(retrieve(ctx).Details.Running).To(BeTrue())
			},
		)

		It("Should stop while the source waits when the Core rejects a frame",
			func(ctx SpecContext) {
				rt := open(breaker.InfiniteRetries)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				src.results <- readResult{
					frame: func(framer.PickedClocks) framer.Frame {
						return frame.NewUnary(
							dataCh.Key(),
							telem.NewSeriesV[float32](1),
						)
					},
				}
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to run task"))
					g.Expect(stat.Description).To(Equal(fmt.Sprintf(
						"channel %s: has no time in the write. Add \"time\", or "+
							"open the writer with arrival_timed.",
						name(dataCh),
					)))
					g.Expect(stat.Details.Running).To(BeFalse())
				}).Should(Succeed())
				Eventually(src.closes.Load).Should(BeEquivalentTo(1))
			},
		)

		It("Should stop while the source waits when a frame has the wrong data type",
			func(ctx SpecContext) {
				rt := open(breaker.InfiniteRetries)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				src.results <- readResult{
					frame: func(clocks framer.PickedClocks) framer.Frame {
						return frame.NewMulti(
							channel.Keys{clocks[dataCh.Key()], dataCh.Key()},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(1),
								telem.NewSeriesV[int32](1),
							},
						)
					},
				}
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to run task"))
					g.Expect(stat.Description).To(Equal(fmt.Sprintf(
						"channel %s: expected data type float32, got int32",
						name(dataCh),
					)))
					g.Expect(stat.Details.Running).To(BeFalse())
				}).Should(Succeed())
				Eventually(src.closes.Load).Should(BeEquivalentTo(1))
			},
		)
	})
})

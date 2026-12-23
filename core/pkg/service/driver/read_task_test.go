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
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

type readResult struct {
	err           error
	frame         framer.Frame
	endDomains    channel.Keys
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
		return driver.Batch{Frame: r.frame, EndDomains: r.endDomains}, r.err
	}
}

func (s *queueSource) Close() error {
	s.closes.Add(1)
	return nil
}

var _ = Describe("ReadTask", func() {
	var (
		t      task.Task
		src    *queueSource
		idxCh  channel.Channel
		dataCh channel.Channel
	)

	BeforeEach(func(ctx SpecContext) {
		t = task.Task{Key: uuid.New(), Name: "read-task-test", Type: "mock"}
		createTask(ctx, t)
		src = newQueueSource()
		idxCh = channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &idxCh)
		})).To(Succeed())
		dataCh = channel.Channel{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			LocalIndex: idxCh.LocalKey,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &dataCh)
		})).To(Succeed())
	})

	openWithBreaker := func(brk breaker.Config) *driver.ReadTask {
		GinkgoHelper()
		rt := MustSucceed(driver.NewReadTask(driver.ReadTaskConfig{
			Source: src,
			DB:     db, Status: statusSvc,
			Framer:   framerSvc,
			Channel:  channelSvc,
			Channels: channel.Keys{idxCh.Key(), dataCh.Key()},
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
		values := make([]float32, len(seconds))
		for i, s := range seconds {
			values[i] = float32(s)
		}
		return readResult{frame: frame.NewMulti(
			[]channel.Key{idxCh.Key(), dataCh.Key()},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeriesV(values...),
			},
		)}
	}

	DescribeTable("Batch.Empty",
		func(b func() driver.Batch, expected bool) {
			Expect(b().Empty()).To(Equal(expected))
		},
		Entry("no frame and no domains", func() driver.Batch {
			return driver.Batch{}
		}, true),
		Entry("a frame", func() driver.Batch {
			return driver.Batch{Frame: samples(1).frame}
		}, false),
		Entry("domains to end", func() driver.Batch {
			return driver.Batch{EndDomains: channel.Keys{idxCh.Key()}}
		}, false),
		Entry("a frame and domains to end", func() driver.Batch {
			return driver.Batch{
				Frame:      samples(1).frame,
				EndDomains: channel.Keys{idxCh.Key()},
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
				Channels: channel.Keys{idxCh.Key()},
				Task:     t,
			})).Error().To(MatchError(ContainSubstring("source: must be non-nil")))
		})
		It("Should reject a task with no key", func() {
			Expect(driver.NewReadTask(driver.ReadTaskConfig{
				Channel: channelSvc,
				Source:  src,
				DB:      db, Status: statusSvc,
				Framer:   framerSvc,
				Channels: channel.Keys{idxCh.Key()},
			})).Error().To(MatchError(ContainSubstring("task: must have a key")))
		})
		It("Should reject a breaker whose base interval exceeds its maximum", func() {
			Expect(driver.NewReadTask(driver.ReadTaskConfig{
				Channel: channelSvc,
				Source:  src,
				DB:      db, Status: statusSvc,
				Framer:   framerSvc,
				Channels: channel.Keys{idxCh.Key()},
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

		It("Should write a first frame whose second index starts before its first",
			func(ctx SpecContext) {
				earlyIdx := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &earlyIdx)
				})).To(Succeed())
				earlyData := channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					LocalIndex: earlyIdx.LocalKey,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &earlyData)
				})).To(Succeed())
				keys := channel.Keys{
					idxCh.Key(), dataCh.Key(), earlyIdx.Key(), earlyData.Key(),
				}
				rt := MustSucceed(driver.NewReadTask(driver.ReadTaskConfig{
					Channel:  channelSvc,
					Source:   src,
					DB:       db,
					Status:   statusSvc,
					Framer:   framerSvc,
					Channels: keys,
					Task:     t,
				}))
				DeferCleanup(
					func(ctx SpecContext) { Expect(rt.Stop(ctx)).To(Succeed()) },
				)
				StartRun(rt.Run)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				src.results <- readResult{frame: frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(5, 6),
					telem.NewSeriesV[float32](5, 6),
					telem.NewSeriesSecondsTSV(1, 2),
					telem.NewSeriesV[float32](1, 2),
				})}
				Eventually(src.results).Should(BeEmpty())
				Expect(rt.Stop(ctx)).To(Succeed())
				Expect(written(ctx, framerSvc, dataCh)).
					To(MatchWrittenSeries(telem.NewSeriesV[float32](5, 6)))
				Expect(written(ctx, framerSvc, earlyData)).
					To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 2)))
			},
		)

		It("Should write stored channels with no index beside an index", func(
			ctx SpecContext,
		) {
			bare := make([]channel.Channel, 2)
			for i := range bare {
				bare[i] = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &bare[i])
				})).To(Succeed())
			}
			a, b := bare[0].Key(), bare[1].Key()
			rt := MustSucceed(driver.NewReadTask(driver.ReadTaskConfig{
				Channel:    channelSvc,
				Source:     src,
				DB:         db,
				Status:     statusSvc,
				Framer:     framerSvc,
				Channels:   channel.Keys{idxCh.Key(), dataCh.Key(), a, b},
				TimeGroups: []channel.Keys{{a}, {b}},
				Task:       t,
			}))
			DeferCleanup(func(ctx SpecContext) { Expect(rt.Stop(ctx)).To(Succeed()) })
			StartRun(rt.Run)
			Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
			Eventually(src.clocks.Load).ShouldNot(BeNil())
			clocks := *src.clocks.Load()
			Expect(clocks).To(HaveLen(2))
			src.results <- samples(1, 2)
			src.results <- readResult{
				frame: frame.NewMulti(
					channel.Keys{clocks[a], a, clocks[b], b},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(5, 6),
						telem.NewSeriesV[float32](5, 6),
						telem.NewSeriesSecondsTSV(3),
						telem.NewSeriesV[float32](3),
					},
				),
				endDomains: channel.Keys{clocks[a]},
			}
			Eventually(src.results).Should(BeEmpty())
			Expect(rt.Stop(ctx)).To(Succeed())
			Expect(written(ctx, framerSvc, dataCh)).
				To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 2)))
			Expect(written(ctx, framerSvc, bare[0])).
				To(MatchWrittenSeries(telem.NewSeriesV[float32](5, 6)))
			Expect(written(ctx, framerSvc, bare[1])).
				To(MatchWrittenSeries(telem.NewSeriesV[float32](3)))
			Expect(driver.LastStored(ctx, framerSvc, a)).To(Equal(6 * telem.SecondTS))
			Expect(driver.LastStored(ctx, framerSvc, b)).To(Equal(3 * telem.SecondTS))
		})

		It("Should write an index that starts inside the stored data of another index",
			func(ctx SpecContext) {
				behindIdx := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &behindIdx)
				})).To(Succeed())
				behindData := channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					LocalIndex: behindIdx.LocalKey,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &behindData)
				})).To(Succeed())
				stored := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{idxCh.Key(), dataCh.Key()},
					Start:          telem.SecondTS,
					ControlSubject: testSubject,
				}))
				Expect(stored.Write(samples(1, 10).frame)).To(BeTrue())
				Expect(stored.Close()).To(Succeed())
				keys := channel.Keys{
					idxCh.Key(), dataCh.Key(), behindIdx.Key(), behindData.Key(),
				}
				rt := MustSucceed(driver.NewReadTask(driver.ReadTaskConfig{
					Channel:  channelSvc,
					Source:   src,
					DB:       db,
					Status:   statusSvc,
					Framer:   framerSvc,
					Channels: keys,
					Task:     t,
				}))
				DeferCleanup(
					func(ctx SpecContext) { Expect(rt.Stop(ctx)).To(Succeed()) },
				)
				StartRun(rt.Run)
				Expect(rt.Start(ctx, driver.NoCommand)).To(Succeed())
				src.results <- readResult{frame: frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(20, 21),
					telem.NewSeriesV[float32](20, 21),
					telem.NewSeriesSecondsTSV(5, 6),
					telem.NewSeriesV[float32](5, 6),
				})}
				Eventually(src.results).Should(BeEmpty())
				Expect(rt.Stop(ctx)).To(Succeed())
				Expect(written(ctx, framerSvc, dataCh)).
					To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 10, 20, 21)))
				Expect(written(ctx, framerSvc, behindData)).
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
					Keys:              channel.Keys{idxCh.Key(), dataCh.Key()},
					Start:             5 * telem.SecondTS,
					Mode:              framer.WriterModePersistOnly,
					ErrOnUnauthorized: new(true),
					ControlSubject:    testSubject,
				}))
				Expect(w.Write(samples(5).frame)).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Expect(written(ctx, framerSvc, dataCh)).To(
					MatchWrittenSeries(telem.NewSeriesV[float32](1, 5, 10)),
				)
			},
			Entry("in a batch with a frame", func() []readResult {
				first := samples(1)
				first.endDomains = channel.Keys{idxCh.Key()}
				return []readResult{first, samples(10)}
			}),
			Entry("in a batch with no frame", func() []readResult {
				end := readResult{endDomains: channel.Keys{idxCh.Key()}}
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
				// A frame that writes the index without its data channel is invalid.
				src.results <- readResult{frame: frame.NewUnary(
					idxCh.Key(), telem.NewSeriesSecondsTSV(1),
				)}
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to run task"))
					g.Expect(stat.Description).To(Equal(fmt.Sprintf(
						"channel %s: frame must have exactly one series for each "+
							"data channel of the index: channel %s: frame has no "+
							"series for the channel: validation error",
						name(idxCh), name(dataCh),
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
				src.results <- readResult{frame: frame.NewMulti(
					[]channel.Key{idxCh.Key(), dataCh.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1),
						telem.NewSeriesV[int32](1),
					},
				)}
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to run task"))
					g.Expect(stat.Description).To(Equal(fmt.Sprintf(
						"channel %s: expected data type float32, got int32: "+
							"validation error",
						name(dataCh),
					)))
					g.Expect(stat.Details.Running).To(BeFalse())
				}).Should(Succeed())
				Eventually(src.closes.Load).Should(BeEquivalentTo(1))
			},
		)
	})
})

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"
	"fmt"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Delete", Ordered, ContinueOnFailure, func() {
	var (
		node testutil.Node
		db   *gorp.DB
		svc  *channel.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node = testutil.NewNode(ctx)
		db = node.DB
		svc = openService(ctx, node)
		// Each commit's delivery waits for the one before it while a reader observes.
		DeferCleanup(db.Observe().OnChange(func(context.Context, gorp.Commit) {}))
	})
	write := func(ctx context.Context, f func(channel.Writer) error) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error { return f(svc.NewWriter(tx)) })
	}
	deleteKey := func(ctx context.Context, key channel.Key) error {
		return write(ctx, func(w channel.Writer) error {
			return w.Delete(ctx, key, false)
		})
	}
	// createWithSamples creates a channel and writes the samples 1 to 3 to it, since a
	// stored channel is in Cesium only through its data.
	createWithSamples := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := createTyped(ctx, db, svc, telem.Float64T)
		writeSamples(ctx, node.Storage.TS, ch.Key())
		return ch
	}
	createVirtual := func(ctx context.Context) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:     UniqueChannelName(),
			DataType: telem.Int64T,
			Virtual:  true,
		}
		Create(ctx, db, svc, &ch)
		return ch
	}
	create := func(ctx context.Context, virtual bool) channel.Channel {
		GinkgoHelper()
		if virtual {
			return createVirtual(ctx)
		}
		return createTyped(ctx, db, svc, telem.Float64T)
	}
	declare := func(ctx context.Context, virtual bool) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:     UniqueChannelName(),
			DataType: telem.Int64T,
			Virtual:  virtual,
		}
		Expect(write(ctx, func(w channel.Writer) error {
			return w.Declare(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// recorded returns the keys of keys whose channel has a record.
	recorded := func(ctx context.Context, keys channel.Keys) channel.Keys {
		GinkgoHelper()
		var found []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			SkipMissingKeys().
			Entries(&found).
			Exec(ctx, db)).To(Succeed())
		return channel.KeysFromChannels(found)
	}
	expectKept := func(ctx context.Context, keys ...channel.Key) {
		GinkgoHelper()
		Expect(recorded(ctx, keys)).To(ConsistOf(keys))
	}
	expectDeleted := func(ctx context.Context, keys ...channel.Key) {
		GinkgoHelper()
		Expect(recorded(ctx, keys)).To(BeEmpty())
	}
	expectSamples := func(ctx context.Context, key channel.Key) {
		GinkgoHelper()
		fr := MustSucceed(node.Storage.TS.Read(ctx, telem.TimeRangeMax, uint32(key)))
		Expect(fr.Get(uint32(key)).Series).To(HaveLen(1))
		Expect(fr.Get(uint32(key)).Series[0]).To(MatchSeriesDataV(1.0, 2.0, 3.0))
	}
	open := func(ctx context.Context, ch channel.Channel) (*framer.Writer, error) {
		return node.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: testSubject,
			Keys:           channel.Keys{ch.Key()},
			Start:          20 * telem.SecondTS,
			ArrivalTimed:   new(!ch.Virtual),
		})
	}
	// hold opens a writer on ch that closes on release, or when the spec ends, so a
	// failed spec leaves no channel held.
	hold := func(ctx context.Context, ch channel.Channel) (release func()) {
		GinkgoHelper()
		w := MustSucceed(open(ctx, ch))
		release = sync.OnceFunc(func() { Expect(w.Close()).To(Succeed()) })
		DeferCleanup(release)
		return release
	}
	// openAsync opens and closes a writer on ch in the background. The returned channel
	// receives the error of the open or the close.
	openAsync := func(ctx context.Context, ch channel.Channel) <-chan error {
		return async(func() error {
			w, err := open(context.WithoutCancel(ctx), ch)
			if err != nil {
				return err
			}
			return w.Close()
		})
	}
	heldError := func(key channel.Key) OmegaMatcher {
		return SatisfyAll(MatchError(cesium.ErrOpen), MatchError(fmt.Sprintf(
			"channel <%d>: there are 1 unclosed writers/iterators accessing it: %v",
			key,
			cesium.ErrOpen,
		)))
	}

	Describe("Records", func() {
		It("Should delete only exact names and not read a name as a pattern", func(
			ctx SpecContext,
		) {
			prefix := UniqueChannelName()
			chs := make([]channel.Channel, 3)
			for i, suffix := range []string{"_a", "_b", "_c"} {
				chs[i] = channel.Channel{
					Handle:     prefix + suffix,
					DataType: telem.Float32T,
					Virtual:  true,
				}
			}
			Expect(write(ctx, func(w channel.Writer) error {
				return w.CreateMany(ctx, &chs)
			})).To(Succeed())
			Expect(write(ctx, func(w channel.Writer) error {
				return w.DeleteManyByHandles(
					ctx,
					[]string{prefix + "_a", prefix + "_.*", prefix + "_c"},
					false,
				)
			})).To(Succeed())
			expectDeleted(ctx, chs[0].Key(), chs[2].Key())
			expectKept(ctx, chs[1].Key())
		})

		DescribeTable("Should succeed when the channels do not exist", func(
			ctx SpecContext,
			del func(context.Context, gorp.Tx) error,
		) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return del(ctx, tx)
			})).To(Succeed())
		},
			Entry("by key", func(ctx context.Context, tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Delete(ctx, distchannel.NewKey(1, 40000), false)
			}),
			Entry("planned", func(ctx context.Context, tx gorp.Tx) error {
				return Delete(
					ctx,
					svc,
					tx,
					distchannel.NewKey(1, 40001),
					distchannel.NewKey(1, 40002),
				)
			}),
			Entry("by name", func(ctx context.Context, tx gorp.Tx) error {
				return svc.NewWriter(tx).DeleteManyByHandles(
					ctx,
					[]string{UniqueChannelName(), UniqueChannelName()},
					false,
				)
			}),
		)

		It("Should plan and delete channels that nothing holds", func(ctx SpecContext) {
			keys := MustSucceed(CreateVirtual(ctx, db, svc, 2))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				removed, effects := MustSucceed2(svc.PlanDelete(ctx, tx, keys))
				Expect(removed).To(ConsistOf(keys))
				Expect(effects.Restricts).To(BeEmpty())
				return svc.NewWriter(tx).DeletePlanned(ctx, removed, effects)
			})).To(Succeed())
			expectDeleted(ctx, keys...)
		})

		It("Should refuse a planned delete while a restrict holder still exists", func(
			ctx SpecContext,
		) {
			ch := createVirtual(ctx)
			restricted := restrict(ctx, db, ch.Key())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				removed, effects := MustSucceed2(
					svc.PlanDelete(ctx, tx, channel.Keys{ch.Key()}),
				)
				Expect(effects.Restricts).To(HaveLen(1))
				return svc.NewWriter(tx).DeletePlanned(ctx, removed, effects)
			})).To(MatchError(restricted))
			expectKept(ctx, ch.Key())
		})
	})

	Describe("Built-in channels", func() {
		refused := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("can't delete built-in channel")),
		)

		DescribeTable(
			"Should refuse to delete one, and delete no channel with it",
			func(
				ctx SpecContext,
				del func(context.Context, gorp.Tx, ...channel.Channel) error,
			) {
				other, builtin := createVirtual(ctx), declare(ctx, false)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return del(ctx, tx, other, builtin)
				})).To(refused)
				expectKept(ctx, other.Key(), builtin.Key())
			},
			Entry("by key", func(
				ctx context.Context, tx gorp.Tx, chs ...channel.Channel,
			) error {
				return deleteEach(ctx, svc.NewWriter(tx), chs...)
			}),
			Entry("by name", func(
				ctx context.Context, tx gorp.Tx, chs ...channel.Channel,
			) error {
				return deleteNames(ctx, svc.NewWriter(tx), chs...)
			}),
			Entry("planned", func(
				ctx context.Context, tx gorp.Tx, chs ...channel.Channel,
			) error {
				keys := channel.KeysFromChannels(chs)
				Expect(svc.PlanDelete(ctx, tx, keys)).Error().To(refused)
				return Delete(ctx, svc, tx, keys...)
			}),
		)

		It("Should delete one when allowBuiltin is true", func(ctx SpecContext) {
			builtin := declare(ctx, false)
			Expect(write(ctx, func(w channel.Writer) error {
				return w.Delete(ctx, builtin.Key(), true)
			})).To(Succeed())
			expectDeleted(ctx, builtin.Key())
		})
	})

	Describe("Storage", func() {
		It("Should keep the data of a delete that a built-in channel refuses, in a "+
			"transaction that commits", func(ctx SpecContext) {
			ch, builtin := createWithSamples(ctx), declare(ctx, false)
			other := channel.Channel{
				Handle:     UniqueChannelName(),
				DataType: telem.Float64T,
			}
			Expect(write(ctx, func(w channel.Writer) error {
				Expect(deleteNames(ctx, w, ch, builtin)).
					To(MatchError(validate.ErrValidation))
				return w.Create(ctx, &other)
			})).To(Succeed())
			Consistently(node.Storage.TS.Keys).Should(ContainElement(liveKey(ch.Key())))
			expectKept(ctx, ch.Key(), other.Key())
		})

		It("Should keep the data of a delete that a record restricts, in a "+
			"transaction that commits", func(ctx SpecContext) {
			ch := createWithSamples(ctx)
			restricted := restrict(ctx, db, ch.Key())
			Expect(write(ctx, func(w channel.Writer) error {
				Expect(w.Delete(ctx, ch.Key(), false)).To(MatchError(restricted))
				return nil
			})).To(Succeed())
			expectSamples(ctx, ch.Key())
		})

		It("Should fail an open iterator with the key of a channel at its next call "+
			"after the delete of the channel lands, and keep the data it read", func(
			ctx SpecContext,
		) {
			ch := createWithSamples(ctx)
			key := uint32(ch.Key())
			i := MustSucceed(node.Storage.TS.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{key},
			}))
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			read := i.Value().Get(key)
			Expect(read.Len()).To(BeEquivalentTo(3))
			Expect(deleteKey(ctx, ch.Key())).To(Succeed())
			expectDeleted(ctx, ch.Key())
			Eventually(node.Storage.TS.Keys).
				ShouldNot(ContainElement(liveKey(ch.Key())))
			Expect(i.SeekFirst(ctx)).To(BeFalse())
			Expect(i.Close()).To(SatisfyAll(
				MatchError(cesium.ErrChannelNotFound),
				MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", key))),
			))
			Expect(read.Series[0]).To(MatchSeriesDataV(1.0, 2.0, 3.0))
		})

		It("Should not block reads of records while removing data", func(
			ctx SpecContext,
		) {
			slow, fsys := failingStorage(ctx)
			slowSvc := openService(ctx, slow)
			ch := createTyped(ctx, slow.DB, slowSvc, telem.Float64T)
			writeSamples(ctx, slow.Storage.TS, ch.Key())
			removing, release := make(chan struct{}), make(chan struct{})
			DeferCleanup(sync.OnceFunc(func() { close(release) }))
			fsys.SetOptions(WithBeforeRemove(sync.OnceFunc(func() {
				close(removing)
				<-release
			})))
			deleted := async(func() error {
				return slow.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return slowSvc.NewWriter(tx).Delete(ctx, ch.Key(), true)
				})
			})
			Eventually(removing).Should(BeClosed())
			// The removal runs in the background once the delete commits.
			Eventually(deleted).Should(Receive(BeNil()))
			Eventually(async(func() bool {
				return MustSucceed(slowSvc.NewRetrieve().
					Where(channel.MatchKeys(ch.Key())).
					Exists(ctx, slow.DB))
			})).Should(Receive(BeFalse()))
		})
	})

	Describe("Writers", func() {
		DescribeTable("Should refuse to delete a channel that a writer holds until it "+
			"closes", func(ctx SpecContext, virtual bool) {
			ch := create(ctx, virtual)
			release := hold(ctx, ch)
			Expect(deleteKey(ctx, ch.Key())).To(heldError(ch.Key()))
			expectKept(ctx, ch.Key())
			release()
			Expect(deleteKey(ctx, ch.Key())).To(Succeed())
		},
			Entry("a stored one", false),
			Entry("a virtual one", true),
		)

		It("Should delete a free channel that a writer holds", func(ctx SpecContext) {
			free := channel.Channel{
				Handle:     UniqueChannelName(),
				DataType: telem.Float32T,
				RawKey:   channel.FreeKey,
				Virtual:  true,
			}
			Create(ctx, db, svc, &free)
			hold(ctx, free)
			Expect(deleteKey(ctx, free.Key())).To(Succeed())
			expectDeleted(ctx, free.Key())
		})

		DescribeTable(
			"Should delete no channel, and keep the data of each one, when a "+
				"writer holds one of them",
			func(
				ctx SpecContext,
				heldIsVirtual bool,
				del func(context.Context, channel.Writer, ...channel.Channel) error,
			) {
				stored, held := createWithSamples(ctx), create(ctx, heldIsVirtual)
				hold(ctx, held)
				Expect(write(ctx, func(w channel.Writer) error {
					Expect(del(ctx, w, stored, held)).To(Succeed())
					return nil
				})).To(heldError(held.Key()))
				expectKept(ctx, stored.Key(), held.Key())
				expectSamples(ctx, stored.Key())
			},
			Entry("a stored one, in one delete", false, deleteNames),
			Entry("a virtual one, in one delete", true, deleteNames),
			Entry("a virtual one, in a later delete", true, deleteEach),
		)

		It("Should release the claim of a delete when a later delete fails the commit",
			func(ctx SpecContext) {
				free, held := createVirtual(ctx), createVirtual(ctx)
				hold(ctx, held)
				Expect(write(ctx, func(w channel.Writer) error {
					return deleteEach(ctx, w, free, held)
				})).To(heldError(held.Key()))
				Eventually(openAsync(ctx, free)).Should(Receive(BeNil()))
				expectKept(ctx, free.Key(), held.Key())
			})

		It("Should refuse the delete of a held channel that a record restricts with "+
			"the restrict error", func(ctx SpecContext) {
			ch := createVirtual(ctx)
			restricted := restrict(ctx, db, ch.Key())
			hold(ctx, ch)
			Expect(deleteKey(ctx, ch.Key())).To(MatchError(restricted))
		})

		DescribeTable(
			"Should fail the commit, not the Delete call, when a writer opens "+
				"between the two",
			func(ctx SpecContext, virtual bool) {
				ch := create(ctx, virtual)
				var w *framer.Writer
				release := sync.OnceFunc(func() { Expect(w.Close()).To(Succeed()) })
				Expect(write(ctx, func(cw channel.Writer) error {
					Expect(cw.Delete(ctx, ch.Key(), false)).To(Succeed())
					Eventually(async(func() *framer.Writer {
						return MustSucceed(open(context.WithoutCancel(ctx), ch))
					})).Should(Receive(&w))
					DeferCleanup(release)
					return nil
				})).To(heldError(ch.Key()))
				expectKept(ctx, ch.Key())
				if virtual {
					release()
					Expect(deleteKey(ctx, ch.Key())).To(Succeed())
					Expect(open(ctx, ch)).Error().To(SatisfyAll(
						MatchError(query.ErrNotFound),
						MatchError(ContainSubstring(fmt.Sprintf("%d", ch.Key()))),
					))
				} else {
					Expect(w.Write(frame.NewUnary(
						ch.Key(),
						telem.NewSeriesV(1.0, 2.0, 3.0),
					))).To(BeTrue())
					_, authorized := MustSucceed2(w.Commit())
					Expect(authorized).To(BeTrue())
					release()
					expectSamples(ctx, ch.Key())
				}
			},
			Entry("a stored channel", false),
			Entry("a virtual channel", true),
		)

		It("Should open a writer that waits out a delete whose commit fails", func(
			ctx SpecContext,
		) {
			ch := createVirtual(ctx)
			var opened <-chan error
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(svc.NewWriter(tx).Delete(ctx, ch.Key(), false)).To(Succeed())
				gorp.BeforeCommit(tx, func(context.Context) error {
					opened = openAsync(ctx, ch)
					Consistently(opened).ShouldNot(Receive())
					return errRollback
				})
				return nil
			})).To(MatchError(errRollback))
			Eventually(opened).Should(Receive(BeNil()))
		})

		DescribeTable("Should fail as not found a writer that waits out a delete that "+
			"commits", func(
			ctx SpecContext,
			virtual bool,
			notFound error,
			format string,
		) {
			ch := create(ctx, virtual)
			var opened <-chan error
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(svc.NewWriter(tx).Delete(ctx, ch.Key(), false)).To(Succeed())
				// The hook of the delete claims the channel before this hook runs.
				gorp.BeforeCommit(tx, func(context.Context) error {
					opened = openAsync(ctx, ch)
					Consistently(opened).ShouldNot(Receive())
					return nil
				})
				return nil
			})).To(Succeed())
			var err error
			Eventually(opened).Should(Receive(&err))
			Expect(err).To(SatisfyAll(
				MatchError(notFound),
				MatchError(ContainSubstring(fmt.Sprintf(format, ch.Key()))),
			))
		},
			Entry("a stored channel", false, cesium.ErrChannelNotFound, "%d"),
			Entry("a virtual channel", true, query.ErrNotFound,
				"channel <%d>: channel not found"),
		)

		It("Should leave writer opens free after a refused delete", func(
			ctx SpecContext,
		) {
			builtin := declare(ctx, true)
			tx := DeferClose(db.OpenTx())
			Expect(svc.NewWriter(tx).Delete(ctx, builtin.Key(), false)).
				To(MatchError(ContainSubstring("can't delete built-in channel")))
			Eventually(openAsync(ctx, builtin)).Should(Receive(BeNil()))
		})

		It(
			"Should claim nothing in the commit of a transaction whose delete the "+
				"guard refused",
			func(ctx SpecContext) {
				ch, builtin := createVirtual(ctx), declare(ctx, true)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := svc.NewWriter(tx)
					Expect(deleteNames(ctx, w, ch, builtin)).To(MatchError(
						ContainSubstring("can't delete built-in channel"),
					))
					gorp.BeforeCommit(tx, func(context.Context) error {
						Eventually(openAsync(ctx, ch)).Should(Receive(BeNil()))
						return nil
					})
					return nil
				})).To(Succeed())
				expectKept(ctx, ch.Key(), builtin.Key())
			},
		)

		It("Should open a writer while a transaction holds the lock", func(
			ctx SpecContext,
		) {
			ch := createVirtual(ctx)
			other := channel.Channel{
				Handle:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}
			tx := DeferClose(db.OpenTx())
			Expect(svc.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			Eventually(openAsync(ctx, ch)).Should(Receive(BeNil()))
		})
	})
})

// deleteNames deletes channels by their names, in one delete.
func deleteNames(
	ctx context.Context,
	w channel.Writer,
	channels ...channel.Channel,
) error {
	return w.DeleteManyByHandles(ctx, Names(channels), false)
}

// deleteEach deletes channels by their keys, in a delete each.
func deleteEach(
	ctx context.Context,
	w channel.Writer,
	channels ...channel.Channel,
) error {
	for _, c := range channels {
		if err := w.Delete(ctx, c.Key(), false); err != nil {
			return err
		}
	}
	return nil
}

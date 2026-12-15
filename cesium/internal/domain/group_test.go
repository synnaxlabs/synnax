// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain_test

import (
	"context"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/testutil"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Group", func() {
	var (
		db      *domain.DB
		changes []telem.TimeRange
		// callers holds the revealer value of the ctx of each change.
		callers []any
	)

	BeforeEach(func() {
		changes, callers = nil, nil
		db = MustOpen(domain.Open(domain.Config{
			FS:              FileSystems["memFS"](),
			Instrumentation: PanicLogger(),
			OnHistoryChange: func(ctx context.Context, tr telem.TimeRange) {
				changes = append(changes, tr)
				callers = append(callers, ctx.Value(revealer{}))
			},
		}))
	})

	seconds := func(start, end int) telem.TimeRange {
		return (telem.TimeStamp(start) * telem.SecondTS).
			Range(telem.TimeStamp(end) * telem.SecondTS)
	}

	// openWriter opens a writer on a domain that starts at start seconds.
	openWriter := func(ctx context.Context, start int) *domain.Writer {
		GinkgoHelper()
		return DeferClose(MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
			Start: telem.TimeStamp(start) * telem.SecondTS,
		})))
	}

	// commitIn writes one byte with w and commits it in g, through end seconds.
	commitIn := func(ctx context.Context, w *domain.Writer, end int, g *domain.Group) {
		GinkgoHelper()
		MustSucceed(w.Write([]byte{1}))
		Expect(
			w.CommitPrefix(ctx, telem.TimeStamp(end)*telem.SecondTS, w.Len(), g),
		).To(Succeed())
	}

	// visible returns the domains that a new iterator sees, in order.
	visible := func(ctx context.Context) []telem.TimeRange {
		GinkgoHelper()
		var domains []telem.TimeRange
		i := DeferClose(db.OpenIterator(domain.IterRange(telem.TimeRangeMax)))
		for ok := i.SeekFirst(ctx); ok; ok = i.Next() {
			domains = append(domains, i.TimeRange())
		}
		return domains
	}

	// read returns the bytes that a reader sees.
	read := func(ctx context.Context) []byte {
		GinkgoHelper()
		return MustSucceed(testutil.ReadDomain(ctx, db, telem.TimeRangeMax))
	}

	Describe("History changes", func() {
		// stageBefore stages a commit in g to a domain before the last one, which is a
		// history change.
		stageBefore := func(ctx context.Context, g *domain.Group) *domain.Writer {
			GinkgoHelper()
			commitIn(ctx, openWriter(ctx, 30), 40, nil)
			w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
				Start: 10 * telem.SecondTS,
			}))
			commitIn(context.WithValue(ctx, revealer{}, "commit"), w, 20, g)
			Expect(changes).To(BeEmpty())
			return w
		}

		It("Should report a published change on the ctx of Publish",
			func(ctx SpecContext) {
				var g domain.Group
				w := stageBefore(ctx, &g)
				g.Publish(context.WithValue(ctx, revealer{}, "publish"))
				Expect(changes).To(Equal([]telem.TimeRange{seconds(10, 20)}))
				Expect(callers).To(Equal([]any{"publish"}))
				Expect(w.Close()).To(Succeed())
			})

		It("Should report a staged change on the ctx of a later commit that reveals it",
			func(ctx SpecContext) {
				var g domain.Group
				w := stageBefore(ctx, &g)
				commitIn(context.WithValue(ctx, revealer{}, "later"), w, 25, nil)
				Expect(changes).To(Equal([]telem.TimeRange{seconds(10, 25)}))
				Expect(callers).To(Equal([]any{"later"}))
				Expect(w.Close()).To(Succeed())
			})
	})

	Describe("Publish", func() {
		It("Should hide a new domain until the group publishes", func(ctx SpecContext) {
			var g domain.Group
			commitIn(ctx, openWriter(ctx, 10), 20, &g)
			Expect(visible(ctx)).To(BeEmpty())
			Expect(MustSucceed(db.HasDataFor(ctx, seconds(10, 20)))).To(BeFalse())
			g.Publish(ctx)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 20)}))
		})

		It("Should show a grown domain as it was until the group publishes",
			func(ctx SpecContext) {
				var g domain.Group
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 20, nil)
				commitIn(ctx, w, 30, &g)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 20)}))
				Expect(read(ctx)).To(Equal([]byte{1}))
				g.Publish(ctx)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 30)}))
				Expect(read(ctx)).To(Equal([]byte{1, 1}))
			})

		It("Should show the domain from before the first of two unpublished commits",
			func(ctx SpecContext) {
				var g domain.Group
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 20, nil)
				commitIn(ctx, w, 30, &g)
				commitIn(ctx, w, 40, &g)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 20)}))
				g.Publish(ctx)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 40)}))
			})

		It("Should keep a new domain hidden through a second unpublished commit",
			func(ctx SpecContext) {
				var g domain.Group
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 20, &g)
				commitIn(ctx, w, 30, &g)
				Expect(visible(ctx)).To(BeEmpty())
				g.Publish(ctx)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 30)}))
			})

		It("Should hide the commits after a publish until the next one",
			func(ctx SpecContext) {
				var g domain.Group
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 20, &g)
				g.Publish(ctx)
				commitIn(ctx, w, 30, &g)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 20)}))
				g.Publish(ctx)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 30)}))
			})

		It("Should publish only the commits of its own group", func(ctx SpecContext) {
			var g1, g2 domain.Group
			commitIn(ctx, openWriter(ctx, 10), 20, &g1)
			commitIn(ctx, openWriter(ctx, 30), 40, &g2)
			g2.Publish(ctx)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(30, 40)}))
			g1.Publish(ctx)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{
				seconds(10, 20),
				seconds(30, 40),
			}))
		})

		It("Should never show a commit of one DB without the commit of the other",
			func(ctx SpecContext) {
				const commits = 2000
				other := MustOpen(domain.Open(domain.Config{
					FS:              FileSystems["memFS"](),
					Instrumentation: PanicLogger(),
				}))
				// end returns the end of the last domain that a reader of d sees.
				end := func(d *domain.DB) telem.TimeStamp {
					c := d.OpenCursor(domain.IterRange(telem.TimeRangeMax))
					defer func() { Expect(c.Close()).To(Succeed()) }()
					if !c.SeekLast(ctx) {
						return 0
					}
					return c.TimeRange().End
				}
				var (
					g  domain.Group
					w1 = openWriter(ctx, 10)
					w2 = DeferClose(MustSucceed(other.OpenWriter(
						ctx,
						domain.WriterConfig{Start: 10 * telem.SecondTS},
					)))
					wg   sync.WaitGroup
					done = make(chan struct{})
				)
				wg.Go(func() {
					defer GinkgoRecover()
					for {
						select {
						case <-done:
							return
						default:
						}
						// db commits first, so a reader that sees its commit must then
						// see the commit of other.
						first := end(db)
						Expect(end(other)).To(BeNumerically(">=", first))
					}
				})
				for i := range commits {
					ts := 10*telem.SecondTS + telem.TimeStamp(i) + 1
					MustSucceed(w1.Write([]byte{1}))
					Expect(w1.CommitPrefix(ctx, ts, w1.Len(), &g)).To(Succeed())
					MustSucceed(w2.Write([]byte{1}))
					Expect(w2.CommitPrefix(ctx, ts, w2.Len(), &g)).To(Succeed())
					g.Publish(ctx)
				}
				close(done)
				wg.Wait()
			})

		It("Should show a commit outside a group at once", func(ctx SpecContext) {
			var g domain.Group
			w := openWriter(ctx, 10)
			commitIn(ctx, w, 20, &g)
			commitIn(ctx, w, 30, nil)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 30)}))
		})
	})

	Describe("Reveal", func() {
		It("Should show the commits of the group at once", func(ctx SpecContext) {
			var g domain.Group
			w := openWriter(ctx, 10)
			commitIn(ctx, w, 20, nil)
			commitIn(ctx, w, 30, &g)
			g.Reveal()
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 30)}))
			Expect(read(ctx)).To(Equal([]byte{1, 1}))
		})

		It("Should hide the commits after a reveal until the group publishes",
			func(ctx SpecContext) {
				var g domain.Group
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 20, &g)
				g.Reveal()
				commitIn(ctx, w, 30, &g)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 20)}))
				g.Publish(ctx)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 30)}))
			})

		It("Should hold the history changes of the commits until the group publishes",
			func(ctx SpecContext) {
				var g domain.Group
				commitIn(ctx, openWriter(ctx, 30), 40, nil)
				commitIn(ctx, openWriter(ctx, 10), 20, &g)
				g.Reveal()
				Expect(changes).To(BeEmpty())
				g.Publish(ctx)
				Expect(changes).To(Equal([]telem.TimeRange{seconds(10, 20)}))
				g.Publish(ctx)
				Expect(changes).To(HaveLen(1))
			})

		It("Should report the changes of each reveal in order when the group publishes",
			func(ctx SpecContext) {
				var g domain.Group
				commitIn(ctx, openWriter(ctx, 30), 40, nil)
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 20, &g)
				g.Reveal()
				commitIn(ctx, w, 25, &g)
				g.Reveal()
				Expect(changes).To(BeEmpty())
				g.Publish(ctx)
				Expect(changes).To(Equal([]telem.TimeRange{
					seconds(10, 20),
					seconds(20, 25),
				}))
			})
	})

	Describe("Writers", func() {
		It("Should check a new writer against an unpublished domain",
			func(ctx SpecContext) {
				var g domain.Group
				commitIn(ctx, openWriter(ctx, 10), 20, &g)
				Expect(db.OpenWriter(ctx, domain.WriterConfig{
					Start: 15 * telem.SecondTS,
				})).Error().To(MatchError(domain.ErrWriteConflict))
			})

		It(
			"Should hide an unpublished commit after its writer closes, until the "+
				"group publishes",
			func(ctx SpecContext) {
				var g domain.Group
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 20, &g)
				Expect(w.Close()).To(Succeed())
				Expect(visible(ctx)).To(BeEmpty())
				g.Publish(ctx)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 20)}))
			},
		)

		It("Should hide the unpublished commits of a writer that moves to another "+
			"domain, until the group publishes", func(ctx SpecContext) {
			var g domain.Group
			w := openWriter(ctx, 10)
			commitIn(ctx, w, 20, &g)
			Expect(w.Finish(ctx)).To(Succeed())
			Expect(w.SetStart(30 * telem.SecondTS)).To(Succeed())
			commitIn(ctx, w, 40, &g)
			Expect(visible(ctx)).To(BeEmpty())
			g.Publish(ctx)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{
				seconds(10, 20),
				seconds(30, 40),
			}))
		})

		It("Should hide an unpublished commit after a writer of another group commits "+
			"to another domain, until the group publishes", func(ctx SpecContext) {
			var first, second domain.Group
			w := openWriter(ctx, 10)
			commitIn(ctx, w, 20, &first)
			Expect(w.Finish(ctx)).To(Succeed())
			Expect(w.SetStart(30 * telem.SecondTS)).To(Succeed())
			commitIn(ctx, w, 40, &second)
			second.Publish(ctx)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(30, 40)}))
			first.Publish(ctx)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{
				seconds(10, 20),
				seconds(30, 40),
			}))
		})

		It(
			"Should hide the commit of a group after a later commit of another group "+
				"to the same domain publishes, until the group publishes",
			func(ctx SpecContext) {
				var first, second domain.Group
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 20, &first)
				commitIn(ctx, w, 25, &second)
				second.Publish(ctx)
				Expect(visible(ctx)).To(BeEmpty())
				first.Publish(ctx)
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 25)}))
			},
		)

		It("Should show the commit of a group that publishes before a later commit of "+
			"another group to the same domain, and hide the later one until its group "+
			"publishes", func(ctx SpecContext) {
			var first, second domain.Group
			w := openWriter(ctx, 10)
			commitIn(ctx, w, 15, nil)
			commitIn(ctx, w, 20, &first)
			commitIn(ctx, w, 25, &second)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 15)}))
			first.Publish(ctx)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 20)}))
			second.Publish(ctx)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(10, 25)}))
		})
	})

	Describe("Iterators", func() {
		It("Should find a domain that was published after the iterator opened",
			func(ctx SpecContext) {
				var g domain.Group
				commitIn(ctx, openWriter(ctx, 10), 20, nil)
				commitIn(ctx, openWriter(ctx, 30), 40, &g)
				i := DeferClose(db.OpenIterator(domain.IterRange(telem.TimeRangeMax)))
				Expect(i.SeekFirst(ctx)).To(BeTrue())
				g.Publish(ctx)
				Expect(i.Next()).To(BeTrue())
				Expect(i.TimeRange()).To(Equal(seconds(30, 40)))
			})

		It("Should keep the domain it holds through a publish", func(ctx SpecContext) {
			var g domain.Group
			w := openWriter(ctx, 10)
			commitIn(ctx, w, 20, nil)
			commitIn(ctx, w, 30, &g)
			commitIn(ctx, openWriter(ctx, 50), 60, nil)
			c := db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
			i := DeferClose(&c)
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			g.Publish(ctx)
			Expect(i.TimeRange()).To(Equal(seconds(10, 20)))
			Expect(i.Next()).To(BeTrue())
			Expect(i.TimeRange()).To(Equal(seconds(10, 30)))
			Expect(i.ReadRange()).To(Equal(seconds(20, 30)))
			Expect(i.Next()).To(BeTrue())
			Expect(i.TimeRange()).To(Equal(seconds(50, 60)))
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.TimeRange()).To(Equal(seconds(10, 30)))
		})

		It("Should seek past the unpublished part of a domain", func(ctx SpecContext) {
			var g domain.Group
			w := openWriter(ctx, 10)
			commitIn(ctx, w, 20, nil)
			commitIn(ctx, w, 30, &g)
			commitIn(ctx, openWriter(ctx, 50), 60, nil)
			i := DeferClose(db.OpenIterator(domain.IterRange(telem.TimeRangeMax)))
			Expect(i.SeekGE(ctx, 25*telem.SecondTS)).To(BeTrue())
			Expect(i.TimeRange()).To(Equal(seconds(50, 60)))
			Expect(i.SeekLE(ctx, 25*telem.SecondTS)).To(BeTrue())
			Expect(i.TimeRange()).To(Equal(seconds(10, 20)))
			Expect(i.Prev()).To(BeFalse())
		})

		It("Should skip unpublished domains in both directions", func(ctx SpecContext) {
			var g domain.Group
			commitIn(ctx, openWriter(ctx, 10), 20, nil)
			commitIn(ctx, openWriter(ctx, 30), 40, &g)
			commitIn(ctx, openWriter(ctx, 50), 60, nil)
			i := db.OpenCursor(domain.IterRange(telem.TimeRangeMax))
			DeferCleanup(i.Close)
			Expect(i.SeekGE(ctx, 35*telem.SecondTS)).To(BeTrue())
			Expect(i.TimeRange()).To(Equal(seconds(50, 60)))
			Expect(i.Prev()).To(BeTrue())
			Expect(i.TimeRange()).To(Equal(seconds(10, 20)))
			Expect(i.SeekLE(ctx, 35*telem.SecondTS)).To(BeTrue())
			Expect(i.TimeRange()).To(Equal(seconds(10, 20)))
			Expect(i.SeekLast(ctx)).To(BeTrue())
			Expect(i.TimeRange()).To(Equal(seconds(50, 60)))
		})

		It("Should move on Prev to the published part of a domain that grew into it",
			func(ctx SpecContext) {
				var g domain.Group
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 20, nil)
				commitIn(ctx, openWriter(ctx, 30), 40, nil)
				i := DeferClose(db.OpenIterator(domain.IterRange(telem.TimeRangeMax)))
				Expect(i.SeekGE(ctx, 30*telem.SecondTS)).To(BeTrue())
				MustSucceed(db.Delete(
					ctx,
					seconds(30, 40),
					fixedOffset(0),
					fixedOffset(1),
				))
				commitIn(ctx, w, 35, &g)
				Expect(i.Prev()).To(BeTrue())
				Expect(i.TimeRange()).To(Equal(seconds(10, 20)))
			})
	})

	Describe("Deletes", func() {
		It("Should show what a delete leaves of an unpublished commit at once",
			func(ctx SpecContext) {
				var g domain.Group
				w := openWriter(ctx, 10)
				MustSucceed(w.Write([]byte{1, 2}))
				Expect(
					w.CommitPrefix(ctx, 20*telem.SecondTS, w.Len(), nil),
				).To(Succeed())
				MustSucceed(w.Write([]byte{3, 4}))
				Expect(
					w.CommitPrefix(ctx, 30*telem.SecondTS, w.Len(), &g),
				).To(Succeed())
				MustSucceed(db.Delete(
					ctx,
					seconds(10, 25),
					fixedOffset(0),
					fixedOffset(3),
				))
				Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(25, 30)}))
				Expect(read(ctx)).To(Equal([]byte{4}))
			})

		It("Should hide a domain that a delete does not reach", func(ctx SpecContext) {
			var g domain.Group
			commitIn(ctx, openWriter(ctx, 10), 20, nil)
			commitIn(ctx, openWriter(ctx, 30), 40, &g)
			MustSucceed(db.Delete(
				ctx,
				seconds(10, 20),
				fixedOffset(0),
				fixedOffset(1),
			))
			Expect(visible(ctx)).To(BeEmpty())
			g.Publish(ctx)
			Expect(visible(ctx)).To(Equal([]telem.TimeRange{seconds(30, 40)}))
		})
	})

	Describe("History changes", func() {
		It("Should report a domain added before the last once the group publishes",
			func(ctx SpecContext) {
				var g domain.Group
				commitIn(ctx, openWriter(ctx, 30), 40, nil)
				commitIn(ctx, openWriter(ctx, 10), 20, &g)
				Expect(changes).To(BeEmpty())
				g.Publish(ctx)
				Expect(changes).To(Equal([]telem.TimeRange{seconds(10, 20)}))
				g.Publish(ctx)
				Expect(changes).To(HaveLen(1))
			})

		It(
			"Should report a commit to a domain before the last once the group publishes",
			func(ctx SpecContext) {
				var g domain.Group
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 15, nil)
				commitIn(ctx, openWriter(ctx, 30), 40, nil)
				commitIn(ctx, w, 20, &g)
				Expect(changes).To(BeEmpty())
				g.Publish(ctx)
				Expect(changes).To(Equal([]telem.TimeRange{seconds(15, 20)}))
			},
		)
		It("Should report the change of an unpublished commit only when the group "+
			"publishes, after its writer closes", func(ctx SpecContext) {
			var g domain.Group
			commitIn(ctx, openWriter(ctx, 30), 40, nil)
			w := openWriter(ctx, 10)
			commitIn(ctx, w, 20, &g)
			Expect(w.Close()).To(Succeed())
			Expect(changes).To(BeEmpty())
			g.Publish(ctx)
			Expect(changes).To(Equal([]telem.TimeRange{seconds(10, 20)}))
		})

		It("Should report the unpublished changes of a writer that moves to another "+
			"domain only when the group publishes", func(ctx SpecContext) {
			var g domain.Group
			commitIn(ctx, openWriter(ctx, 50), 60, nil)
			w := openWriter(ctx, 10)
			commitIn(ctx, w, 20, &g)
			Expect(w.Finish(ctx)).To(Succeed())
			Expect(w.SetStart(30 * telem.SecondTS)).To(Succeed())
			commitIn(ctx, w, 40, &g)
			Expect(changes).To(BeEmpty())
			g.Publish(ctx)
			Expect(changes).To(Equal([]telem.TimeRange{
				seconds(10, 20),
				seconds(30, 40),
			}))
		})

		It("Should report an unpublished change only when its own group publishes, "+
			"after a writer of another group commits to another domain",
			func(ctx SpecContext) {
				var first, second domain.Group
				commitIn(ctx, openWriter(ctx, 50), 60, nil)
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 20, &first)
				Expect(w.Finish(ctx)).To(Succeed())
				Expect(w.SetStart(30 * telem.SecondTS)).To(Succeed())
				commitIn(ctx, w, 40, &second)
				second.Publish(ctx)
				Expect(changes).To(Equal([]telem.TimeRange{seconds(30, 40)}))
				first.Publish(ctx)
				Expect(changes).To(Equal([]telem.TimeRange{
					seconds(30, 40),
					seconds(10, 20),
				}))
			},
		)

		It("Should report the change of a group's commit only when the group "+
			"publishes, after a later commit of another group to the same domain "+
			"publishes", func(ctx SpecContext) {
			var first, second domain.Group
			commitIn(ctx, openWriter(ctx, 30), 40, nil)
			w := openWriter(ctx, 10)
			commitIn(ctx, w, 15, &first)
			commitIn(ctx, w, 20, &second)
			second.Publish(ctx)
			Expect(changes).To(BeEmpty())
			first.Publish(ctx)
			Expect(changes).To(Equal([]telem.TimeRange{seconds(10, 20)}))
		})

		It("Should report the change of a group's commit when the group publishes "+
			"before a later commit of another group to the same domain",
			func(ctx SpecContext) {
				var first, second domain.Group
				commitIn(ctx, openWriter(ctx, 30), 40, nil)
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 15, &first)
				commitIn(ctx, w, 20, &second)
				first.Publish(ctx)
				Expect(changes).To(Equal([]telem.TimeRange{seconds(10, 15)}))
				second.Publish(ctx)
				Expect(changes).To(Equal([]telem.TimeRange{
					seconds(10, 15),
					seconds(15, 20),
				}))
			})

		It(
			"Should report an unpublished change with a later commit outside the group",
			func(ctx SpecContext) {
				var g domain.Group
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 15, nil)
				commitIn(ctx, openWriter(ctx, 30), 40, nil)
				commitIn(ctx, w, 20, &g)
				commitIn(ctx, w, 25, nil)
				Expect(changes).To(Equal([]telem.TimeRange{seconds(15, 25)}))
				g.Publish(ctx)
				Expect(changes).To(HaveLen(1))
			},
		)

		It("Should report the changes of two unpublished commits as one",
			func(ctx SpecContext) {
				var g domain.Group
				commitIn(ctx, openWriter(ctx, 30), 40, nil)
				w := openWriter(ctx, 10)
				commitIn(ctx, w, 15, &g)
				commitIn(ctx, w, 20, &g)
				g.Publish(ctx)
				Expect(changes).To(Equal([]telem.TimeRange{seconds(10, 20)}))
			})

		It("Should return the change of an unpublished commit that a delete reaches",
			func(ctx SpecContext) {
				var g domain.Group
				commitIn(ctx, openWriter(ctx, 30), 40, nil)
				commitIn(ctx, openWriter(ctx, 10), 20, &g)
				Expect(db.Delete(
					ctx,
					seconds(10, 20),
					fixedOffset(0),
					fixedOffset(1),
				)).To(Equal([]telem.TimeRange{seconds(10, 20), seconds(10, 20)}))
				Expect(changes).To(BeEmpty())
				g.Publish(ctx)
				Expect(changes).To(BeEmpty())
			})
	})
})

// revealer is the ctx key of the call that a spec expects a history change on.
type revealer struct{}

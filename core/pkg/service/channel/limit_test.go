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
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/stringer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// fixedLimit refuses a count of channels above limit.
func fixedLimit(limit int) channel.LimitChecker {
	return func(count types.Uint20) error {
		if count > types.Uint20(limit) {
			return errors.New("channel limit exceeded")
		}
		return nil
	}
}

// newStored returns a channel that stores its samples and that no Core holds yet.
func newStored() channel.Channel {
	return channel.Channel{
		Handle:   channeltestutil.UniqueChannelName(),
		DataType: telem.Float64T,
	}
}

// limitHolder refuses the delete of the status that it holds.
type limitHolder struct{ Status status.Key }

func (h limitHolder) GorpKey() string { return h.Status }

func (h limitHolder) EncodeOrc(w *orc.Writer) error {
	w.String(h.Status)
	return nil
}

func (h *limitHolder) DecodeOrc(r *orc.Reader) (err error) {
	h.Status, err = r.String()
	return err
}

// holdStatus stores a record in db that refuses the delete of the status with key.
func holdStatus(ctx context.Context, db *gorp.DB, key status.Key) {
	GinkgoHelper()
	holders := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *limitHolder]{
		DB:   db,
		Name: "limit_holder",
		References: []gorp.Reference[string, *limitHolder]{
			gorp.NewKeyReference(gorp.KeyReferenceConfig[
				string,
				*limitHolder,
				status.Key,
			]{
				Name:     "status",
				Table:    "status",
				OnDelete: gorp.Restrict,
				Kind:     gorp.Use,
				Targets: func(h *limitHolder) []status.Key {
					return []status.Key{h.Status}
				},
			}),
		},
	}))
	Expect(holders.NewCreate().Entry(&limitHolder{Status: key}).Exec(ctx, db)).
		To(Succeed())
}

var _ = Describe("Keys of a create that rolls back", func() {
	var x fixture
	BeforeEach(func(ctx SpecContext) { x = openFixture(ctx) })
	newFree := func() channel.Channel {
		ch := virtualIn(channeltestutil.UniqueChannelName(), nil)
		ch.RawKey = channel.FreeKey
		return ch
	}
	rollBack := func(
		ctx SpecContext,
		ch channel.Channel,
		end func(gorp.Tx) error,
	) channel.Key {
		GinkgoHelper()
		Expect(x.db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := x.svc.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			return end(tx)
		})).To(MatchError(errRollback))
		return ch.Key()
	}

	DescribeTable("Should go to the next create",
		func(ctx SpecContext, build func() channel.Channel) {
			key := rollBack(ctx, build(), bodyFails)
			Expect(rollBack(ctx, build(), bodyFails)).To(Equal(key))
			next := build()
			Expect(x.create(ctx, &next)).To(Succeed())
			Expect(next.Key()).To(Equal(key))
			last := build()
			Expect(x.create(ctx, &last)).To(Succeed())
			Expect(last.Key()).To(BeNumerically(">", key))
		},
		Entry("of a stored channel", newStored),
		Entry("of a free channel", newFree),
	)

	It("Should stay used when the commit fails", func(ctx SpecContext) {
		key := rollBack(ctx, newFree(), laterHookFails)
		next := newFree()
		Expect(x.create(ctx, &next)).To(Succeed())
		Expect(next.Key()).To(BeNumerically(">", key))
	})
})

var _ = Describe("Create at a limit of one channel", func() {
	var x fixture
	exceeded := MatchError(ContainSubstring("channel limit exceeded"))
	BeforeEach(func(ctx SpecContext) {
		x = openFixture(ctx, channel.ServiceConfig{Limit: fixedLimit(1)})
	})
	remove := func(ctx SpecContext, w channel.Writer, ch channel.Channel) error {
		return w.Delete(ctx, ch.Key(), false)
	}
	adopt := func(ctx SpecContext, w channel.Writer, ch channel.Channel) error {
		GinkgoHelper()
		builtin := channel.Channel{Handle: ch.Handle, DataType: ch.DataType}
		if err := w.Declare(ctx, &builtin); err != nil {
			return err
		}
		Expect(builtin.Key()).To(Equal(ch.Key()))
		return nil
	}
	// rollBack runs work in a transaction that end then rolls back.
	rollBack := func(
		ctx SpecContext,
		end func(gorp.Tx) error,
		work func(channel.Writer) error,
	) {
		GinkgoHelper()
		Expect(x.db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := work(x.svc.NewWriter(tx)); err != nil {
				return err
			}
			return end(tx)
		})).To(MatchError(errRollback))
	}

	It("Should count committed channels that are neither virtual nor built-in", func(
		ctx SpecContext,
	) {
		base := x.svc.CountLimited()
		stored, builtin := newStored(), newStored()
		virtual := virtualIn(channeltestutil.UniqueChannelName(), nil)
		virtual.RawKey = channel.FreeKey
		Expect(x.write(ctx, func(w channel.Writer) error {
			if err := w.Create(ctx, &stored); err != nil {
				return err
			}
			Expect(x.svc.CountLimited()).To(Equal(base))
			return nil
		})).To(Succeed())
		Expect(x.create(ctx, &virtual)).To(Succeed())
		Expect(x.write(ctx, func(w channel.Writer) error {
			return w.Declare(ctx, &builtin)
		})).To(Succeed())
		Expect(x.svc.CountLimited()).To(Equal(base + 1))
		Expect(x.write(ctx, func(w channel.Writer) error {
			return remove(ctx, w, stored)
		})).To(Succeed())
		Expect(x.svc.CountLimited()).To(Equal(base))
	})

	It("Should use no key for a refused create", func(ctx SpecContext) {
		first, refused := newStored(), newStored()
		Expect(x.create(ctx, &first)).To(Succeed())
		Expect(x.create(ctx, &refused)).To(exceeded)
		Expect(x.write(ctx, func(w channel.Writer) error {
			return remove(ctx, w, first)
		})).To(Succeed())
		next, last := newStored(), newStored()
		Expect(x.create(ctx, &next)).To(Succeed())
		Expect(next.Key()).To(Equal(first.Key() + 1))
		Expect(x.create(ctx, &last)).To(exceeded)
	})

	DescribeTable("Should not count a create that rolls back",
		func(ctx SpecContext, end func(gorp.Tx) error) {
			ch, next := newStored(), newStored()
			rollBack(ctx, end, func(w channel.Writer) error {
				return w.Create(ctx, &ch)
			})
			Expect(x.create(ctx, &next)).To(Succeed())
		},
		Entry("when the transaction returns an error", bodyFails),
		Entry("when a later hook fails the commit", laterHookFails),
	)

	DescribeTable("Should keep the count when a write that lowers it rolls back",
		func(
			ctx SpecContext,
			lower func(SpecContext, channel.Writer, channel.Channel) error,
			end func(gorp.Tx) error,
		) {
			ch, next := newStored(), newStored()
			Expect(x.create(ctx, &ch)).To(Succeed())
			rollBack(ctx, end, func(w channel.Writer) error {
				return lower(ctx, w, ch)
			})
			Expect(x.create(ctx, &next)).To(exceeded)
		},
		Entry("a delete whose transaction returns an error", remove, bodyFails),
		Entry("a delete whose commit a later hook fails", remove, laterHookFails),
		Entry(
			"an adoption as a built-in whose transaction returns an error",
			adopt, bodyFails,
		),
		Entry(
			"an adoption as a built-in whose commit a later hook fails",
			adopt, laterHookFails,
		),
	)

	It("Should count a create before a transaction that opens after its commit", func(
		ctx SpecContext,
	) {
		var next error
		Expect(x.db.WithTx(ctx, func(tx gorp.Tx) error {
			// The hook runs after the commit releases the write lock and before the
			// hooks that the create registers. A hook must not commit.
			gorp.AfterEnd(tx, func(bool) {
				after := x.db.OpenTx()
				defer func() { Expect(after.Close()).To(Succeed()) }()
				ch := newStored()
				next = x.svc.NewWriter(after).Create(ctx, &ch)
			})
			ch := newStored()
			return x.svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		Expect(next).To(exceeded)
	})
})

var _ = Describe("Channel limit", func() {
	var (
		node      testutil.Node
		svc       *channel.Service
		statusSvc *status.Service
		limit     atomic.Uint32
		created   []channel.Channel
		errLimit  = errors.New("channel limit exceeded")
		logs      *observer.ObservedLogs
	)
	write := func(ctx context.Context, f func(channel.Writer) error) error {
		return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return f(svc.NewWriter(tx))
		})
	}
	limitStatus := func(ctx context.Context) []status.Status[any] {
		GinkgoHelper()
		var found []status.Status[any]
		Expect(statusSvc.NewRetrieve[any]().
			Where(status.Match(func(
				_ gorp.Context,
				_ status.Retrieve[any],
				s *status.Status[any],
			) (bool, error) {
				return s.Message == "Channels exceed the license limit", nil
			})).
			Entries(&found).
			Exec(ctx, node.DB)).To(Succeed())
		return found
	}
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		cfg, _ := serviceConfig(ctx, node, node.DB)
		statusSvc = cfg.Status
		core, observed := observer.New(zapcore.ErrorLevel)
		logs = observed
		cfg.Instrumentation = alamos.New("channel", alamos.WithLogger(MustSucceed(
			alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
		)))
		limit.Store(1 << 19)
		cfg.Limit = func(n types.Uint20) error {
			if uint32(n) > limit.Load() {
				return errLimit
			}
			return nil
		}
		svc = MustOpen(channel.OpenService(ctx, cfg))
		created = lo.Times(3, func(int) channel.Channel { return newStored() })
		Expect(write(ctx, func(w channel.Writer) error {
			return w.CreateMany(ctx, &created)
		})).To(Succeed())
		limit.Store(svc.CountLimited() - 2)
	})

	Describe("Over the limit", func() {
		It("Should retrieve every channel", func(ctx SpecContext) {
			var stored []channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(channel.KeysFromChannels(created)...)).
				Entries(&stored).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(stored).To(HaveLen(len(created)))
		})

		It("Should find a stored channel by name", func(ctx SpecContext) {
			found := channel.Channel{
				Handle:   created[2].Handle,
				DataType: telem.Float64T,
			}
			Expect(write(ctx, func(w channel.Writer) error {
				return w.Create(ctx, &found, channel.RetrieveIfExists())
			})).To(Succeed())
			Expect(found.Key()).To(Equal(created[2].Key()))
		})

		It("Should refuse a new channel", func(ctx SpecContext) {
			next := newStored()
			Expect(write(ctx, func(w channel.Writer) error {
				return w.Create(ctx, &next)
			})).To(MatchError(errLimit))
		})

		It("Should create a virtual channel", func(ctx SpecContext) {
			virtual := channel.Channel{
				Handle:   channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(write(ctx, func(w channel.Writer) error {
				return w.Create(ctx, &virtual)
			})).To(Succeed())
		})
	})

	Describe("RecheckLimit", func() {
		It("Should report each change of the limit while Run runs", func(
			ctx SpecContext,
		) {
			StartRun(svc.Run)
			svc.RecheckLimit()
			Eventually(limitStatus).WithContext(ctx).Should(HaveLen(1))
			limit.Store(1 << 19)
			svc.RecheckLimit()
			Eventually(limitStatus).WithContext(ctx).Should(BeEmpty())
		})

		It("Should report a change from before Run", func(ctx SpecContext) {
			svc.RecheckLimit()
			svc.RecheckLimit()
			Expect(limitStatus(ctx)).To(BeEmpty())
			StartRun(svc.Run)
			Eventually(limitStatus).WithContext(ctx).Should(HaveLen(1))
		})

		It("Should log a report that fails", func(ctx SpecContext) {
			Expect(svc.ReportLimit(ctx)).To(Succeed())
			holdStatus(ctx, node.DB, limitStatus(ctx)[0].Key)
			limit.Store(1 << 19)
			StartRun(svc.Run)
			svc.RecheckLimit()
			Eventually(func() []observer.LoggedEntry {
				return logs.FilterMessage("failed to report the channel limit").All()
			}).Should(HaveLen(1))
			Expect(limitStatus(ctx)).To(HaveLen(1))
		})
	})

	Describe("ReportLimit", func() {
		It("Should raise a warning status over the limit", func(ctx SpecContext) {
			Expect(svc.ReportLimit(ctx)).To(Succeed())
			found := limitStatus(ctx)
			Expect(found).To(HaveLen(1))
			Expect(found[0].Variant).To(Equal(status.VariantWarning))
			Expect(found[0].Message).To(Equal("Channels exceed the license limit"))
			Expect(found[0].Description).To(HaveSuffix(
				stringer.Sentence(errLimit.Error()),
			))
		})

		It("Should delete the status under the limit", func(ctx SpecContext) {
			Expect(svc.ReportLimit(ctx)).To(Succeed())
			limit.Store(1 << 19)
			Expect(svc.ReportLimit(ctx)).To(Succeed())
			Expect(limitStatus(ctx)).To(BeEmpty())
		})

		It("Should delete the status when a delete brings the count under the limit",
			func(ctx SpecContext) {
				Expect(svc.ReportLimit(ctx)).To(Succeed())
				Expect(write(ctx, func(w channel.Writer) error {
					return w.Delete(ctx, created[0].Key(), false)
				})).To(Succeed())
				Expect(limitStatus(ctx)).To(HaveLen(1))
				Expect(write(ctx, func(w channel.Writer) error {
					return w.Delete(ctx, created[1].Key(), false)
				})).To(Succeed())
				Expect(limitStatus(ctx)).To(BeEmpty())
			})

		It("Should delete the status when deletes in one transaction bring the count "+
			"under the limit", func(ctx SpecContext) {
			Expect(svc.ReportLimit(ctx)).To(Succeed())
			Expect(write(ctx, func(w channel.Writer) error {
				if err := w.Delete(ctx, created[0].Key(), false); err != nil {
					return err
				}
				return w.Delete(ctx, created[1].Key(), false)
			})).To(Succeed())
			Expect(limitStatus(ctx)).To(BeEmpty())
		})

		It("Should keep the status when a delete names one channel twice",
			func(ctx SpecContext) {
				Expect(svc.ReportLimit(ctx)).To(Succeed())
				Expect(write(ctx, func(w channel.Writer) error {
					return w.DeleteManyByHandles(
						ctx,
						[]string{created[0].Handle, created[0].Handle},
						false,
					)
				})).To(Succeed())
				Expect(limitStatus(ctx)).To(HaveLen(1))
			})

		It("Should keep the status when a delete rolls back", func(ctx SpecContext) {
			Expect(svc.ReportLimit(ctx)).To(Succeed())
			rollback := errors.New("rollback")
			Expect(write(ctx, func(w channel.Writer) error {
				if err := w.Delete(ctx, created[0].Key(), false); err != nil {
					return err
				}
				if err := w.Delete(ctx, created[1].Key(), false); err != nil {
					return err
				}
				return rollback
			})).To(MatchError(rollback))
			Expect(limitStatus(ctx)).To(HaveLen(1))
			Expect(write(ctx, func(w channel.Writer) error {
				return w.Delete(ctx, created[0].Key(), false)
			})).To(Succeed())
			Expect(write(ctx, func(w channel.Writer) error {
				return w.Delete(ctx, created[1].Key(), false)
			})).To(Succeed())
			Expect(limitStatus(ctx)).To(BeEmpty())
		})
	})
})

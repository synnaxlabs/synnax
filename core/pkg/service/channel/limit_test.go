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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Channel limit", func() {
	var (
		node      testutil.Node
		svc       *channel.Service
		statusSvc *status.Service
		limit     atomic.Uint32
		created   []channel.Channel
		errLimit  = errors.New("channel limit exceeded")
	)
	newIndex := func() channel.Channel {
		return channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
	}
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
		limit.Store(1 << 19)
		cfg.Limit = func(n types.Uint20) error {
			if uint32(n) > limit.Load() {
				return errLimit
			}
			return nil
		}
		svc = MustOpen(channel.OpenService(ctx, cfg))
		created = lo.Times(3, func(int) channel.Channel { return newIndex() })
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
				Name:     created[2].Name,
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(write(ctx, func(w channel.Writer) error {
				return w.Create(ctx, &found, channel.RetrieveIfNameExists())
			})).To(Succeed())
			Expect(found.Key()).To(Equal(created[2].Key()))
		})

		It("Should refuse a new channel", func(ctx SpecContext) {
			next := newIndex()
			Expect(write(ctx, func(w channel.Writer) error {
				return w.Create(ctx, &next)
			})).To(MatchError(errLimit))
		})

		It("Should create a virtual channel", func(ctx SpecContext) {
			virtual := channel.Channel{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(write(ctx, func(w channel.Writer) error {
				return w.Create(ctx, &virtual)
			})).To(Succeed())
		})
	})

	Describe("ReportLimit", func() {
		It("Should raise a warning status over the limit", func(ctx SpecContext) {
			Expect(svc.ReportLimit(ctx)).To(Succeed())
			found := limitStatus(ctx)
			Expect(found).To(HaveLen(1))
			Expect(found[0].Variant).To(Equal(status.VariantWarning))
			Expect(found[0].Message).To(Equal("Channels exceed the license limit"))
			Expect(found[0].Description).To(HaveSuffix(errLimit.Error()))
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
					return w.DeleteManyByNames(
						ctx,
						[]string{created[0].Name, created[0].Name},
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

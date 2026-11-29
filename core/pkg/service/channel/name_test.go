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
	"fmt"
	"sync"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Unique names", Ordered, func() {
	var (
		db     *gorp.DB
		svc    *channel.Service
		folder group.Group
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		cfg, groupSvc := serviceConfig(ctx, node, node.DB)
		// The index applies whatever the old name validation flag says.
		cfg.ValidateNames = new(false)
		svc = MustOpen(channel.OpenService(ctx, cfg))
		folder = MustSucceed(
			groupSvc.CreateOrRetrieve(ctx, "Names", resource.TypeChannel),
		)
	})
	create := func(ctx SpecContext, ch *channel.Channel) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, ch)
		})
	}
	virtual := func(name string) channel.Channel {
		return channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
	}
	// storeName writes name to the channel with key k past the writer, as a Core that
	// ran with the old flag could store a duplicate.
	storeName := func(ctx SpecContext, k channel.Key, name string) {
		GinkgoHelper()
		var ch channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		ch.Name = name
		Expect(gorp.WrapWriter[channel.Key, channel.Channel](db).Set(ctx, ch)).
			To(Succeed())
	}
	rename := func(ctx SpecContext, k channel.Key, name string) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Rename(ctx, k, name, false)
		})
	}
	move := func(ctx SpecContext, k channel.Key, g *group.Key) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).SetGroup(ctx, g, k)
		})
	}

	It("Should refuse a name that a channel in another folder holds", func(
		ctx SpecContext,
	) {
		first := virtual("pt_unique_01")
		Expect(create(ctx, &first)).To(Succeed())
		second := virtual("pt_unique_01")
		second.Group = &folder.Key
		Expect(create(ctx, &second)).To(MatchError(
			ContainSubstring("channel with name 'pt_unique_01' already exists"),
		))
		other := virtual(UniqueChannelName())
		Expect(create(ctx, &other)).To(Succeed())
		Expect(rename(ctx, other.Key(), "pt_unique_01")).To(MatchError(
			ContainSubstring("channel with name 'pt_unique_01' already exists"),
		))
	})

	It("Should refuse two channels with one name in one create", func(
		ctx SpecContext,
	) {
		chs := []channel.Channel{virtual("pt_batch_01"), virtual("pt_batch_01")}
		err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, &chs)
		})
		Expect(err).To(MatchError(
			ContainSubstring("duplicate channel name 'pt_batch_01' in request"),
		))
		pathErr, ok := errors.AsType[validate.PathError](err)
		Expect(ok).To(BeTrue())
		Expect(pathErr.Path).To(Equal([]string{"1", "name"}))
	})

	It("Should refuse two new channels of one name in two folders before any key",
		func(ctx SpecContext) {
			first := virtual(UniqueChannelName())
			Expect(create(ctx, &first)).To(Succeed())
			name := UniqueChannelName()
			inFolder := virtual(name)
			inFolder.Group = &folder.Key
			chs := []channel.Channel{inFolder, virtual(name)}
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).CreateMany(ctx, &chs)
			})
			Expect(err).To(MatchError(ContainSubstring(
				fmt.Sprintf("duplicate channel name '%s' in request", name),
			)))
			pathErr := MustBeOk(errors.AsType[validate.PathError](err))
			Expect(pathErr.Path).To(Equal([]string{"1", "name"}))
			next := virtual(UniqueChannelName())
			Expect(create(ctx, &next)).To(Succeed())
			Expect(next.LocalKey).To(Equal(first.LocalKey + 1))
		})

	It("Should use no channel key on a create into a taken name", func(
		ctx SpecContext,
	) {
		first := virtual(UniqueChannelName())
		Expect(create(ctx, &first)).To(Succeed())
		taken := virtual(first.Name)
		Expect(create(ctx, &taken)).To(MatchError(ContainSubstring(
			fmt.Sprintf("channel with name '%s' already exists", first.Name),
		)))
		next := virtual(UniqueChannelName())
		Expect(create(ctx, &next)).To(Succeed())
		Expect(next.LocalKey).To(Equal(first.LocalKey + 1))
	})

	It("Should use no channel key on a create of 100 channels with one taken name",
		func(ctx SpecContext) {
			first := virtual(UniqueChannelName())
			Expect(create(ctx, &first)).To(Succeed())
			chs := make([]channel.Channel, 100)
			for i := range chs {
				chs[i] = virtual(UniqueChannelName())
			}
			chs[50].Name = first.Name
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).CreateMany(ctx, &chs)
			})
			Expect(err).To(MatchError(ContainSubstring(
				fmt.Sprintf("channel with name '%s' already exists", first.Name),
			)))
			pathErr, ok := errors.AsType[validate.PathError](err)
			Expect(ok).To(BeTrue())
			Expect(pathErr.Path).To(Equal([]string{"50", "name"}))
			next := virtual(UniqueChannelName())
			Expect(create(ctx, &next)).To(Succeed())
			Expect(next.LocalKey).To(Equal(first.LocalKey + 1))
		})

	It("Should fail one of two concurrent creates into one name", func(
		ctx SpecContext,
	) {
		name := UniqueChannelName()
		var (
			wg   sync.WaitGroup
			errs = make([]error, 2)
		)
		for i := range errs {
			wg.Go(func() {
				ch := virtual(name)
				errs[i] = create(ctx, &ch)
			})
		}
		wg.Wait()
		Expect(lo.Compact(errs)).To(ConsistOf(MatchError(ContainSubstring(
			fmt.Sprintf("channel with name '%s' already exists", name),
		))))
		Expect(svc.NewRetrieve().
			Where(channel.MatchNames(name)).
			Count(ctx, db)).To(Equal(1))
	})

	It("Should refuse a rename of two channels to one name", func(ctx SpecContext) {
		a, b := virtual(UniqueChannelName()), virtual(UniqueChannelName())
		Expect(create(ctx, &a)).To(Succeed())
		Expect(create(ctx, &b)).To(Succeed())
		name := UniqueChannelName()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).RenameMany(
				ctx,
				[]channel.Key{a.Key(), b.Key()},
				[]string{name, name},
				false,
			)
		})).To(MatchError(
			ContainSubstring(
				fmt.Sprintf("duplicate channel name '%s' in request", name),
			),
		))
	})

	DescribeTable(
		"Should refuse a rename to the name that another channel of the request holds",
		func(ctx SpecContext, higherFirst bool) {
			a, b := virtual(UniqueChannelName()), virtual(UniqueChannelName())
			Expect(create(ctx, &a)).To(Succeed())
			Expect(create(ctx, &b)).To(Succeed())
			holder, other := a, b
			if higherFirst {
				holder, other = b, a
			}
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).RenameMany(
					ctx,
					[]channel.Key{holder.Key(), other.Key()},
					[]string{UniqueChannelName(), holder.Name},
					false,
				)
			})
			Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
				"channel with name '%s' already exists",
				holder.Name,
			))))
			pathErr, ok := errors.AsType[validate.PathError](err)
			Expect(ok).To(BeTrue())
			Expect(pathErr.Path).To(Equal([]string{"1", "name"}))
		},
		Entry("with the lower key first", false),
		Entry("with the higher key first", true),
	)

	It("Should name the position of a clashing channel in a create of many", func(
		ctx SpecContext,
	) {
		taken := virtual(UniqueChannelName())
		Expect(create(ctx, &taken)).To(Succeed())
		chs := []channel.Channel{virtual(UniqueChannelName()), virtual(taken.Name)}
		err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateMany(ctx, &chs)
		})
		Expect(err).To(MatchError(validate.ErrValidation))
		pathErr, ok := errors.AsType[validate.PathError](err)
		Expect(ok).To(BeTrue())
		Expect(pathErr.Path).To(Equal([]string{"1", "name"}))
	})

	It("Should keep each holder of a stored duplicate writable", func(ctx SpecContext) {
		a, b := virtual(UniqueChannelName()), virtual(UniqueChannelName())
		Expect(create(ctx, &a)).To(Succeed())
		Expect(create(ctx, &b)).To(Succeed())
		storeName(ctx, a.Key(), "dup_flag")
		storeName(ctx, b.Key(), "dup_flag")
		Expect(move(ctx, b.Key(), &folder.Key)).To(Succeed())
		Expect(rename(ctx, b.Key(), "dup_flag_2")).To(Succeed())
		Expect(rename(ctx, b.Key(), "dup_flag")).To(MatchError(
			ContainSubstring("channel with name 'dup_flag' already exists"),
		))
	})
})

var _ = Describe("Name normalization", func() {
	const decomposed, composed = "cafe\u0301", "caf\u00e9"
	byName := func(f filter.String) channel.Where { return channel.Where{Name: &f} }
	DescribeTable("NormalizeWhere",
		func(in, expected channel.Where) {
			Expect(channel.NormalizeWhere(in)).To(Equal(expected))
		},
		Entry(
			"a contains match",
			byName(filter.String{Contains: new(decomposed)}),
			byName(filter.String{Contains: new(composed)}),
		),
		Entry(
			"a starts-with match",
			byName(filter.String{StartsWith: new(decomposed)}),
			byName(filter.String{StartsWith: new(composed)}),
		),
		Entry(
			"a regular expression, which stays as it is",
			byName(filter.String{Regex: new(decomposed)}),
			byName(filter.String{Regex: new(decomposed)}),
		),
		Entry(
			"a name in an and",
			channel.Where{
				And: []channel.Where{byName(filter.String{Eq: new(decomposed)})},
			},
			channel.Where{
				And: []channel.Where{byName(filter.String{Eq: new(composed)})},
			},
		),
		Entry(
			"a name in an or",
			channel.Where{
				Or: []channel.Where{byName(filter.String{Eq: new(decomposed)})},
			},
			channel.Where{
				Or: []channel.Where{byName(filter.String{Eq: new(composed)})},
			},
		),
		Entry(
			"a name in a not",
			channel.Where{Not: new(byName(filter.String{Eq: new(decomposed)}))},
			channel.Where{Not: new(byName(filter.String{Eq: new(composed)}))},
		),
	)

	Describe("NormalizeNames", func() {
		It("Should return each name in NFC and leave the names it takes as they are",
			func() {
				names := []string{"pt", decomposed}
				Expect(channel.NormalizeNames(names)).
					To(Equal([]string{"pt", composed}))
				Expect(names).To(Equal([]string{"pt", decomposed}))
			})

		It("Should return the names it takes, with no allocation, when each is in NFC",
			func() {
				names := []string{"pt", composed}
				var out []string
				Expect(testing.AllocsPerRun(10, func() {
					out = channel.NormalizeNames(names)
				})).To(BeZero())
				Expect(&out[0]).To(BeIdenticalTo(&names[0]))
			})
	})
})

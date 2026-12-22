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
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Unique names", Ordered, func() {
	var (
		db     *gorp.DB
		svc    *channel.Service
		folder group.Group
		groups *group.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		var cfg channel.ServiceConfig
		cfg, groups = serviceConfig(ctx, node, node.DB)
		svc = MustOpen(channel.OpenService(ctx, cfg))
		folder = MustSucceed(
			groups.CreateOrRetrieve(ctx, "Names", resource.TypeChannel),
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
		Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &ch)).
			To(Succeed())
	}
	createAgain := func(ctx SpecContext, ch *channel.Channel) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, ch, channel.RetrieveIfNameExists())
		})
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

	It("Should give channels in two folders one name", func(ctx SpecContext) {
		first := virtual("pt_unique_01")
		Expect(create(ctx, &first)).To(Succeed())
		second := virtual("pt_unique_01")
		second.Group = &folder.Key
		Expect(create(ctx, &second)).To(Succeed())
		other := virtual(UniqueChannelName())
		Expect(create(ctx, &other)).To(Succeed())
		Expect(rename(ctx, other.Key(), "pt_unique_01")).To(MatchError(ContainSubstring(
			"a channel named pt_unique_01 already exists",
		)))
		Expect(move(ctx, other.Key(), &folder.Key)).To(Succeed())
		Expect(rename(ctx, other.Key(), "pt_unique_01")).To(MatchError(ContainSubstring(
			"a channel named pt_unique_01 already exists in the same group",
		)))
		Expect(svc.NewRetrieve().
			Where(channel.MatchNames("pt_unique_01")).
			Count(ctx, db)).To(Equal(2))
	})

	DescribeTable(
		"Should retrieve on a create again the channel of its name in its folder",
		func(ctx SpecContext, inFolder bool) {
			name := UniqueChannelName()
			top, grouped := virtual(name), virtual(name)
			grouped.Group = &folder.Key
			Expect(create(ctx, &top)).To(Succeed())
			Expect(create(ctx, &grouped)).To(Succeed())
			expected, again := top, virtual(name)
			if inFolder {
				expected, again.Group = grouped, &folder.Key
			}
			Expect(createAgain(ctx, &again)).To(Succeed())
			Expect(again.Key()).To(Equal(expected.Key()))
		},
		Entry("at the top level", false),
		Entry("in a folder", true),
	)

	It("Should create a top-level channel again when only a folder holds its name",
		func(ctx SpecContext) {
			grouped := virtual(UniqueChannelName())
			grouped.Group = &folder.Key
			Expect(create(ctx, &grouped)).To(Succeed())
			again := virtual(grouped.Name)
			Expect(createAgain(ctx, &again)).To(Succeed())
			Expect(again.Key()).ToNot(Equal(grouped.Key()))
			Expect(again.Group).To(BeNil())
		})

	DescribeTable(
		"Should refuse two channels with one name in one folder in one create",
		func(ctx SpecContext, inFolder bool) {
			name := UniqueChannelName()
			chs := []channel.Channel{virtual(name), virtual(name)}
			if inFolder {
				chs[0].Group, chs[1].Group = &folder.Key, &folder.Key
			}
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).CreateMany(ctx, &chs)
			})
			Expect(err).To(MatchError(ContainSubstring(
				fmt.Sprintf("duplicate channel name '%s' in request", name),
			)))
			pathErr, ok := errors.AsType[validate.PathError](err)
			Expect(ok).To(BeTrue())
			Expect(pathErr.Path).To(Equal([]string{"1", "name"}))
		},
		Entry("at the top level", false),
		Entry("in a folder", true),
	)

	It("Should create two channels of one name in two folders in one request",
		func(ctx SpecContext) {
			name := UniqueChannelName()
			inFolder := virtual(name)
			inFolder.Group = &folder.Key
			chs := []channel.Channel{inFolder, virtual(name)}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(Succeed())
			var stored []channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchNames(name)).
				Entries(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored).To(ConsistOf(
				HaveField("Group", HaveValue(Equal(folder.Key))),
				HaveField("Group", BeNil()),
			))
		})

	DescribeTable(
		"Should use no channel key on a create into a name taken in its folder",
		func(ctx SpecContext, inFolder bool, where string) {
			first := virtual(UniqueChannelName())
			if inFolder {
				first.Group = &folder.Key
			}
			Expect(create(ctx, &first)).To(Succeed())
			taken := virtual(first.Name)
			taken.Group = first.Group
			Expect(create(ctx, &taken)).To(MatchError(ContainSubstring(
				fmt.Sprintf(
					"a channel named %s already exists%s",
					first.Name,
					where,
				),
			)))
			next := virtual(UniqueChannelName())
			Expect(create(ctx, &next)).To(Succeed())
			Expect(next.LocalKey).To(Equal(first.LocalKey + 1))
		},
		Entry("at the top level", false, ""),
		Entry("in a folder", true, " in the same group"),
	)

	DescribeTable(
		"Should use no channel key on a create into a name that a folder holds",
		func(ctx SpecContext, inFolder bool, where string) {
			first := virtual(UniqueChannelName())
			Expect(create(ctx, &first)).To(Succeed())
			name := UniqueChannelName()
			holder := group.Group{Name: name, Scope: resource.TypeChannel}
			taken := virtual(name)
			if inFolder {
				holder.Parent = new(group.ResourceID(folder.Key))
				taken.Group = &folder.Key
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &holder)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return groups.NewWriter(tx).Delete(ctx, holder.Key)
				})).To(Succeed())
			})
			Expect(create(ctx, &taken)).To(MatchError(fmt.Sprintf(
				"0.name: a group named %s already exists%s",
				name,
				where,
			)))
			next := virtual(UniqueChannelName())
			Expect(create(ctx, &next)).To(Succeed())
			Expect(next.LocalKey).To(Equal(first.LocalKey + 1))
		},
		Entry("at the top level", false, ""),
		Entry("in a folder", true, " in the same group"),
	)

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
			Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf(
				"a channel named %s already exists",
				first.Name,
			))))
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
			fmt.Sprintf("a channel named %s already exists", name),
		))))
		Expect(svc.NewRetrieve().
			Where(channel.MatchNames(name)).
			Count(ctx, db)).To(Equal(1))
	})

	Describe("CheckRename", func() {
		It("Should return the error of the rename for a taken name", func(
			ctx SpecContext,
		) {
			other, live := virtual(UniqueChannelName()), virtual(UniqueChannelName())
			Expect(create(ctx, &other)).To(Succeed())
			Expect(create(ctx, &live)).To(Succeed())
			refused := MatchError(fmt.Sprintf(
				"0.name: a channel named %s already exists",
				other.Name,
			))
			Expect(svc.CheckRename(ctx, db, live.Key(), other.Name, nil)).To(refused)
			Expect(rename(ctx, live.Key(), other.Name)).To(refused)
		})

		It("Should accept a free name, and the name that the channel holds", func(
			ctx SpecContext,
		) {
			live := virtual(UniqueChannelName())
			Expect(create(ctx, &live)).To(Succeed())
			Expect(svc.CheckRename(ctx, db, live.Key(), UniqueChannelName(), nil)).
				To(Succeed())
			Expect(svc.CheckRename(ctx, db, live.Key(), live.Name, nil)).To(Succeed())
		})

		It("Should ask allowed for the holder, and accept a hidden one", func(
			ctx SpecContext,
		) {
			other, live := virtual(UniqueChannelName()), virtual(UniqueChannelName())
			Expect(create(ctx, &other)).To(Succeed())
			Expect(create(ctx, &live)).To(Succeed())
			var asked []resource.ID
			Expect(svc.CheckRename(ctx, db, live.Key(), other.Name, func(
				id resource.ID,
			) (bool, error) {
				asked = append(asked, id)
				return false, nil
			})).To(Succeed())
			Expect(asked).To(Equal([]resource.ID{channel.ResourceID(other.Key())}))
		})

		It("Should return the error of allowed", func(ctx SpecContext) {
			other, live := virtual(UniqueChannelName()), virtual(UniqueChannelName())
			Expect(create(ctx, &other)).To(Succeed())
			Expect(create(ctx, &live)).To(Succeed())
			failed := errors.New("access check failed")
			Expect(svc.CheckRename(ctx, db, live.Key(), other.Name, func(
				resource.ID,
			) (bool, error) {
				return false, failed
			})).To(MatchError(failed))
		})

		It("Should refuse an empty name and a built-in channel", func(
			ctx SpecContext,
		) {
			live, builtin := virtual(UniqueChannelName()), virtual(UniqueChannelName())
			Expect(create(ctx, &live)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Declare(ctx, &builtin)
			})).To(Succeed())
			Expect(svc.CheckRename(ctx, db, live.Key(), "", nil)).
				To(MatchError(validate.ErrValidation))
			Expect(svc.CheckRename(ctx, db, builtin.Key(), UniqueChannelName(), nil)).
				To(MatchError(ContainSubstring("can't rename built-in channel")))
		})

		DescribeTable("Should accept a name that Arc writes in quotes", func(
			ctx SpecContext,
			suffix string,
		) {
			live := virtual(UniqueChannelName())
			Expect(create(ctx, &live)).To(Succeed())
			next := UniqueChannelName() + suffix
			Expect(svc.CheckRename(ctx, db, live.Key(), next, nil)).To(Succeed())
			Expect(rename(ctx, live.Key(), next)).To(Succeed())
		},
			Entry("a space", " pressure"),
			Entry("a dash", "-01"),
			Entry("a quote", "'s"),
		)

		DescribeTable("Should return the error of the rename for a refused name", func(
			ctx SpecContext,
			next string,
		) {
			live := virtual(UniqueChannelName())
			Expect(create(ctx, &live)).To(Succeed())
			refused := MatchError(
				ContainSubstring("0.name: '" + next + "' " + nameRule),
			)
			Expect(svc.CheckRename(ctx, db, live.Key(), next, nil)).To(refused)
			Expect(rename(ctx, live.Key(), next)).To(refused)
		},
			Entry("a dot", "tank.pressure"),
			Entry("only a space", " "),
			Entry("an invisible character", "tank\u200Bpressure"),
		)

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			gone := virtual(UniqueChannelName())
			Expect(create(ctx, &gone)).To(Succeed())
			Expect(svc.CheckRename(ctx, db, gone.Key()+1000, "free", nil)).
				To(MatchError(query.ErrNotFound))
		})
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
				"a channel named %s already exists",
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
		Expect(rename(ctx, b.Key(), "dup_flag")).To(Succeed())
		Expect(move(ctx, b.Key(), nil)).To(MatchError(ContainSubstring(
			"a channel named dup_flag already exists",
		)))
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
})

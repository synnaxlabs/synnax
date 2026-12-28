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
	"strconv"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const nameRule = "must hold a visible character, and no '.' or invisible character"

var _ = Describe("Names", Ordered, ContinueOnFailure, func() {
	var (
		x      fixture
		folder *group.Key
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		x = openFixture(ctx)
		folder = x.folder(ctx, UniqueChannelName(), nil)
	})
	// place returns folder, or nil for the top level.
	place := func(inFolder bool) *group.Key {
		if inFolder {
			return folder
		}
		return nil
	}
	createAgain := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := virtualIn(name, g)
		Expect(x.create(ctx, &ch, channel.RetrieveIfNameExists())).To(Succeed())
		return ch
	}
	applyRename := func(ctx SpecContext, k channel.Key, name string) error {
		return x.apply(ctx, k, channel.NewRenameAction(
			channel.RenamePayload{Name: name},
		))
	}
	taken := func(name string) OmegaMatcher {
		return MatchError(ContainSubstring(
			takenText("channel", name, nil),
		))
	}

	Describe("Create", func() {
		It("Should give channels in two folders one name", func(ctx SpecContext) {
			name := UniqueChannelName()
			Expect(x.createMany(ctx, virtualIn(name, folder), virtualIn(name, nil))).
				To(Succeed())
			var stored []channel.Channel
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchNames(name)).
				Entries(&stored).
				Exec(ctx, x.db)).To(Succeed())
			Expect(stored).To(ConsistOf(
				HaveField("Group", Equal(folder)),
				HaveField("Group", BeNil()),
			))
			other := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.rename(ctx, other.Key(), name)).To(taken(name))
			Expect(x.move(ctx, folder, other.Key())).To(Succeed())
			Expect(x.rename(ctx, other.Key(), name)).To(SatisfyAll(
				taken(name),
				MatchError(HaveSuffix(" in the same group")),
			))
		})

		DescribeTable("Should retrieve the channel of its name in its folder again",
			func(ctx SpecContext, inFolder, first bool) {
				name := UniqueChannelName()
				if !first {
					x.createIn(ctx, name, place(!inFolder))
				}
				expected := x.createIn(ctx, name, place(inFolder))
				if first {
					x.createIn(ctx, name, place(!inFolder))
				}
				Expect(createAgain(ctx, name, place(inFolder)).Key()).
					To(Equal(expected.Key()))
			},
			Entry("at the top level, made first", false, true),
			Entry("at the top level, made last", false, false),
			Entry("in a folder, made last", true, false),
			Entry("in a folder, made first", true, true),
		)

		It("Should create a top-level channel again when only a folder holds its name",
			func(ctx SpecContext) {
				grouped := x.createIn(ctx, UniqueChannelName(), folder)
				again := createAgain(ctx, grouped.Name, nil)
				Expect(again.Key().Assigned()).To(BeTrue())
				Expect(again.Key()).ToNot(Equal(grouped.Key()))
				Expect(again.Group).To(BeNil())
			})

		DescribeTable("Should refuse one name twice in one folder in one create",
			func(ctx SpecContext, inFolder bool, suffix string) {
				name := UniqueChannelName()
				Expect(x.createMany(
					ctx,
					virtualIn(name+"\u00E9", place(inFolder)),
					virtualIn(name+suffix, place(inFolder)),
				)).To(SatisfyAll(
					MatchError(ContainSubstring(
						"duplicate channel name '"+name+"\u00E9' in request",
					)),
					refusedAt(1),
				))
			},
			Entry("at the top level", false, "\u00E9"),
			Entry("in a folder", true, "\u00E9"),
			Entry("in another normal form", false, "e\u0301"),
		)

		It("Should name the position of a taken name", func(ctx SpecContext) {
			held := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.createMany(
				ctx,
				virtualIn(UniqueChannelName(), nil),
				virtualIn(held.Name, nil),
			)).To(refusedAt(1))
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
					ch := virtualIn(name, nil)
					errs[i] = x.create(ctx, &ch)
				})
			}
			wg.Wait()
			Expect(lo.Compact(errs)).To(ConsistOf(taken(name)))
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchNames(name)).
				Count(ctx, x.db)).To(Equal(1))
		})

		It("Should refuse one name twice in one transaction and free it after", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			a, b := virtualIn(name, nil), virtualIn(name, nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				if err := w.Create(ctx, &a); err != nil {
					return err
				}
				return w.Create(ctx, &b)
			})).To(taken(name))
			x.createIn(ctx, name, nil)
		})

		It("Should keep leading and trailing spaces as a distinct name", func(
			ctx SpecContext,
		) {
			a := x.createIn(ctx, UniqueChannelName(), nil)
			b := x.createIn(ctx, " "+a.Name+" ", nil)
			Expect(x.stored(ctx, b.Key()).Name).To(Equal(" " + a.Name + " "))
		})

		It("Should give Arc the channel at the top level of a name in two folders",
			func(ctx SpecContext) {
				name := UniqueChannelName()
				x.createIn(ctx, name, folder)
				top := x.createIn(ctx, name, nil)
				sym := MustSucceed(resolver.New(x.svc, x.db, nil).Resolve(ctx, name))
				Expect(channel.Key(sym.ID)).To(Equal(top.Key()))
			})
	})

	Describe("CheckRename", func() {
		It("Should refuse a taken name as the rename and Apply do", func(
			ctx SpecContext,
		) {
			other := x.createIn(ctx, UniqueChannelName(), nil)
			live := x.createIn(ctx, UniqueChannelName(), nil)
			refused := MatchError("0.name: " + takenText("channel", other.Name, nil))
			Expect(x.svc.CheckRename(ctx, x.db, live.Key(), other.Name, nil)).
				To(refused)
			Expect(x.rename(ctx, live.Key(), other.Name)).To(refused)
			Expect(applyRename(ctx, live.Key(), other.Name)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				taken(other.Name),
			))
		})

		It("Should accept a free name, and the name that the channel holds", func(
			ctx SpecContext,
		) {
			live := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.svc.CheckRename(ctx, x.db, live.Key(), UniqueChannelName(), nil)).
				To(Succeed())
			Expect(x.svc.CheckRename(ctx, x.db, live.Key(), live.Name, nil)).
				To(Succeed())
		})

		It("Should ask allowed for the holder, and accept a hidden one", func(
			ctx SpecContext,
		) {
			other := x.createIn(ctx, UniqueChannelName(), nil)
			live := x.createIn(ctx, UniqueChannelName(), nil)
			var asked []resource.ID
			Expect(x.svc.CheckRename(ctx, x.db, live.Key(), other.Name, func(
				id resource.ID,
			) (bool, error) {
				asked = append(asked, id)
				return false, nil
			})).To(Succeed())
			Expect(asked).To(Equal([]resource.ID{channel.ResourceID(other.Key())}))
		})

		It("Should return the error of allowed", func(ctx SpecContext) {
			other := x.createIn(ctx, UniqueChannelName(), nil)
			live := x.createIn(ctx, UniqueChannelName(), nil)
			failed := errors.New("access check failed")
			Expect(x.svc.CheckRename(ctx, x.db, live.Key(), other.Name, func(
				resource.ID,
			) (bool, error) {
				return false, failed
			})).To(MatchError(failed))
		})

		It("Should refuse an empty name and a built-in channel", func(
			ctx SpecContext,
		) {
			live := x.createIn(ctx, UniqueChannelName(), nil)
			builtin := virtualIn(UniqueChannelName(), nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				return w.Declare(ctx, &builtin)
			})).To(Succeed())
			required := SatisfyAll(
				refusedAt(0),
				MatchError(ContainSubstring("name: required")),
			)
			Expect(x.rename(ctx, live.Key(), "")).To(required)
			Expect(x.svc.CheckRename(ctx, x.db, live.Key(), "", nil)).To(required)
			Expect(x.svc.CheckRename(
				ctx, x.db, builtin.Key(), UniqueChannelName(), nil,
			)).To(MatchError(ContainSubstring("can't rename built-in channel")))
		})

		DescribeTable("Should accept a name that Arc writes in quotes", func(
			ctx SpecContext,
			suffix string,
		) {
			live := x.createIn(ctx, UniqueChannelName(), nil)
			next := UniqueChannelName() + suffix
			Expect(x.svc.CheckRename(ctx, x.db, live.Key(), next, nil)).To(Succeed())
			Expect(x.rename(ctx, live.Key(), next)).To(Succeed())
		},
			Entry("a space", " pressure"),
			Entry("a dash", "-01"),
			Entry("a quote", "'s"),
		)

		DescribeTable("Should refuse a name that breaks the rule on each write", func(
			ctx SpecContext,
			next string,
		) {
			live, created := x.createIn(ctx, UniqueChannelName(), nil),
				virtualIn(next, nil)
			refused := MatchError(
				ContainSubstring("0.name: '" + next + "' " + nameRule),
			)
			Expect(x.create(ctx, &created)).To(refused)
			Expect(applyRename(ctx, live.Key(), next)).To(refused)
			Expect(x.svc.CheckRename(ctx, x.db, live.Key(), next, nil)).To(refused)
			Expect(x.rename(ctx, live.Key(), next)).To(refused)
		},
			Entry("a dot", "tank.pressure"),
			Entry("a dot beside a letter outside ASCII", "tank\u00E9.pressure"),
			Entry("only a space", " "),
			Entry("an invisible character", "tank\u200Bpressure"),
		)

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			gone := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.svc.CheckRename(
				ctx, x.db, gone.Key()+1000, UniqueChannelName(), nil,
			)).To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Rename", func() {
		It("Should refuse two channels to one name", func(ctx SpecContext) {
			a := x.createIn(ctx, UniqueChannelName(), nil)
			b := x.createIn(ctx, UniqueChannelName(), nil)
			name := UniqueChannelName()
			Expect(x.renameMany(ctx, []channel.Key{a.Key(), b.Key()}, name, name)).
				To(MatchError(ContainSubstring(
					"duplicate channel name '" + name + "' in request",
				)))
		})

		DescribeTable(
			"Should refuse the name that another channel of the request holds",
			func(ctx SpecContext, holderKeyFirst, holderFirst bool) {
				holder := x.createIn(ctx, UniqueChannelName(), nil)
				other := x.createIn(ctx, UniqueChannelName(), nil)
				Expect(holder.Key()).To(BeNumerically("<", other.Key()))
				if !holderKeyFirst {
					holder, other = other, holder
				}
				keys := []channel.Key{other.Key(), holder.Key()}
				names, position := []string{holder.Name, UniqueChannelName()}, 0
				if holderFirst {
					keys[0], keys[1] = keys[1], keys[0]
					names[0], names[1] = names[1], names[0]
					position = 1
				}
				Expect(x.renameMany(ctx, keys, names...)).
					To(SatisfyAll(taken(holder.Name), refusedAt(position)))
			},
			Entry("the lower key, first in the request", true, true),
			Entry("the higher key, first in the request", false, true),
			Entry("the lower key, last in the request", true, false),
			Entry("the higher key, last in the request", false, false),
		)

		It("Should refuse a swap in one request", func(ctx SpecContext) {
			a := x.createIn(ctx, UniqueChannelName(), nil)
			b := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.renameMany(
				ctx,
				[]channel.Key{a.Key(), b.Key()},
				b.Name, a.Name,
			)).To(MatchError(ContainSubstring("already exists")))
		})

		It("Should swap two names through a free name in one transaction", func(
			ctx SpecContext,
		) {
			a := x.createIn(ctx, UniqueChannelName(), nil)
			b := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				if err := w.Rename(
					ctx, a.Key(), UniqueChannelName(), false,
				); err != nil {
					return err
				}
				if err := w.Rename(ctx, b.Key(), a.Name, false); err != nil {
					return err
				}
				return w.Rename(ctx, a.Key(), b.Name, false)
			})).To(Succeed())
			Expect(x.stored(ctx, a.Key()).Name).To(Equal(b.Name))
			Expect(x.stored(ctx, b.Key()).Name).To(Equal(a.Name))
		})

		It("Should take the name of a channel deleted in the same transaction", func(
			ctx SpecContext,
		) {
			a := x.createIn(ctx, UniqueChannelName(), nil)
			b := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				if err := w.Delete(ctx, a.Key(), false); err != nil {
					return err
				}
				return w.Rename(ctx, b.Key(), a.Name, false)
			})).To(Succeed())
			Expect(x.stored(ctx, b.Key()).Name).To(Equal(a.Name))
		})

		It("Should name the position of a name that breaks the rule", func(
			ctx SpecContext,
		) {
			a := x.createIn(ctx, UniqueChannelName(), nil)
			b := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.renameMany(
				ctx,
				[]channel.Key{a.Key(), b.Key()},
				UniqueChannelName(), "stand.pt",
			)).To(SatisfyAll(
				MatchError(ContainSubstring(nameRule)),
				refusedAt(1),
			))
		})

		It(
			"Should not change the slice of names that the caller passes",
			func(ctx SpecContext) {
				ch := x.createIn(ctx, UniqueChannelName(), nil)
				name := UniqueChannelName()
				sent := name + "e\u0301"
				names := []string{sent}
				Expect(
					x.renameMany(ctx, []channel.Key{ch.Key()}, names...),
				).To(Succeed())
				Expect(names).To(Equal([]string{sent}))
				Expect(x.stored(ctx, ch.Key()).Name).To(Equal(name + "\u00E9"))
			},
		)

		It(
			"Should refuse invalid UTF-8 on a create and a rename",
			func(ctx SpecContext) {
				bad := virtualIn(UniqueChannelName()+"\xff", nil)
				Expect(x.create(ctx, &bad)).To(MatchError(validate.ErrValidation))
				ch := x.createIn(ctx, UniqueChannelName(), nil)
				Expect(x.rename(ctx, ch.Key(), bad.Name)).
					To(MatchError(validate.ErrValidation))
			},
		)
	})

	Describe("NFC", func() {
		It("Should store a created name in NFC, and find it by the name sent", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			ch := virtualIn(name+"n\u0303", nil)
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(ch.Name).To(Equal(name + "\u00F1"))
			Expect(x.stored(ctx, ch.Key()).Name).To(Equal(name + "\u00F1"))
			Expect(createAgain(ctx, name+"n\u0303", nil).Key()).To(Equal(ch.Key()))
			// A lookup enters through a Where, which the API puts in NFC.
			lookup := MustSucceed(channel.MatchWhere(channel.NormalizeWhere(
				channel.Where{Name: &filter.String{Eq: new(name + "n\u0303")}},
			)))
			Expect(x.svc.NewRetrieve().Where(lookup).Exists(ctx, x.db)).To(BeTrue())
		})

		DescribeTable("Should store and broadcast a new name in NFC", func(
			ctx SpecContext,
			rename func(ctx SpecContext, k channel.Key, name string) error,
		) {
			ch, name := x.createIn(ctx, UniqueChannelName(), nil), UniqueChannelName()
			rec := &Recorder[channel.Key, channel.Action]{}
			DeferCleanup(x.svc.Actions().OnChange(rec.Record))
			Expect(rename(ctx, ch.Key(), name+"n\u0303")).To(Succeed())
			Expect(strconv.QuoteToASCII(x.stored(ctx, ch.Key()).Name)).
				To(Equal(strconv.QuoteToASCII(name + "\u00F1")))
			Expect(rec.Snapshot()).To(HaveExactElements(
				HaveField("Actions", HaveExactElements(HaveField(
					"Rename",
					HaveValue(HaveField("Name", name+"\u00F1")),
				))),
			))
		},
			Entry("through Rename", func(
				ctx SpecContext, k channel.Key, name string,
			) error {
				return x.rename(ctx, k, name)
			}),
			Entry("through Apply", applyRename),
		)

		It("Should delete a channel by the name the create sent", func(
			ctx SpecContext,
		) {
			sent := UniqueChannelName() + "n\u0303"
			ch := x.createIn(ctx, sent, nil)
			Expect(x.write(ctx, func(w channel.Writer) error {
				return w.DeleteManyByNames(ctx, []string{sent}, false)
			})).To(Succeed())
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Exists(ctx, x.db)).To(BeFalse())
		})

		It("Should match a sibling by a name in another normal form", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			ch := x.createIn(ctx, name+"\u00E9", nil)
			var found []channel.Channel
			Expect(x.svc.NewRetrieve().
				Where(channel.MatchSiblings(group.Sibling{Name: name + "e\u0301"})).
				Entries(&found).
				Exec(ctx, x.db)).To(Succeed())
			Expect(channel.KeysFromChannels(found)).To(ConsistOf(ch.Key()))
		})

		It("Should refuse a name in NFD that a channel holds in NFC", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			x.createIn(ctx, name+"\u00E9", nil)
			second := virtualIn(name+"e\u0301", nil)
			Expect(x.create(ctx, &second)).To(taken(name + "\u00E9"))
			other := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.svc.CheckRename(ctx, x.db, other.Key(), name+"e\u0301", nil)).
				To(taken(name + "\u00E9"))
		})
	})

	Describe("Stored names that a new channel cannot take", func() {
		// hold creates a channel and stores name for it past the writer.
		hold := func(ctx SpecContext, name string) channel.Channel {
			GinkgoHelper()
			ch := x.createIn(ctx, UniqueChannelName(), nil)
			storeName(ctx, x.db, x.svc, ch.Key(), name)
			return ch
		}

		It("Should keep each holder of a duplicate writable", func(ctx SpecContext) {
			name := UniqueChannelName()
			hold(ctx, name)
			b := hold(ctx, name)
			Expect(x.svc.CheckRename(ctx, x.db, b.Key(), name, nil)).To(Succeed())
			Expect(x.move(ctx, folder, b.Key())).To(Succeed())
			Expect(x.rename(ctx, b.Key(), UniqueChannelName())).To(Succeed())
			Expect(x.rename(ctx, b.Key(), name)).To(Succeed())
			Expect(x.move(ctx, nil, b.Key())).To(taken(name))
		})

		It("Should keep a name that breaks the rule writable", func(ctx SpecContext) {
			name := UniqueChannelName() + ".flag"
			ch := hold(ctx, name)
			Expect(x.move(ctx, folder, ch.Key())).To(Succeed())
			Expect(applyRename(ctx, ch.Key(), name)).To(Succeed())
			Expect(x.rename(ctx, ch.Key(), name)).To(Succeed())
			Expect(x.stored(ctx, ch.Key()).Name).To(Equal(name))
			Expect(x.rename(ctx, ch.Key(), UniqueChannelName())).To(Succeed())
		})

		DescribeTable("Should put a name in NFC on a rename to itself", func(
			ctx SpecContext,
			next string,
		) {
			name := UniqueChannelName()
			ch := hold(ctx, name+"o\u0308")
			Expect(x.rename(ctx, ch.Key(), name+next)).To(Succeed())
			Expect(strconv.QuoteToASCII(x.stored(ctx, ch.Key()).Name)).
				To(Equal(strconv.QuoteToASCII(name + "\u00F6")))
		},
			Entry("sent as stored", "o\u0308"),
			Entry("sent in NFC", "\u00F6"),
		)
	})

	Describe("The path time", func() {
		refused := func(i int) OmegaMatcher {
			return SatisfyAll(refusedAt(i), MatchError(ContainSubstring(
				"%d.name: 'time' is the time of the samples in a write", i,
			)))
		}

		It("Should refuse a new channel at the top level", func(ctx SpecContext) {
			Expect(x.createMany(
				ctx,
				virtualIn(UniqueChannelName(), nil),
				virtualIn("time", nil),
			)).To(refused(1))
		})

		It("Should refuse a rename to it", func(ctx SpecContext) {
			ch := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.rename(ctx, ch.Key(), "time")).To(refused(0))
			Expect(applyRename(ctx, ch.Key(), "time")).To(refused(0))
			Expect(x.stored(ctx, ch.Key()).Name).To(Equal(ch.Name))
		})

		It("Should take the name in a folder, and refuse its move out", func(
			ctx SpecContext,
		) {
			g := x.folder(ctx, UniqueChannelName(), nil)
			ch := x.createIn(ctx, "time", g)
			Expect(x.stored(ctx, ch.Key()).Name).To(Equal("time"))
			Expect(x.move(ctx, nil, ch.Key())).To(refused(0))
			Expect(x.stored(ctx, ch.Key()).Group).To(Equal(g))
		})

		It("Should keep it for a stored channel", func(ctx SpecContext) {
			// The name stays taken, so the channel gets a DB of its own.
			own := openFixture(ctx)
			ch := own.createIn(ctx, UniqueChannelName(), nil)
			storeName(ctx, own.db, own.svc, ch.Key(), "time")
			again := virtualIn("time", nil)
			Expect(own.create(ctx, &again, channel.RetrieveIfNameExists())).
				To(Succeed())
			Expect(again.Key()).To(Equal(ch.Key()))
			Expect(own.rename(ctx, ch.Key(), "time")).To(Succeed())
			Expect(own.stored(ctx, ch.Key()).Name).To(Equal("time"))
		})
	})
})

// These specs count keys, so no other spec creates channels in their DB.
var _ = Describe("Keys of a refused create", Ordered, ContinueOnFailure, func() {
	var (
		x      fixture
		folder *group.Key
		first  channel.Channel
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		x = openFixture(ctx)
		folder = x.folder(ctx, UniqueChannelName(), nil)
	})
	BeforeEach(func(ctx SpecContext) {
		first = x.createIn(ctx, UniqueChannelName(), nil)
	})
	// expectNoKeyUsed checks that a new channel gets the key after first.
	expectNoKeyUsed := func(ctx SpecContext) {
		GinkgoHelper()
		next := x.createIn(ctx, UniqueChannelName(), nil)
		Expect(next.Key()).To(Equal(first.Key() + 1))
	}

	DescribeTable("Should use no key for a name that a folder holds",
		func(ctx SpecContext, inFolder bool) {
			var parent *group.Key
			if inFolder {
				parent = folder
			}
			ch := virtualIn(UniqueChannelName(), parent)
			x.folder(ctx, ch.Name, parent)
			Expect(x.create(ctx, &ch)).To(MatchError(
				"0.name: " + takenText("group", ch.Name, parent),
			))
			expectNoKeyUsed(ctx)
		},
		Entry("at the top level", false),
		Entry("in a folder", true),
	)

	It("Should use no key for a name that a channel holds", func(ctx SpecContext) {
		ch := virtualIn(first.Name, nil)
		Expect(x.create(ctx, &ch)).To(MatchError(
			"0.name: " + takenText("channel", first.Name, nil),
		))
		Expect(x.move(ctx, folder, first.Key())).To(Succeed())
		ch = virtualIn(first.Name, folder)
		Expect(x.create(ctx, &ch)).To(MatchError(
			"0.name: " + takenText("channel", first.Name, folder),
		))
		expectNoKeyUsed(ctx)
	})

	It("Should use no key for 100 channels with one taken name", func(ctx SpecContext) {
		channels := make([]channel.Channel, 100)
		for i := range channels {
			channels[i] = virtualIn(UniqueChannelName(), nil)
		}
		channels[50].Name = first.Name
		Expect(x.createMany(ctx, channels...)).To(SatisfyAll(
			refusedAt(50),
			MatchError(ContainSubstring(takenText("channel", first.Name, nil))),
		))
		expectNoKeyUsed(ctx)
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
			"an in match",
			byName(filter.String{In: []string{decomposed}}),
			byName(filter.String{In: []string{composed}}),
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

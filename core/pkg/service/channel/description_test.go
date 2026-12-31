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
	"math/rand/v2"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Description", func() {
	var x fixture
	BeforeEach(func() { x = fixture{db: db, svc: svc} })

	uniqueWord := func() string { return fmt.Sprintf("kw%016x", rand.Uint64()) }
	described := func(name, description string) channel.Channel {
		ch := virtualIn(name, nil)
		ch.Description = description
		return ch
	}
	setDescription := func(v any) channel.Action {
		return channel.NewSetAction(channel.SetPayload{
			Path:  []string{"description"},
			Value: v,
		})
	}
	search := func(ctx SpecContext, term string) channel.Keys {
		GinkgoHelper()
		var found []channel.Channel
		Expect(svc.NewRetrieve().Search(term).Entries(&found).Exec(ctx, db)).
			To(Succeed())
		return channel.KeysFromChannels(found)
	}

	It(
		"Should rank a channel with the word as its handle above one that only describes it",
		func(
			ctx SpecContext,
		) {
			word := uniqueWord()
			named := described(word, "Pressure at the inlet of the main tank")
			Expect(x.create(ctx, &named)).To(Succeed())
			mentions := described(UniqueChannelName(), word)
			Expect(x.create(ctx, &mentions)).To(Succeed())
			found := search(ctx, word)
			Expect(found).To(ContainElements(named.Key(), mentions.Key()))
			Expect(found[0]).To(Equal(named.Key()))
		},
	)

	It(
		"Should rank an exact handle above a longer handle, whatever its description",
		func(
			ctx SpecContext,
		) {
			word := uniqueWord()
			exact := described(word, "Pressure at the inlet of the main tank")
			Expect(x.create(ctx, &exact)).To(Succeed())
			longer := described(word+"_2", "")
			Expect(x.create(ctx, &longer)).To(Succeed())
			found := search(ctx, word)
			Expect(found).To(ContainElements(exact.Key(), longer.Key()))
			Expect(found[0]).To(Equal(exact.Key()))
		},
	)

	It(
		"Should rank a channel with the word in its name above one that describes it",
		func(
			ctx SpecContext,
		) {
			word := uniqueWord()
			mentions := described(UniqueChannelName(), word)
			Expect(x.create(ctx, &mentions)).To(Succeed())
			named := described(UniqueChannelName(), "")
			named.Name = "Pressure of " + word
			Expect(x.create(ctx, &named)).To(Succeed())
			found := search(ctx, word)
			Expect(found).To(ContainElements(named.Key(), mentions.Key()))
			Expect(found[0]).To(Equal(named.Key()))
		},
	)

	It("Should drop the old words of a description from search after a set", func(
		ctx SpecContext,
	) {
		before, after := uniqueWord(), uniqueWord()
		ch := described(UniqueChannelName(), "flow "+before)
		Expect(x.create(ctx, &ch)).To(Succeed())
		Expect(search(ctx, before)).To(ContainElement(ch.Key()))
		Expect(x.apply(ctx, ch.Key(), setDescription("flow "+after))).To(Succeed())
		Expect(search(ctx, before)).ToNot(ContainElement(ch.Key()))
		Expect(search(ctx, after)).To(ContainElement(ch.Key()))
		Expect(x.stored(ctx, ch.Key()).Description).To(Equal("flow " + after))
	})

	It("Should drop a deleted channel from description search", func(ctx SpecContext) {
		word := uniqueWord()
		ch := described(UniqueChannelName(), word)
		Expect(x.create(ctx, &ch)).To(Succeed())
		Expect(x.write(ctx, func(w channel.Writer) error {
			return w.Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		Expect(search(ctx, word)).ToNot(ContainElement(ch.Key()))
	})

	It("Should refuse a set of the description to a number", func(ctx SpecContext) {
		ch := described(UniqueChannelName(), "kept")
		Expect(x.create(ctx, &ch)).To(Succeed())
		Expect(x.apply(ctx, ch.Key(), setDescription(5))).
			To(MatchError(validate.ErrValidation))
		Expect(x.stored(ctx, ch.Key()).Description).To(Equal("kept"))
	})

	It("Should refuse a batch that renames and sets a description over the cap", func(
		ctx SpecContext,
	) {
		ch := described(UniqueChannelName(), "kept")
		Expect(x.create(ctx, &ch)).To(Succeed())
		Expect(x.apply(
			ctx,
			ch.Key(),
			channel.NewRenameAction(channel.RenamePayload{Name: UniqueChannelName()}),
			setDescription(strings.Repeat("d", 1025)),
		)).To(MatchError(validate.ErrValidation))
		got := x.stored(ctx, ch.Key())
		Expect(got.Name).To(Equal(ch.Name))
		Expect(got.Description).To(Equal("kept"))
	})

	DescribeTable(
		"Should take a description of 1,024 characters and refuse one of 1,025",
		func(ctx SpecContext, character string) {
			tooLong := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("description")),
			)
			longest := strings.Repeat(character, 1024)
			ch := described(UniqueChannelName(), longest)
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(x.stored(ctx, ch.Key()).Description).To(Equal(longest))
			over := described(UniqueChannelName(), longest+character)
			Expect(x.create(ctx, &over)).To(tooLong)
			Expect(x.apply(ctx, ch.Key(), setDescription(longest+character))).
				To(tooLong)
			Expect(x.stored(ctx, ch.Key()).Description).To(Equal(longest))
		},
		Entry("of one byte", "d"),
		Entry("of four bytes", "\U0001F600"),
	)

	DescribeTable("Should refuse an action that leaves the description with no value",
		func(ctx SpecContext, action channel.Action) {
			ch := described(UniqueChannelName(), "kept")
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(x.apply(ctx, ch.Key(), action)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"[description]: the document requires a value",
				)),
			))
			Expect(x.stored(ctx, ch.Key()).Description).To(Equal("kept"))
		},
		Entry("a null set", setDescription(nil)),
		Entry("a remove", channel.NewRemoveAction(channel.RemovePayload{
			Key: "description",
		})),
	)

	It("Should keep the stored description on a retrieve-if-exists create", func(
		ctx SpecContext,
	) {
		ch := described(UniqueChannelName(), "first")
		Expect(x.create(ctx, &ch)).To(Succeed())
		again := described(ch.Handle, "second")
		Expect(x.create(ctx, &again, channel.RetrieveIfExists())).To(Succeed())
		Expect(again.Key()).To(Equal(ch.Key()))
		Expect(again.Description).To(Equal("first"))
		Expect(x.stored(ctx, ch.Key()).Description).To(Equal("first"))
	})

	It("Should refuse a description that is not valid UTF-8", func(ctx SpecContext) {
		ch := described(UniqueChannelName(), "bad \xff byte")
		Expect(x.create(ctx, &ch)).To(MatchError(ContainSubstring(
			"description: must be valid UTF-8",
		)))
		good := described(UniqueChannelName(), "kept")
		Expect(x.create(ctx, &good)).To(Succeed())
		Expect(x.apply(ctx, good.Key(), setDescription("bad \xff byte"))).
			To(MatchError(validate.ErrValidation))
		Expect(x.stored(ctx, good.Key()).Description).To(Equal("kept"))
	})

	It(
		"Should find a channel with no description by its handle",
		func(ctx SpecContext) {
			word := uniqueWord()
			ch := described(word, "")
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(search(ctx, word)).To(HaveExactElements(ch.Key()))
		},
	)
})

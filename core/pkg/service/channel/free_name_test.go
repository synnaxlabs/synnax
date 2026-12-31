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

var _ = Describe("Name", func() {
	var x fixture
	BeforeEach(func() { x = fixture{db: db, svc: svc} })

	uniqueWord := func() string { return fmt.Sprintf("kw%016x", rand.Uint64()) }
	withName := func(handle, name string) channel.Channel {
		ch := virtualIn(handle, nil)
		ch.Name = name
		return ch
	}
	setName := func(v any) channel.Action {
		return channel.NewSetAction(channel.SetPayload{
			Path:  []string{"name"},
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
		"Should rank a channel whose handle is the word above one whose name holds it",
		func(
			ctx SpecContext,
		) {
			word := uniqueWord()
			named := withName(word, "Pressure at the inlet of the main tank")
			Expect(x.create(ctx, &named)).To(Succeed())
			mentions := withName(UniqueChannelName(), word)
			Expect(x.create(ctx, &mentions)).To(Succeed())
			found := search(ctx, word)
			Expect(found).To(ContainElements(named.Key(), mentions.Key()))
			Expect(found[0]).To(Equal(named.Key()))
		},
	)

	It("Should rank an exact handle above a longer handle, whatever its name", func(
		ctx SpecContext,
	) {
		word := uniqueWord()
		exact := withName(word, "Pressure at the inlet of the main tank")
		Expect(x.create(ctx, &exact)).To(Succeed())
		longer := withName(word+"_2", "")
		Expect(x.create(ctx, &longer)).To(Succeed())
		found := search(ctx, word)
		Expect(found).To(ContainElements(exact.Key(), longer.Key()))
		Expect(found[0]).To(Equal(exact.Key()))
	})

	It("Should drop the old words of a name from search after a set", func(
		ctx SpecContext,
	) {
		before, after := uniqueWord(), uniqueWord()
		ch := withName(UniqueChannelName(), "flow "+before)
		Expect(x.create(ctx, &ch)).To(Succeed())
		Expect(search(ctx, before)).To(ContainElement(ch.Key()))
		Expect(x.apply(ctx, ch.Key(), setName("flow "+after))).To(Succeed())
		Expect(search(ctx, before)).ToNot(ContainElement(ch.Key()))
		Expect(search(ctx, after)).To(ContainElement(ch.Key()))
		Expect(x.stored(ctx, ch.Key()).Name).To(Equal("flow " + after))
	})

	It("Should drop a deleted channel from the search of names", func(ctx SpecContext) {
		word := uniqueWord()
		ch := withName(UniqueChannelName(), word)
		Expect(x.create(ctx, &ch)).To(Succeed())
		Expect(x.write(ctx, func(w channel.Writer) error {
			return w.Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		Expect(search(ctx, word)).ToNot(ContainElement(ch.Key()))
	})

	It("Should refuse a set of the name to a number", func(ctx SpecContext) {
		ch := withName(UniqueChannelName(), "kept")
		Expect(x.create(ctx, &ch)).To(Succeed())
		Expect(x.apply(ctx, ch.Key(), setName(5))).
			To(MatchError(validate.ErrValidation))
		Expect(x.stored(ctx, ch.Key()).Name).To(Equal("kept"))
	})

	It(
		"Should refuse a batch that changes the handle and sets a name over the cap",
		func(
			ctx SpecContext,
		) {
			ch := withName(UniqueChannelName(), "kept")
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(x.apply(
				ctx,
				ch.Key(),
				channel.NewSetAction(
					channel.SetPayload{
						Path:  []string{"handle"},
						Value: UniqueChannelName(),
					},
				),
				setName(strings.Repeat("d", 1025)),
			)).To(MatchError(validate.ErrValidation))
			got := x.stored(ctx, ch.Key())
			Expect(got.Handle).To(Equal(ch.Handle))
			Expect(got.Name).To(Equal("kept"))
		},
	)

	DescribeTable(
		"Should take a name of 1,024 characters and refuse one of 1,025",
		func(ctx SpecContext, character string) {
			tooLong := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("name: ")),
			)
			longest := strings.Repeat(character, 1024)
			ch := withName(UniqueChannelName(), longest)
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(x.stored(ctx, ch.Key()).Name).To(Equal(longest))
			over := withName(UniqueChannelName(), longest+character)
			Expect(x.create(ctx, &over)).To(tooLong)
			Expect(x.apply(ctx, ch.Key(), setName(longest+character))).
				To(tooLong)
			Expect(x.stored(ctx, ch.Key()).Name).To(Equal(longest))
		},
		Entry("of one byte", "d"),
		Entry("of four bytes", "\U0001F600"),
	)

	DescribeTable("Should refuse an action that leaves the name with no value",
		func(ctx SpecContext, action channel.Action) {
			ch := withName(UniqueChannelName(), "kept")
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(x.apply(ctx, ch.Key(), action)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"[name]: the document requires a value",
				)),
			))
			Expect(x.stored(ctx, ch.Key()).Name).To(Equal("kept"))
		},
		Entry("a null set", setName(nil)),
		Entry("a remove", channel.NewRemoveAction(channel.RemovePayload{
			Key: "name",
		})),
	)

	It("Should keep the stored name on a retrieve-if-exists create", func(
		ctx SpecContext,
	) {
		ch := withName(UniqueChannelName(), "first")
		Expect(x.create(ctx, &ch)).To(Succeed())
		again := withName(ch.Handle, "second")
		Expect(x.create(ctx, &again, channel.RetrieveIfExists())).To(Succeed())
		Expect(again.Key()).To(Equal(ch.Key()))
		Expect(again.Name).To(Equal("first"))
		Expect(x.stored(ctx, ch.Key()).Name).To(Equal("first"))
	})

	It("Should refuse a name that is not valid UTF-8", func(ctx SpecContext) {
		ch := withName(UniqueChannelName(), "bad \xff byte")
		Expect(x.create(ctx, &ch)).To(MatchError(ContainSubstring(
			"name: must be valid UTF-8",
		)))
		good := withName(UniqueChannelName(), "kept")
		Expect(x.create(ctx, &good)).To(Succeed())
		Expect(x.apply(ctx, good.Key(), setName("bad \xff byte"))).
			To(MatchError(validate.ErrValidation))
		Expect(x.stored(ctx, good.Key()).Name).To(Equal("kept"))
	})

	It("Should find a channel with no name by its handle", func(ctx SpecContext) {
		word := uniqueWord()
		ch := withName(word, "")
		Expect(x.create(ctx, &ch)).To(Succeed())
		Expect(search(ctx, word)).To(HaveExactElements(ch.Key()))
	})
})

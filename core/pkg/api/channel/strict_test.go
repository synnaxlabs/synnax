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
	"reflect"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Strict retrieve", func() {
	var (
		u             user.User
		shown, hidden group.Group
		name, solo    string
		inShown       channel.Channel
		inHidden      channel.Channel
		alone         channel.Channel
		top           channel.Channel
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, layer)
		shown = createChannelGroup(ctx, UniqueChannelName())
		hidden = createChannelGroup(ctx, UniqueChannelName())
		name, solo = UniqueChannelName(), UniqueChannelName()
		inShown = storedChannel(name, 1_000_301, &shown.Key)
		inHidden = storedChannel(name, 1_000_302, &hidden.Key)
		alone = storedChannel(solo, 1_000_303, &shown.Key)
		top = storedChannel(UniqueChannelName(), 1_000_304, nil)
		Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).
			Set(ctx, &inShown, &inHidden, &alone, &top)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).
				Delete(ctx, inShown.Key(), inHidden.Key(), alone.Key(), top.Key())).
				To(Succeed())
		})
		GrantRetrieve(
			ctx,
			db,
			layer,
			u,
			resource.ID{Type: resource.TypeChannel},
			shown.ResourceID(),
		)
	})
	retrieve := func(
		ctx SpecContext,
		where channel.Where,
		strict bool,
	) (apichannel.RetrieveResponse, error) {
		return retrieveChannels(AuthedCtx(ctx, u), apichannel.RetrieveRequest{
			Where:  &where,
			Strict: strict,
		})
	}
	byName := func(names ...string) channel.Where {
		return channel.Where{Name: &filter.String{In: names}}
	}

	It("Should refuse a name that no channel at the top level holds, naming only the "+
		"paths of the name that the subject can see", func(ctx SpecContext) {
		Expect(retrieve(ctx, byName(name), true)).Error().To(SatisfyAll(
			MatchError(query.ErrNotFound),
			MatchError(fmt.Sprintf(
				"channel %s does not exist. Did you mean %s.%s?",
				name,
				shown.Name,
				name,
			)),
		))
	})

	It("Should return every holder of a name when the retrieve is not strict", func(
		ctx SpecContext,
	) {
		res := MustSucceed(retrieve(ctx, byName(name), false))
		Expect(res.Channels).To(ConsistOf(
			HaveField("Key", inShown.Key()),
			HaveField("Key", inHidden.Key()),
		))
	})

	It("Should return the channel of a name at the top level", func(ctx SpecContext) {
		res := MustSucceed(retrieve(ctx, byName(top.Name), true))
		Expect(res.Channels).To(ConsistOf(HaveField("Key", top.Key())))
	})

	It("Should take keys, names, and paths as the branches of one or", func(
		ctx SpecContext,
	) {
		path := shown.Name + "." + solo
		res := MustSucceed(retrieve(ctx, channel.Where{Or: []channel.Where{
			{Key: &filter.Set[channel.Key]{In: []channel.Key{inShown.Key()}}},
			{Name: &filter.String{In: []string{top.Name}}},
			{Path: &filter.Set[string]{In: []string{path}}},
		}}, true))
		Expect(res.Channels).To(ConsistOf(
			HaveField("Key", inShown.Key()),
			HaveField("Key", top.Key()),
			HaveField("Key", alone.Key()),
		))
	})

	It("Should return one channel for each branch of the or in the order of the "+
		"branches, a repeat included", func(ctx SpecContext) {
		path := shown.Name + "." + solo
		res := MustSucceed(retrieve(ctx, channel.Where{Or: []channel.Where{
			{Path: &filter.Set[string]{Eq: &path}},
			{Key: &filter.Set[channel.Key]{Eq: new(top.Key())}},
			{Name: &filter.String{Eq: &top.Name}},
			{Path: &filter.Set[string]{Eq: &path}},
		}}, true))
		Expect(keysOf(res)).
			To(Equal(channel.Keys{alone.Key(), top.Key(), top.Key(), alone.Key()}))
	})

	It("Should find a channel by key in a folder that the subject cannot see", func(
		ctx SpecContext,
	) {
		res := MustSucceed(retrieve(ctx, channel.Where{
			Key: &filter.Set[channel.Key]{Eq: new(inHidden.Key())},
		}, true))
		Expect(keysOf(res)).To(Equal(channel.Keys{inHidden.Key()}))
	})

	It("Should refuse a key of zero as not found", func(ctx SpecContext) {
		Expect(retrieve(ctx, channel.Where{Or: []channel.Where{
			{Key: &filter.Set[channel.Key]{Eq: new(top.Key())}},
			{Key: &filter.Set[channel.Key]{Eq: new(channel.Key(0))}},
		}}, true)).Error().To(MatchError(query.ErrNotFound))
	})

	It("Should return the channels of one match in the order of its list", func(
		ctx SpecContext,
	) {
		res := MustSucceed(retrieve(ctx, channel.Where{Path: &filter.Set[string]{
			In: []string{top.Name, shown.Name + "." + solo, top.Name},
		}}, true))
		Expect(keysOf(res)).To(Equal(channel.Keys{top.Key(), alone.Key(), top.Key()}))
	})

	It(
		"Should return the keys, then the names, then the paths of one match, each list "+
			"before its single value",
		func(ctx SpecContext) {
			path, nested := shown.Name+"."+solo, shown.Name+"."+name
			match := channel.Where{
				Path: &filter.Set[string]{Eq: &path, In: []string{nested}},
				Name: &filter.String{Eq: &top.Name, In: []string{top.Name}},
				Key: &filter.Set[channel.Key]{
					Eq: new(inHidden.Key()),
					In: []channel.Key{alone.Key()},
				},
			}
			want := channel.Keys{
				alone.Key(),
				inHidden.Key(),
				top.Key(),
				top.Key(),
				inShown.Key(),
				alone.Key(),
			}
			Expect(keysOf(MustSucceed(retrieve(ctx, match, true)))).To(Equal(want))
			Expect(keysOf(MustSucceed(retrieve(
				ctx, channel.Where{Or: []channel.Where{match}}, true,
			)))).To(Equal(want))
		},
	)

	Describe("A subject that cannot retrieve the channel it names", func() {
		var v user.User
		BeforeEach(func(ctx SpecContext) {
			v = CreateUser(ctx, db, layer)
			GrantRetrieve(
				ctx,
				db,
				layer,
				v,
				shown.ResourceID(),
				channel.ResourceID(alone.Key()),
			)
		})
		lookUp := func(ctx SpecContext, where channel.Where) error {
			_, err := retrieveChannels(AuthedCtx(ctx, v), apichannel.RetrieveRequest{
				Where:  &where,
				Strict: true,
			})
			return err
		}

		It(
			"Should find a channel that the subject can retrieve",
			func(ctx SpecContext) {
				path := shown.Name + "." + solo
				res := MustSucceed(retrieveChannels(
					AuthedCtx(ctx, v),
					apichannel.RetrieveRequest{
						Where:  &channel.Where{Path: &filter.Set[string]{Eq: &path}},
						Strict: true,
					},
				))
				Expect(keysOf(res)).To(Equal(channel.Keys{alone.Key()}))
			},
		)

		DescribeTable("Should refuse it with access denied", func(
			ctx SpecContext,
			where func() channel.Where,
		) {
			Expect(lookUp(ctx, where())).To(MatchError(access.ErrDenied))
		},
			Entry("by a name at the top level", func() channel.Where {
				return channel.Where{Name: &filter.String{Eq: &top.Name}}
			}),
			Entry("by a path", func() channel.Where {
				path := shown.Name + "." + name
				return channel.Where{Path: &filter.Set[string]{Eq: &path}}
			}),
			Entry("by a key", func() channel.Where {
				return channel.Where{Key: &filter.Set[channel.Key]{Eq: new(top.Key())}}
			}),
		)

		DescribeTable(
			"Should refuse a name that misses as not found beside a name of a "+
				"channel that the subject cannot retrieve",
			func(
				ctx SpecContext,
				deniedFirst bool,
			) {
				missing := UniqueChannelName()
				names := []string{missing, top.Name}
				if deniedFirst {
					names = []string{top.Name, missing}
				}
				Expect(lookUp(ctx, byName(names...))).To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError("channel "+missing+" does not exist"),
				))
			},
			Entry("before it", true),
			Entry("after it", false),
		)

		It("Should refuse a path through a folder that the subject cannot see as not "+
			"found", func(ctx SpecContext) {
			path := hidden.Name + "." + name
			Expect(lookUp(ctx, channel.Where{Path: &filter.Set[string]{Eq: &path}})).
				To(MatchError(query.ErrNotFound))
		})

		Describe("An or of lookups that is not strict", func() {
			beside := func(key channel.Key) *channel.Where {
				return &channel.Where{Or: []channel.Where{
					{Key: &filter.Set[channel.Key]{In: []channel.Key{key}}},
					{Path: &filter.Set[string]{In: []string{hidden.Name + "." + name}}},
				}}
			}

			It("Should leave out a path through a folder that the subject cannot see",
				func(ctx SpecContext) {
					res := MustSucceed(retrieveChannels(
						AuthedCtx(ctx, v),
						apichannel.RetrieveRequest{Where: beside(alone.Key())},
					))
					Expect(keysOf(res)).To(Equal(channel.Keys{alone.Key()}))
				})

			It("Should deny a channel that it names by key beside that path", func(
				ctx SpecContext,
			) {
				Expect(retrieveChannels(
					AuthedCtx(ctx, v),
					apichannel.RetrieveRequest{Where: beside(top.Key())},
				)).Error().To(MatchError(access.Denied(
					rbactestutil.Subject(v.ResourceID()),
					access.ActionRetrieve,
					top.ResourceID(),
				).Error()))
			})
		})
	})

	It("Should refuse a name in a branch of the or that no channel at the top level "+
		"holds", func(ctx SpecContext) {
		Expect(retrieve(ctx, channel.Where{Or: []channel.Where{
			{Name: &filter.String{In: []string{name}}},
		}}, true)).Error().To(MatchError(query.ErrNotFound))
	})

	DescribeTable(
		"Should refuse a strict where with no match or with any other match",
		func(
			ctx SpecContext,
			where channel.Where,
		) {
			Expect(retrieve(ctx, where, true)).Error().To(MatchError(ContainSubstring(
				"where: a strict retrieve takes only key, name, and path matches",
			)))
		},
		Entry("no match", channel.Where{}),
		Entry("an empty and", channel.Where{And: []channel.Where{}}),
		Entry("an empty branch of an or", channel.Where{Or: []channel.Where{
			{Name: &filter.String{In: []string{"x"}}},
			{},
		}}),
		Entry("a data type", channel.Where{
			Name:     &filter.String{In: []string{"x"}},
			DataType: &filter.Set[telem.DataType]{In: []telem.DataType{telem.Float32T}},
		}),
		Entry("a used filter in an or branch", channel.Where{Or: []channel.Where{
			{Name: &filter.String{Eq: new("x")}},
			{Name: &filter.String{Eq: new("y")}, Used: &filter.Bool{Eq: new(false)}},
		}}),
		Entry("a name prefix", channel.Where{
			Name: &filter.String{StartsWith: new("x")},
		}),
		Entry("a name beside a substring", channel.Where{
			Name: &filter.String{Eq: new("x"), Contains: new("x")},
		}),
		Entry("a name beside a prefix", channel.Where{
			Name: &filter.String{Eq: new("x"), StartsWith: new("x")},
		}),
		Entry("a name beside a pattern", channel.Where{
			Name: &filter.String{Eq: new("x"), Regex: new("x")},
		}),
		Entry("a name beside a match in any case", channel.Where{
			Name: &filter.String{Eq: new("x"), CaseInsensitive: true},
		}),
		Entry("a nested and", channel.Where{Or: []channel.Where{
			{And: []channel.Where{{Name: &filter.String{In: []string{"x"}}}}},
		}}),
		Entry("an or beside another match", channel.Where{
			Or:   []channel.Where{{Name: &filter.String{In: []string{"x"}}}},
			Name: &filter.String{In: []string{"y"}},
		}),
		Entry("an or beside a key", channel.Where{
			Or:  []channel.Where{{Name: &filter.String{In: []string{"x"}}}},
			Key: &filter.Set[channel.Key]{Eq: new(channel.Key(1))},
		}),
		Entry("an or beside a path", channel.Where{
			Or:   []channel.Where{{Name: &filter.String{In: []string{"x"}}}},
			Path: &filter.Set[string]{Eq: new("y")},
		}),
		Entry("an or beside a data type", channel.Where{
			Or:       []channel.Where{{Name: &filter.String{In: []string{"x"}}}},
			DataType: &filter.Set[telem.DataType]{In: []telem.DataType{telem.Float32T}},
		}),
	)

	DescribeTable("Should refuse each other field of a where and of its lookup filters",
		func(ctx SpecContext, w channel.Where) {
			Expect(retrieve(ctx, w, true)).Error().To(MatchError(ContainSubstring(
				"where: a strict retrieve takes only key, name, and path matches",
			)))
		},
		otherWhereFields(),
	)

	DescribeTable("Should refuse a strict retrieve that pages or searches",
		func(ctx SpecContext, req apichannel.RetrieveRequest, msg string) {
			where := byName(name)
			req.Where, req.Strict = &where, true
			Expect(retrieveChannels(AuthedCtx(ctx, u), req)).Error().
				To(MatchError(msg))
		},
		Entry(
			"a search term",
			apichannel.RetrieveRequest{SearchTerm: "x"},
			"search_term: a strict retrieve takes no search term",
		),
		Entry(
			"an order",
			apichannel.RetrieveRequest{
				Order: &apichannel.Order{Field: apichannel.OrderFieldName},
			},
			"order: a strict retrieve takes no order",
		),
		Entry(
			"a cursor",
			apichannel.RetrieveRequest{After: &apichannel.Cursor{}},
			"after: a strict retrieve takes no cursor",
		),
		Entry(
			"a limit",
			apichannel.RetrieveRequest{Limit: new(uint32(1))},
			"limit: a strict retrieve takes no limit",
		),
		Entry(
			"the Core of an origin",
			apichannel.RetrieveRequest{OriginCore: new(uuid.New())},
			"origin_core: a strict retrieve takes no Core of an origin",
		),
	)
})

// keysOf returns the key of each channel of res, in order.
func keysOf(res apichannel.RetrieveResponse) channel.Keys {
	keys := make(channel.Keys, len(res.Channels))
	for i, ch := range res.Channels {
		keys[i] = ch.Key
	}
	return keys
}

// otherWhereFields returns an entry with a where for each field of a where, and of its
// key, name, and path filters, that a strict retrieve refuses.
func otherWhereFields() []TableEntry {
	set := func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			v.Set(reflect.New(v.Type().Elem()))
		case reflect.Slice:
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		case reflect.Bool:
			v.SetBool(true)
		default:
			panic("no non-zero value for kind " + v.Kind().String())
		}
	}
	var entries []TableEntry
	fields := reflect.TypeFor[channel.Where]()
	for i := range fields.NumField() {
		field := fields.Field(i).Name
		if slices.Contains([]string{"Key", "Name", "Path", "Or"}, field) {
			continue
		}
		w := channel.Where{Name: &filter.String{In: []string{"x"}}}
		set(reflect.ValueOf(&w).Elem().Field(i))
		entries = append(entries, Entry(field, w))
	}
	lookups := []struct {
		name  string
		fresh func() (channel.Where, reflect.Value)
	}{
		{"name", func() (channel.Where, reflect.Value) {
			w := channel.Where{Name: &filter.String{}}
			return w, reflect.ValueOf(w.Name).Elem()
		}},
		{"key", func() (channel.Where, reflect.Value) {
			w := channel.Where{Key: &filter.Set[channel.Key]{Eq: new(channel.Key(1))}}
			return w, reflect.ValueOf(w.Key).Elem()
		}},
		{"path", func() (channel.Where, reflect.Value) {
			w := channel.Where{Path: &filter.Set[string]{Eq: new("x")}}
			return w, reflect.ValueOf(w.Path).Elem()
		}},
	}
	for _, l := range lookups {
		_, v := l.fresh()
		for i := range v.NumField() {
			field := v.Type().Field(i).Name
			if field == "Eq" || field == "In" {
				continue
			}
			w, lookup := l.fresh()
			set(lookup.Field(i))
			entries = append(entries, Entry(l.name+" "+field, w))
		}
	}
	return entries
}

// storedChannel returns a free virtual channel named name with key in the folder g, to
// write past the writer.
func storedChannel(name string, key channel.Key, g *group.Key) channel.Channel {
	return channel.Channel{
		Name:     name,
		RawKey:   channel.FreeKey + key,
		DataType: telem.Float32T,
		Virtual:  true,
		Group:    g,
	}
}

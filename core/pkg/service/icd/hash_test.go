// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/x/content"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("HashMessage", func() {
	var key icd.MessageKey
	BeforeEach(func() { key = uuid.New() })
	// pointedAt returns a message with key that reads one float field at pointer.
	pointedAt := func(pointer string) icd.Message {
		m := jsonMessage(icd.JSONField{Variant: icd.FloatJSONField{
			Name: "v", Scale: 1, Pointer: pointer,
		}})
		m.Key = key
		return m
	}
	sum := func(ic icd.ICD, enumerations ...enumeration.Enumeration) string {
		GinkgoHelper()
		h := content.NewHash()
		held := lo.KeyBy(
			enumerations,
			func(en enumeration.Enumeration) enumeration.Key {
				return en.Key
			},
		)
		Expect(icd.HashMessage(&h, ic, key, held)).To(Succeed())
		return h.Sum()
	}

	It("Should give the same sum for the same message", func() {
		ic := icd.ICD{Messages: []icd.Message{pointedAt("/v")}}
		Expect(sum(ic)).To(Equal(sum(ic)))
	})

	It("Should change when the payload of the message changes", func() {
		Expect(sum(icd.ICD{Messages: []icd.Message{pointedAt("/v")}})).
			ToNot(Equal(sum(icd.ICD{Messages: []icd.Message{pointedAt("/w")}})))
	})

	It("Should not change when another message changes", func() {
		other := jsonMessage()
		other.Key = uuid.New()
		changed := jsonMessage(icd.JSONField{Variant: icd.FloatJSONField{
			Name: "w", Scale: 1, Pointer: "/w",
		}})
		changed.Key = other.Key
		Expect(sum(icd.ICD{Messages: []icd.Message{pointedAt("/v"), other}})).
			To(Equal(sum(icd.ICD{Messages: []icd.Message{pointedAt("/v"), changed}})))
	})

	It("Should mark a message that the ICD lacks", func() {
		unwritten := content.NewHash()
		Expect(sum(icd.ICD{})).ToNot(Equal(unwritten.Sum()))
	})

	Describe("Words", func() {
		var (
			valve  enumeration.Enumeration
			linked icd.ICD
		)
		BeforeEach(func() {
			valve = enumeration.Enumeration{
				Key:  uuid.New(),
				Name: "Valve",
				Entries: []enumeration.Entry{
					{Key: "closed", Value: 0, Name: "Closed"},
					{Key: "open", Value: 1, Name: "Open"},
				},
			}
			m := jsonMessage(icd.JSONField{Variant: icd.FloatJSONField{
				Name: "v", Scale: 1, Pointer: "/v", States: &icd.States{
					Enumeration: valve.Key,
					Words:       []icd.Word{{Text: "OPEN", Entry: "open"}},
				},
			}})
			m.Key = key
			linked = icd.ICD{Messages: []icd.Message{m}}
		})

		It("Should change when the value of an entry that a word names changes",
			func() {
				before := sum(linked, valve)
				valve.Entries[1].Value = 2
				Expect(sum(linked, valve)).ToNot(Equal(before))
			},
		)

		It("Should not change when an entry changes in a way that decode ignores",
			func() {
				before := sum(linked, valve)
				valve.Name = "Main valve"
				valve.Entries[1].Name = "Opened"
				valve.Entries[1].Abnormal = true
				valve.Entries[0].Value = 5
				Expect(sum(linked, valve)).To(Equal(before))
			},
		)

		It("Should return a validation error when the field's enumeration is absent",
			func() {
				h := content.NewHash()
				Expect(icd.HashMessage(&h, linked, key, nil)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring("enumeration %s does not exist", valve.Key),
					),
				))
			},
		)
	})
})

var _ = Describe("HashedTables", func() {
	It("Should name the ICD, enumeration, and scale tables", func() {
		Expect(icd.HashedTables()).To(ConsistOf("icd", "enumeration", "scale"))
	})
})

var _ = Describe("HashFraming", func() {
	sum := func(framing *icd.Framing) string {
		GinkgoHelper()
		h := content.NewHash()
		Expect(icd.HashFraming(&h, icd.ICD{Framing: framing})).To(Succeed())
		return h.Sum()
	}
	delimited := func(delimiter string) *icd.Framing {
		return &icd.Framing{Variant: icd.DelimitedFraming{Delimiter: delimiter}}
	}

	It("Should give the same sum for the same framing", func() {
		Expect(sum(delimited("\n"))).To(Equal(sum(delimited("\n"))))
	})

	It("Should change when the framing changes", func() {
		Expect(sum(delimited("\n"))).ToNot(Equal(sum(delimited("\r\n"))))
	})

	It("Should change when an ICD gains a framing", func() {
		Expect(sum(nil)).ToNot(Equal(sum(delimited("\n"))))
	})

	It("Should mark an ICD with no framing", func() {
		unwritten := content.NewHash()
		Expect(sum(nil)).ToNot(Equal(unwritten.Sum()))
	})
})

var _ = Describe("HashHTTP", func() {
	var key icd.MessageKey
	BeforeEach(func() { key = uuid.New() })
	unit := uuid.New()
	// sent returns an ICD whose message with key sends r.
	sent := func(r *icd.HTTPRequest) icd.ICD {
		m := jsonMessage()
		m.Key = key
		m.HTTP = r
		return icd.ICD{Messages: []icd.Message{m}}
	}
	request := func(method xhttp.Method, path string, d *string) *icd.HTTPRequest {
		return &icd.HTTPRequest{
			Method: method,
			Path:   path,
			Parameters: []icd.HTTPParameter{{
				Key:      unit,
				Name:     "unit",
				Location: icd.HTTPParameterLocationPath,
				Default:  d,
			}},
		}
	}
	sum := func(ic icd.ICD) string {
		GinkgoHelper()
		h := content.NewHash()
		Expect(icd.HashHTTP(&h, ic, key)).To(Succeed())
		return h.Sum()
	}
	base := request(xhttp.MethodGet, "/units/{unit}", nil)

	It("Should give the same sum for the same request", func() {
		Expect(sum(sent(base))).
			To(Equal(sum(sent(request(xhttp.MethodGet, "/units/{unit}", nil)))))
	})

	DescribeTable("Should change when the request changes",
		func(r *icd.HTTPRequest) {
			Expect(sum(sent(base))).ToNot(Equal(sum(sent(r))))
		},
		Entry("its method", request(xhttp.MethodPost, "/units/{unit}", nil)),
		Entry("its path", request(xhttp.MethodGet, "/v2/units/{unit}", nil)),
		Entry("a default", request(xhttp.MethodGet, "/units/{unit}", new("p1"))),
		Entry("no request", nil),
	)

	It("Should mark a message that the ICD lacks", func() {
		Expect(sum(icd.ICD{})).ToNot(Equal(sum(sent(nil))))
	})
})

var _ = Describe("HashReplies", func() {
	var (
		key   icd.MessageKey
		reply icd.MessageKey
	)
	BeforeEach(func() {
		key = uuid.New()
		reply = uuid.New()
	})
	// sent returns an ICD whose message with key names replies and waits replyTime.
	sent := func(replyTime *telem.TimeSpan, replies ...icd.MessageKey) icd.ICD {
		m := jsonMessage()
		m.Key = key
		m.Replies = replies
		m.ReplyTime = replyTime
		return icd.ICD{Messages: []icd.Message{m}}
	}
	sum := func(ic icd.ICD) string {
		h := content.NewHash()
		icd.HashReplies(&h, ic, key)
		return h.Sum()
	}

	It("Should give the same sum for the same replies and reply time", func() {
		ic := sent(new(50*telem.Millisecond), reply)
		Expect(sum(ic)).To(Equal(sum(ic)))
	})

	It("Should change when the replies of the message change", func() {
		Expect(sum(sent(nil))).ToNot(Equal(sum(sent(nil, reply))))
	})

	It("Should change when the reply time of the message changes", func() {
		Expect(sum(sent(new(50 * telem.Millisecond)))).
			ToNot(Equal(sum(sent(new(80 * telem.Millisecond)))))
	})

	It("Should change when the message gains a reply time", func() {
		Expect(sum(sent(nil))).ToNot(Equal(sum(sent(new(50 * telem.Millisecond)))))
	})

	It("Should not change when the payload of the message changes", func() {
		changed := sent(nil, reply)
		changed.Messages[0] = jsonMessage(icd.JSONField{Variant: icd.FloatJSONField{
			Name: "v", Scale: 1, Pointer: "/v",
		}})
		changed.Messages[0].Key = key
		changed.Messages[0].Replies = []icd.MessageKey{reply}
		Expect(sum(sent(nil, reply))).To(Equal(sum(changed)))
	})

	It("Should mark a message that the ICD lacks", func() {
		unwritten := content.NewHash()
		Expect(sum(icd.ICD{})).ToNot(Equal(unwritten.Sum()))
	})
})

var _ = Describe("HashChannelTypes", func() {
	const key channel.Key = 7
	sum := func(ctx context.Context, found map[channel.Key]v0.Channel) string {
		GinkgoHelper()
		h := content.NewHash()
		Expect(icd.HashChannelTypes(ctx, nil, &h, func(
			context.Context,
			gorp.Snapshot,
			[]channel.Key,
		) (map[channel.Key]v0.Channel, error) {
			return found, nil
		}, []channel.Key{key})).To(Succeed())
		return h.Sum()
	}
	typed := func(name string, dt telem.DataType) map[channel.Key]v0.Channel {
		return map[channel.Key]v0.Channel{key: {Name: name, DataType: dt}}
	}

	It("Should change when the data type of a channel changes", func(ctx SpecContext) {
		Expect(sum(ctx, typed("value", telem.Float64T))).
			ToNot(Equal(sum(ctx, typed("value", telem.Float32T))))
	})

	It("Should not change when the name of a channel changes", func(ctx SpecContext) {
		Expect(sum(ctx, typed("value", telem.Float64T))).
			To(Equal(sum(ctx, typed("renamed", telem.Float64T))))
	})

	It("Should mark a channel that does not exist", func(ctx SpecContext) {
		Expect(sum(ctx, nil)).ToNot(Equal(sum(ctx, typed("value", telem.Float64T))))
	})

	It("Should return the error of the lookup", func(ctx SpecContext) {
		h := content.NewHash()
		Expect(icd.HashChannelTypes(ctx, nil, &h, func(
			context.Context,
			gorp.Snapshot,
			[]channel.Key,
		) (map[channel.Key]v0.Channel, error) {
			return nil, query.ErrNotFound
		}, []channel.Key{key})).To(MatchError(query.ErrNotFound))
	})
})

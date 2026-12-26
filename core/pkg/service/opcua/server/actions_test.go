// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base server.Server
	BeforeEach(func() {
		base = server.Server{
			Key:        uuid.New(),
			Rack:       1,
			Name:       "Boiler PLC",
			Connection: newConnection("opc.tcp://boiler:4840"),
			Reads: []server.Read{
				{Key: "2", Node: "nsu=urn:plc;s=Temp", Channel: 2},
			},
		}
	})
	set := func(path []string, value any) server.Action {
		return server.NewSetAction(server.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(server.Reduce(
			base,
			server.NewCreateAction(server.CreatePayload{Server: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"only the Core dispatches an OPC UA server create",
			)),
		))
	})

	It("Should set the name and keep the other fields", func() {
		res := MustSucceed(server.Reduce(base, set([]string{"name"}, "Mixer PLC")))
		Expect(res.Name).To(Equal("Mixer PLC"))
		Expect(res.Connection).To(Equal(base.Connection))
		Expect(res.Reads).To(Equal(base.Reads))
	})

	It("Should set one connection field and keep the others", func() {
		res := MustSucceed(server.Reduce(
			base,
			set([]string{"connection", "session_timeout"}, 30*telem.Minute),
		))
		Expect(res.Connection.SessionTimeout).To(Equal(30 * telem.Minute))
		Expect(res.Connection.Endpoint).To(Equal(base.Connection.Endpoint))
	})

	It("Should replace the writes and keep the reads", func() {
		res := MustSucceed(server.Reduce(base, set(
			[]string{"writes"},
			[]map[string]any{{"key": "4", "node": "nsu=urn:plc;s=Valve", "channel": 4}},
		)))
		Expect(res.Writes).To(Equal([]server.Write{
			{Key: "4", Node: "nsu=urn:plc;s=Valve", Channel: 4},
		}))
		Expect(res.Reads).To(Equal(base.Reads))
	})

	It("Should change the login by its type", func() {
		res := MustSucceed(server.Reduce(base, set(
			[]string{"connection", "auth"},
			map[string]any{"type": "username", "username": "op"},
		)))
		Expect(res.Connection.Auth.Variant).
			To(Equal(server.UsernameAuth{Username: "op"}))
	})

	It("Should remove the password of a user name login", func() {
		password := uuid.New()
		base.Connection.Auth = server.Auth{Variant: server.UsernameAuth{
			Username: "op",
			Password: &password,
		}}
		res := MustSucceed(server.Reduce(base, server.NewRemoveAction(
			server.RemovePayload{
				Path: []string{"connection", "auth"},
				Key:  "password",
				Guards: []patch.Guard{
					{Path: []string{"connection", "auth", "type"}, Value: "username"},
				},
			},
		)))
		Expect(res.Connection.Auth.Variant).
			To(Equal(server.UsernameAuth{Username: "op"}))
	})

	Describe("Server trust", func() {
		cert := uuid.New()
		pinned := server.Trust{
			Variant: server.PinnedTrust{Certificate: cert},
		}
		unconfirmed := server.Trust{
			Variant: server.PinnedTrust{Certificate: cert, Unconfirmed: true},
		}
		firstUse := server.Trust{Variant: server.FirstUseTrust{}}
		DescribeTable("Should refuse a path action that changes the trust",
			func(trust server.Trust, a server.Action) {
				base.Connection.Security = signed(trust)
				Expect(server.Reduce(base, a)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("changes only through a trust action")),
				))
			},
			Entry("a set of the trust", firstUse, set(
				[]string{"connection", "security", "server_trust"},
				map[string]any{"type": "validation_disabled"},
			)),
			Entry("a set of the pinned certificate", pinned, set(
				[]string{"connection", "security", "server_trust", "certificate"},
				uuid.New(),
			)),
			Entry("a set of the unconfirmed flag", unconfirmed, set(
				[]string{"connection", "security", "server_trust", "unconfirmed"},
				false,
			)),
			Entry("a set of the security that holds the trust", pinned, set(
				[]string{"connection", "security"},
				map[string]any{
					"mode":         "sign",
					"policy":       "Basic256Sha256",
					"server_trust": map[string]any{"type": "first_use"},
				},
			)),
		)

		It("Should keep the trust when a set changes the security type", func() {
			base.Connection.Security = signed(pinned)
			res := MustSucceed(server.Reduce(base, set(
				[]string{"connection", "security"},
				map[string]any{
					"mode":   "sign_and_encrypt",
					"policy": "Basic256Sha256",
					"server_trust": map[string]any{
						"type":        "pinned",
						"certificate": cert,
						"unconfirmed": false,
					},
				},
			)))
			Expect(res.Connection.Security.Variant).
				To(BeAssignableToTypeOf(server.SignAndEncryptSecurity{}))
		})

		It("Should keep an unconfirmed pin when a set changes the endpoint", func() {
			base.Connection.Security = signed(unconfirmed)
			res := MustSucceed(server.Reduce(base, set(
				[]string{"connection", "endpoint"},
				"opc.tcp://other:4840",
			)))
			Expect(res.Connection.Endpoint).To(Equal("opc.tcp://other:4840"))
			Expect(res.Connection.Security).To(Equal(signed(unconfirmed)))
		})

		It("Should secure a connection without security at first use", func() {
			res := MustSucceed(server.Reduce(base, set(
				[]string{"connection", "security"},
				map[string]any{
					"mode":         "sign",
					"policy":       "Basic256Sha256",
					"server_trust": map[string]any{"type": "first_use"},
				},
			)))
			Expect(res.Connection.Security.Variant).
				To(BeAssignableToTypeOf(server.SignSecurity{}))
		})

		It("Should refuse to secure a connection with a pinned certificate", func() {
			Expect(server.Reduce(base, set(
				[]string{"connection", "security"},
				map[string]any{
					"mode":   "sign",
					"policy": "Basic256Sha256",
					"server_trust": map[string]any{
						"type":        "pinned",
						"certificate": uuid.New(),
						"unconfirmed": false,
					},
				},
			))).Error().To(
				MatchError(ContainSubstring("changes only through a trust action")),
			)
		})

		disabled := server.Trust{
			Variant: server.ValidationDisabledTrust{},
		}
		disable := server.NewDisableValidationAction(server.DisableValidationPayload{})
		reset := server.NewResetTrustAction(server.ResetTrustPayload{})
		DescribeTable("Should change the trust with a trust action",
			func(from server.Trust, a server.Action, to server.Trust) {
				base.Connection.Security = signed(from)
				res := MustSucceed(server.Reduce(base, a))
				Expect(res.Connection.Security).To(Equal(signed(to)))
			},
			Entry("disable validation at first use", firstUse, disable, disabled),
			Entry("disable validation of a pin", pinned, disable, disabled),
			Entry("reset a pin", pinned, reset, firstUse),
			Entry("reset disabled validation", disabled, reset, firstUse),
		)

		DescribeTable("Should record who trusted a pinned certificate",
			func(from server.Trust, unconfirmedPin bool, to server.Trust) {
				base.Connection.Security = signed(from)
				res := MustSucceed(server.Reduce(base, server.NewPinAction(
					server.PinPayload{
						Endpoint:    base.Connection.Endpoint,
						Policy:      server.SecurityPolicyBasic256Sha256,
						Certificate: cert,
						Unconfirmed: unconfirmedPin,
					},
				)))
				Expect(res.Connection.Security).To(Equal(signed(to)))
			},
			Entry("the Driver pins at first use", firstUse, true, unconfirmed),
			Entry("a person pins at first use", firstUse, false, pinned),
			Entry("a person confirms an unconfirmed pin", unconfirmed, false, pinned),
			Entry("the Driver repeats its pin", unconfirmed, true, unconfirmed),
			Entry("the Driver repeats a confirmed pin", pinned, true, pinned),
		)

		DescribeTable("Should refuse a trust action on a connection without security",
			func(a server.Action) {
				Expect(server.Reduce(base, a)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("is not secured")),
				))
			},
			Entry("disable validation", disable),
			Entry("reset the trust", reset),
		)
	})

	It("Should ignore a set guarded for another login type", func() {
		res := MustSucceed(server.Reduce(base, server.NewSetAction(server.SetPayload{
			Path:  []string{"connection", "auth", "username"},
			Value: "op",
			Guards: []patch.Guard{
				{Path: []string{"connection", "auth", "type"}, Value: "username"},
			},
		})))
		Expect(res).To(Equal(base))
	})

	It("Should insert and remove the bindings by key", func() {
		res := MustSucceed(server.Reduce(
			base,
			server.NewInsertAction(server.InsertPayload{
				Path: []string{"reads"},
				Value: map[string]any{
					"key": "3", "node": "i=85", "field": "", "channel": 3,
				},
			}),
			server.NewRemoveAction(
				server.RemovePayload{Path: []string{"reads"}, Key: "2"},
			),
		))
		Expect(res.Reads).To(Equal([]server.Read{
			{Key: "3", Node: "i=85", Channel: 3},
		}))
	})

	It("Should keep the stored binding on an insert of a key in the list", func() {
		res := MustSucceed(server.Reduce(base, server.NewInsertAction(
			server.InsertPayload{
				Path: []string{"reads"},
				Value: map[string]any{
					"key": "2", "node": "i=85", "field": "", "channel": 2,
				},
			},
		)))
		Expect(res.Reads).To(Equal(base.Reads))
	})

	It("Should move a binding by key", func() {
		base.Writes = []server.Write{
			{Key: "4", Node: "i=1", Channel: 4},
			{Key: "5", Node: "i=2", Channel: 5},
		}
		after := "5"
		res := MustSucceed(server.Reduce(base, server.NewMoveAction(
			server.MovePayload{Path: []string{"writes"}, Key: "4", After: &after},
		)))
		Expect(res.Writes).To(Equal([]server.Write{
			{Key: "5", Node: "i=2", Channel: 5},
			{Key: "4", Node: "i=1", Channel: 4},
		}))
	})

	Describe("A path into an unresolved binding", func() {
		BeforeEach(func() {
			base.Unresolved = []server.Unresolved{{Variant: server.ReadUnresolved{
				Read: server.Read{Key: "6", Node: "ns=2;s=A", Channel: 6},
			}}}
		})
		setNode := func(kind string) server.Action {
			return server.NewSetAction(server.SetPayload{
				Path:  []string{"unresolved", "6", "node"},
				Value: "ns=2;s=B",
				Guards: []patch.Guard{
					{Path: []string{"unresolved", "6", "kind"}, Value: kind},
				},
			})
		}

		It("Should set a field of the binding of its kind", func() {
			res := MustSucceed(server.Reduce(base, setNode("read")))
			Expect(res.Unresolved).To(Equal([]server.Unresolved{{
				Variant: server.ReadUnresolved{Read: server.Read{
					Key: "6", Node: "ns=2;s=B", Channel: 6,
				}},
			}}))
		})

		It("Should ignore a set guarded for the other kind", func() {
			Expect(server.Reduce(base, setNode("write"))).To(Equal(base))
		})
	})

	Describe("Resolve", func() {
		BeforeEach(func() {
			base.Reads = nil
			base.Unresolved = []server.Unresolved{
				{Variant: server.ReadUnresolved{
					Read: server.Read{Key: "6", Node: "ns=2;s=A", Channel: 6},
				}},
				{Variant: server.WriteUnresolved{
					Write: server.Write{Key: "7", Node: "ns=2;s=B", Channel: 7},
				}},
			}
		})
		resolve := func(key, from string) server.Action {
			return server.NewResolveAction(server.ResolvePayload{
				Key:      key,
				From:     from,
				Node:     "nsu=urn:plc;s=X",
				Endpoint: base.Connection.Endpoint,
			})
		}

		It("Should move a read into the reads with the resolved node", func() {
			res := MustSucceed(server.Reduce(base, resolve("6", "ns=2;s=A")))
			Expect(res.Reads).To(Equal([]server.Read{
				{Key: "6", Node: "nsu=urn:plc;s=X", Channel: 6},
			}))
			Expect(res.Unresolved).To(Equal(base.Unresolved[1:]))
		})

		It("Should move a write into the writes with the resolved node", func() {
			res := MustSucceed(server.Reduce(base, resolve("7", "ns=2;s=B")))
			Expect(res.Writes).To(Equal([]server.Write{
				{Key: "7", Node: "nsu=urn:plc;s=X", Channel: 7},
			}))
			Expect(res.Unresolved).To(Equal(base.Unresolved[:1]))
		})

		DescribeTable("Should keep the server when the binding changed",
			func(key, from string) {
				Expect(server.Reduce(base, resolve(key, from))).To(Equal(base))
			},
			Entry("a removed binding", "8", "ns=2;s=A"),
			Entry("an edited node", "6", "ns=2;s=C"),
		)

		It("Should keep the server when its endpoint changed", func() {
			Expect(server.Reduce(base, server.NewResolveAction(server.ResolvePayload{
				Key:      "6",
				From:     "ns=2;s=A",
				Node:     "nsu=urn:plc;s=X",
				Endpoint: "opc.tcp://moved:4840",
			}))).To(Equal(base))
		})
	})

	It("Should reject a path past the rack", func() {
		Expect(server.Reduce(base, set([]string{"rack", "key"}, 2))).Error().
			To(MatchError(validate.ErrValidation))
	})

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(server.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})

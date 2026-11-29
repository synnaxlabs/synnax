// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package port_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiport "github.com/synnaxlabs/synnax/pkg/api/serial/port"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	portType   = resource.ID{Type: resource.TypeSerialPort}
	statusType = resource.ID{Type: resource.TypeStatus}
	allWrites  = []access.Action{
		access.ActionCreate,
		access.ActionUpdate,
		access.ActionDelete,
	}
)

var _ = Describe("Service", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = createUser(ctx) })

	newPort := func(overrides ...func(*port.Port)) port.Port {
		p := port.Port{
			Rack: svc.Rack.EmbeddedKey,
			Name: "Scale",
			Path: "/dev/ttyUSB0",
			Line: port.Line{BaudRate: 9600, DataBits: 8},
		}
		for _, override := range overrides {
			override(&p)
		}
		return p
	}
	// grantWrites lets u write any serial port, its status, and the rack it sits on.
	grantWrites := func(ctx SpecContext, r rack.Key) {
		GinkgoHelper()
		grant(ctx, u, allWrites, portType, statusType)
		grant(ctx, u, []access.Action{access.ActionUpdate}, r.ResourceID())
	}
	grantRetrieve := func(ctx SpecContext) {
		GinkgoHelper()
		grant(ctx, u, []access.Action{access.ActionRetrieve}, portType)
	}
	deletePort := func(ctx SpecContext, key port.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Serial.Ports.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	}
	createPort := func(ctx SpecContext) port.Port {
		GinkgoHelper()
		p := newPort()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Serial.Ports.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) { deletePort(ctx, p.Key) })
		return p
	}
	retrievePort := func(ctx SpecContext, key port.Key) port.Port {
		GinkgoHelper()
		var p port.Port
		Expect(svc.Serial.Ports.NewRetrieve().
			Where(port.MatchKeys(key)).
			Entry(&p).
			Exec(ctx, db)).To(Succeed())
		return p
	}

	Describe("Create", func() {
		It("Should mint a key when writes are granted", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiport.CreateRequest{Ports: []port.Port{newPort()}},
			))
			Expect(res.Ports[0].Key).ToNot(Equal(uuid.Nil()))
			deletePort(ctx, res.Ports[0].Key)
		})

		It("Should not echo a status the client sent", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			p := newPort(func(p *port.Port) {
				p.Status = &port.Status{Message: "Connected"}
			})
			res := MustSucceed(create(
				testutil.AuthedCtx(ctx, u),
				apiport.CreateRequest{Ports: []port.Port{p}},
			))
			Expect(res.Ports[0].Status).To(BeNil())
			deletePort(ctx, res.Ports[0].Key)
		})

		It("Should reject an empty path", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			p := newPort(func(p *port.Port) { p.Path = "" })
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiport.CreateRequest{Ports: []port.Port{p}},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should reject the request when create is not granted", func(
			ctx SpecContext,
		) {
			Expect(create(
				testutil.AuthedCtx(ctx, u),
				apiport.CreateRequest{Ports: []port.Port{newPort()}},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})

	Describe("Retrieve", func() {
		It("Should attach the status", func(ctx SpecContext) {
			p := createPort(ctx)
			grantRetrieve(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{
					Where:         &port.Where{Key: &filter.Set[port.Key]{Eq: &p.Key}},
					IncludeStatus: true,
				},
			))
			Expect(res.Ports).To(HaveLen(1))
			Expect(res.Ports[0].Status.Message).To(Equal("Status unknown"))
		})

		It("Should leave out the ports the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			p := createPort(ctx)
			res := MustSucceed(retrieve(
				testutil.AuthedCtx(ctx, u),
				apiport.RetrieveRequest{
					Where: &port.Where{Name: &filter.String{Eq: &p.Name}},
				},
			))
			Expect(res.Ports).To(BeEmpty())
		})
	})

	Describe("Dispatch", func() {
		set := func(key port.Key, path string, value any) apiport.DispatchRequest {
			return apiport.DispatchRequest{
				Key: key,
				Actions: []port.Action{port.NewSetAction(port.SetPayload{
					Path:  []string{path},
					Value: value,
				})},
			}
		}

		It("Should apply the actions", func(ctx SpecContext) {
			p := createPort(ctx)
			grantWrites(ctx, p.Rack)
			Expect(update(
				testutil.AuthedCtx(ctx, u),
				set(p.Key, "name", "Renamed"),
			)).Error().ToNot(HaveOccurred())
			Expect(retrievePort(ctx, p.Key).Name).To(Equal("Renamed"))
		})

		It("Should return not found for a missing port", func(ctx SpecContext) {
			grantWrites(ctx, svc.Rack.EmbeddedKey)
			Expect(update(
				testutil.AuthedCtx(ctx, u),
				set(uuid.New(), "name", "Missing"),
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should reject the request when update is not granted", func(
			ctx SpecContext,
		) {
			p := createPort(ctx)
			Expect(update(
				testutil.AuthedCtx(ctx, u),
				set(p.Key, "name", "Renamed"),
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrievePort(ctx, p.Key).Name).To(Equal(p.Name))
		})
	})

	Describe("Delete", func() {
		It("Should remove the port when delete is granted", func(ctx SpecContext) {
			p := createPort(ctx)
			grantWrites(ctx, p.Rack)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apiport.DeleteRequest{Keys: []port.Key{p.Key}},
			)).Error().ToNot(HaveOccurred())
			Expect(svc.Serial.Ports.NewRetrieve().
				Where(port.MatchKeys(p.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject the request when delete is not granted", func(
			ctx SpecContext,
		) {
			p := createPort(ctx)
			Expect(del(
				testutil.AuthedCtx(ctx, u),
				apiport.DeleteRequest{Keys: []port.Key{p.Key}},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrievePort(ctx, p.Key).Key).To(Equal(p.Key))
		})
	})
})

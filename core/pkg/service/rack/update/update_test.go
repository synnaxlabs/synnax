// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package update_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rack/update"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	const key rack.Key = 65537
	var (
		now   telem.TimeStamp
		svc   *update.Service
		check update.Check
		req   update.Request
	)
	BeforeEach(func() {
		now = telem.TimeStamp(100 * telem.Second)
		svc = update.New("0.63.1", func() telem.TimeStamp { return now })
		check = update.Check{
			Version:   "0.63.0",
			Platform:  "linux",
			Instance:  uuid.New(),
			Updatable: true,
		}
		req = update.Request{
			Key:     uuid.New(),
			Version: "0.63.1",
			Tasks:   []uuid.UUID{uuid.New()},
		}
	})

	Describe("Check", func() {
		It("Should return only the Driver release before a person asks", func() {
			Expect(svc.Check(key, check)).To(
				Equal(update.Answer{Version: new("0.63.1")}),
			)
		})

		It("Should return the request with its tasks until it ends", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			Expect(svc.Check(key, check).Request).To(HaveValue(Equal(req)))
			check.Request = &req.Key
			Expect(svc.Check(key, check).Request).To(HaveValue(Equal(req)))
			check.Stopping = true
			Expect(svc.Check(key, check).Request).To(HaveValue(Equal(req)))
		})

		It("Should keep the requests of two racks apart", func() {
			svc.Check(key, check)
			svc.Check(key+1, check)
			Expect(svc.Request(key, req)).To(Succeed())
			Expect(svc.Check(key+1, check).Request).To(BeNil())
		})

		It("Should end the request when the new version starts", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Instance, check.Version = uuid.New(), "0.63.1"
			Expect(svc.Check(key, check).Request).To(BeNil())
			state := svc.Retrieve(key)
			Expect(state.Requested).To(BeNil())
			Expect(state.Ended).To(HaveValue(Equal(update.Ended{Request: req})))
		})

		It("Should end a restart when a new instance has the same version", func() {
			svc.Check(key, check)
			req.Version = check.Version
			Expect(svc.Request(key, req)).To(Succeed())
			Expect(svc.Check(key, check).Request).To(HaveValue(Equal(req)))
			check.Instance = uuid.New()
			Expect(svc.Check(key, check).Request).To(BeNil())
			Expect(svc.Retrieve(key).Ended.Failure).To(BeNil())
		})

		// If the request stayed, the Driver would stop its tasks again and again.
		It("Should end the request when the old version starts again", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Request, check.Stopping = &req.Key, true
			svc.Check(key, check)
			check.Instance = uuid.New()
			check.Request, check.Stopping = nil, false
			Expect(svc.Check(key, check).Request).To(BeNil())
			failure := svc.Retrieve(key).Ended.Failure
			Expect(failure.Message).To(ContainSubstring("0.63.0"))
			Expect(failure.Description).To(ContainSubstring("0.63.1"))
		})

		It("Should end the request with the failure of the Driver", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Request = &req.Key
			check.Failure = &update.Failure{Message: "Failed to download the Driver"}
			Expect(svc.Check(key, check).Request).To(BeNil())
			Expect(svc.Retrieve(key).Ended).To(
				HaveValue(Equal(update.Ended{Request: req, Failure: check.Failure})),
			)
		})

		It("Should keep the request when the failure is about an earlier one", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Request = new(uuid.New())
			check.Failure = &update.Failure{Message: "Failed to download the Driver"}
			Expect(svc.Check(key, check).Request).To(HaveValue(Equal(req)))
		})

		It("Should drop a request that the Driver could act on only late", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			now = now.Add(31 * telem.Second)
			Expect(svc.Check(key, check).Request).To(BeNil())
			Expect(svc.Retrieve(key).Ended.Failure.Message).To(ContainSubstring("Lost"))
		})

		It("Should keep a request while the Driver stops its tasks", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Request, check.Stopping = &req.Key, true
			svc.Check(key, check)
			now = now.Add(10 * telem.Minute)
			Expect(svc.Retrieve(key).Requested).To(HaveValue(Equal(req)))
			check.Instance, check.Version = uuid.New(), "0.63.1"
			svc.Check(key, check)
			Expect(svc.Retrieve(key).Ended.Failure).To(BeNil())
		})
	})

	Describe("Request", func() {
		It("Should refuse a Driver that sent no check", func() {
			Expect(svc.Request(key, req)).To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a Driver that sent no check for 30 seconds", func() {
			svc.Check(key, check)
			now = now.Add(31 * telem.Second)
			Expect(svc.Request(key, req)).To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a Driver that no service can restart", func() {
			check.Updatable = false
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a version that is not on this Core", func() {
			svc.Check(key, check)
			req.Version = "0.64.0"
			Expect(svc.Request(key, req)).To(MatchError(validate.ErrValidation))
		})

		It("Should allow only a restart on a Core with no Driver release", func() {
			svc = update.New("0.0.0", func() telem.TimeStamp { return now })
			svc.Check(key, check)
			Expect(svc.Retrieve(key).Version).To(BeNil())
			req.Version = "0.0.0"
			Expect(svc.Request(key, req)).To(MatchError(validate.ErrValidation))
			req.Version = check.Version
			Expect(svc.Request(key, req)).To(Succeed())
		})

		It("Should refuse a second request", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			Expect(svc.Request(key, req)).To(MatchError(validate.ErrValidation))
		})

		It("Should drop the result of the last request", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Instance = uuid.New()
			svc.Check(key, check)
			req.Key = uuid.New()
			Expect(svc.Request(key, req)).To(Succeed())
			Expect(svc.Retrieve(key).Ended).To(BeNil())
		})
	})

	Describe("Retrieve", func() {
		It("Should wait for the Driver just after the Core started", func() {
			Expect(svc.Retrieve(key)).To(
				Equal(update.State{Version: new("0.63.1"), Waiting: true}),
			)
			now = now.Add(31 * telem.Second)
			Expect(svc.Retrieve(key).Waiting).To(BeFalse())
		})

		It("Should return the last check and its time", func() {
			svc.Check(key, check)
			checked := now
			now = now.Add(telem.Minute)
			state := svc.Retrieve(key)
			Expect(state.Check).To(HaveValue(Equal(check)))
			Expect(state.Checked).To(HaveValue(Equal(checked)))
		})
	})
})

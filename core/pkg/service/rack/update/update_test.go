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
	"github.com/synnaxlabs/synnax/pkg/service/task"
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
			CanUpdate: true,
		}
		req = update.Request{
			Key:     uuid.New(),
			Version: "0.63.1",
			Tasks:   []task.Key{uuid.New()},
		}
	})

	Describe("Check", func() {
		It("Should return no request before a person makes one", func() {
			Expect(svc.Check(key, check)).To(BeNil())
		})

		It("Should return the request with its tasks until it ends", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			Expect(svc.Check(key, check)).To(HaveValue(Equal(req)))
			check.Request, check.Stage = req.Key, update.StageDownloading
			Expect(svc.Check(key, check)).To(HaveValue(Equal(req)))
			check.Stage = update.StageStopping
			Expect(svc.Check(key, check)).To(HaveValue(Equal(req)))
		})

		It("Should keep the requests of two racks apart", func() {
			svc.Check(key, check)
			svc.Check(key+1, check)
			Expect(svc.Request(key, req)).To(Succeed())
			Expect(svc.Check(key+1, check)).To(BeNil())
		})

		It("Should end the request when the new version starts", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Instance, check.Version = uuid.New(), "0.63.1"
			Expect(svc.Check(key, check)).To(BeNil())
			state := svc.Retrieve(key)
			Expect(state.Requested).To(BeNil())
			Expect(state.Ended).To(HaveValue(Equal(update.Ended{Request: req})))
		})

		It("Should end a restart when a new instance has the same version", func() {
			svc.Check(key, check)
			req.Version = check.Version
			Expect(svc.Request(key, req)).To(Succeed())
			Expect(svc.Check(key, check)).To(HaveValue(Equal(req)))
			check.Instance = uuid.New()
			Expect(svc.Check(key, check)).To(BeNil())
			Expect(svc.Retrieve(key).Ended.Error).To(BeNil())
		})

		// If the request stayed, the Driver would stop its tasks again and again.
		It("Should end the request when the old version starts again", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Request, check.Stage = req.Key, update.StageStopping
			svc.Check(key, check)
			check.Instance = uuid.New()
			check.Request, check.Stage = uuid.Nil(), ""
			Expect(svc.Check(key, check)).To(BeNil())
			err := svc.Retrieve(key).Ended.Error
			Expect(err.Message).To(ContainSubstring("0.63.0"))
			Expect(err.Description).To(ContainSubstring("0.63.1"))
		})

		It("Should end the request with the error of the Driver", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Request = req.Key
			check.Error = &update.Error{Message: "Failed to download the Driver"}
			Expect(svc.Check(key, check)).To(BeNil())
			Expect(svc.Retrieve(key).Ended).To(
				HaveValue(Equal(update.Ended{Request: req, Error: check.Error})),
			)
		})

		It("Should keep the request when the error is about an earlier one", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Request = uuid.New()
			check.Error = &update.Error{Message: "Failed to download the Driver"}
			Expect(svc.Check(key, check)).To(HaveValue(Equal(req)))
		})

		It("Should drop a request that the Driver could act on only late", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			now = now.Add(31 * telem.Second)
			Expect(svc.Check(key, check)).To(BeNil())
			Expect(svc.Retrieve(key).Ended.Error.Message).To(ContainSubstring("Lost"))
		})

		It("Should keep a request while the Driver stops its tasks", func() {
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(Succeed())
			check.Request, check.Stage = req.Key, update.StageStopping
			svc.Check(key, check)
			now = now.Add(10 * telem.Minute)
			Expect(svc.Retrieve(key).Requested).To(HaveValue(Equal(req)))
			check.Instance, check.Version = uuid.New(), "0.63.1"
			svc.Check(key, check)
			Expect(svc.Retrieve(key).Ended.Error).To(BeNil())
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
			check.CanUpdate = false
			svc.Check(key, check)
			Expect(svc.Request(key, req)).To(MatchError(validate.ErrValidation))
		})

		It("Should refuse a version that is not on this Core", func() {
			svc.Check(key, check)
			req.Version = "0.64.0"
			Expect(svc.Request(key, req)).To(MatchError(validate.ErrValidation))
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
				Equal(update.State{Version: "0.63.1", Waiting: true}),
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
			Expect(state.Checked).To(Equal(checked))
		})
	})
})

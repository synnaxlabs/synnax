// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package common_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/transport/grpc/common"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type action struct {
	Name string `json:"name"`
}

var _ = Describe("Common", func() {
	Describe("Invalid", func() {
		It("Should return a validation error at the path", func() {
			err := common.Invalid(errors.New("bad input"), "config", "port")
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(err).To(MatchError(ContainSubstring("config.port")))
			Expect(err).To(MatchError(ContainSubstring("bad input")))
			pathErr := MustBeOK(errors.AsType[validate.PathError](err))
			Expect(pathErr.Path).To(Equal([]string{"config", "port"}))
		})
	})

	Describe("DecodeActions", func() {
		It("Should decode each action", func() {
			actions := MustSucceed(common.DecodeActions[action]([][]byte{
				[]byte(`{"name":"start"}`),
				[]byte(`{"name":"stop"}`),
			}))
			Expect(actions).To(Equal([]action{{Name: "start"}, {Name: "stop"}}))
		})

		It("Should return an empty slice for no actions", func() {
			actions := MustSucceed(common.DecodeActions[action](nil))
			Expect(actions).ToNot(BeNil())
			Expect(actions).To(BeEmpty())
		})

		It("Should return a validation error at the path of a bad action", func() {
			actions, err := common.DecodeActions[action]([][]byte{
				[]byte(`{"name":"start"}`),
				[]byte(`{"name":`),
			})
			Expect(actions).To(BeNil())
			Expect(err).To(MatchError(validate.ErrValidation))
			pathErr := MustBeOK(errors.AsType[validate.PathError](err))
			Expect(pathErr.Path).To(Equal([]string{"actions", "1"}))
		})
	})

	Describe("EncodeActions", func() {
		It("Should encode each action as JSON", func() {
			raw := MustSucceed(common.EncodeActions([]action{
				{Name: "start"},
				{Name: "stop"},
			}))
			Expect(raw).To(HaveLen(2))
			Expect(raw[0]).To(MatchJSON(`{"name":"start"}`))
			Expect(raw[1]).To(MatchJSON(`{"name":"stop"}`))
		})

		It("Should return an empty slice for no actions", func() {
			raw := MustSucceed(common.EncodeActions[action](nil))
			Expect(raw).ToNot(BeNil())
			Expect(raw).To(BeEmpty())
		})

		It("Should encode actions that DecodeActions decodes", func() {
			in := []action{{Name: "start"}, {Name: "stop"}}
			raw := MustSucceed(common.EncodeActions(in))
			Expect(MustSucceed(common.DecodeActions[action](raw))).To(Equal(in))
		})

		It("Should return an error when an action fails to encode", func() {
			Expect(common.EncodeActions([]any{action{Name: "start"}, make(chan int)})).
				Error().To(MatchError(ContainSubstring("failed to encode")))
		})
	})
	Describe("ParseKeys", func() {
		It("Should parse each key", func() {
			key := uuid.New()
			Expect(common.ParseKeys([]string{key.String()})).
				To(Equal([]uuid.UUID{key}))
		})

		It("Should return a validation error at keys for a bad key", func() {
			keys, err := common.ParseKeys([]string{"bad"})
			Expect(keys).To(BeNil())
			Expect(err).To(MatchError(validate.ErrValidation))
			pathErr := MustBeOK(errors.AsType[validate.PathError](err))
			Expect(pathErr.Path).To(Equal([]string{"keys"}))
		})
	})

	Describe("DecodeDispatch", func() {
		It("Should parse the key and decode each action", func() {
			key := uuid.New()
			req := MustSucceed(common.DecodeDispatch[action](
				key.String(),
				"batch",
				[][]byte{[]byte(`{"name":"start"}`)},
			))
			Expect(req.Key).To(Equal(key))
			Expect(req.DispatchKey).To(Equal("batch"))
			Expect(req.Actions).To(Equal([]action{{Name: "start"}}))
		})

		It("Should return a validation error at key for a bad key", func() {
			req, err := common.DecodeDispatch[action]("bad", "", nil)
			Expect(req).To(BeZero())
			Expect(err).To(MatchError(validate.ErrValidation))
			pathErr := MustBeOK(errors.AsType[validate.PathError](err))
			Expect(pathErr.Path).To(Equal([]string{"key"}))
		})

		It("Should return a validation error at the path of a bad action", func() {
			req, err := common.DecodeDispatch[action](
				uuid.New().String(),
				"batch",
				[][]byte{[]byte(`{"name":`)},
			)
			Expect(req).To(BeZero())
			Expect(err).To(MatchError(validate.ErrValidation))
			pathErr := MustBeOK(errors.AsType[validate.PathError](err))
			Expect(pathErr.Path).To(Equal([]string{"actions", "0"}))
		})
	})
})

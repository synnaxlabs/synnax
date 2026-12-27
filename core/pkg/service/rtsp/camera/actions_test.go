// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package camera_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base camera.Camera
	BeforeEach(func() {
		base = camera.Camera{
			Key:       uuid.New(),
			Rack:      1,
			Name:      "Test Stand Camera",
			Address:   net.Address{Host: "camera.example.com"},
			Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
			Auth:      camera.Auth{Variant: camera.NoneAuth{}},
			Reads:     []camera.Read{{Key: "live", Path: "/live", Channel: 4}},
		}
	})
	set := func(path []string, value any) camera.Action {
		return camera.NewSetAction(camera.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(camera.Reduce(
			base,
			camera.NewCreateAction(camera.CreatePayload{Camera: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"only the Core dispatches an RTSP camera create",
			)),
		))
	})

	It("Should set the name and keep the other fields", func() {
		res := MustSucceed(camera.Reduce(base, set([]string{"name"}, "Mixer Camera")))
		Expect(res.Name).To(Equal("Mixer Camera"))
		Expect(res.Address).To(Equal(base.Address))
		Expect(res.Reads).To(Equal(base.Reads))
	})

	It("Should set the port and remove it again", func() {
		res := MustSucceed(camera.Reduce(
			base,
			set([]string{"address", "port"}, 8554),
		))
		Expect(res.Address.Port).To(HaveValue(Equal(uint16(8554))))
		res = MustSucceed(camera.Reduce(res, camera.NewRemoveAction(
			camera.RemovePayload{Path: []string{"address"}, Key: "port"},
		)))
		Expect(res.Address.Port).To(BeNil())
	})

	It("Should change the transport by its type", func() {
		res := MustSucceed(camera.Reduce(base, set(
			[]string{"transport"},
			map[string]any{
				"type":         "tls",
				"server_trust": map[string]any{"type": "validation_disabled"},
			},
		)))
		Expect(res.Transport.Variant).To(Equal(tls.TLSTransport{
			ServerTrust: tls.ServerTrust{Variant: tls.ValidationDisabledServerTrust{}},
		}))
	})

	It("Should remove the password of a user name login", func() {
		password := uuid.New()
		base.Auth = camera.Auth{Variant: camera.UsernameAuth{
			Username: "op",
			Password: &password,
		}}
		res := MustSucceed(camera.Reduce(base, camera.NewRemoveAction(
			camera.RemovePayload{
				Path: []string{"auth"},
				Key:  "password",
				Guards: []patch.Guard{
					{Path: []string{"auth", "type"}, Value: "username"},
				},
			},
		)))
		Expect(res.Auth.Variant).To(Equal(camera.UsernameAuth{Username: "op"}))
	})

	It("Should ignore a set guarded for another login type", func() {
		res := MustSucceed(camera.Reduce(base, camera.NewSetAction(camera.SetPayload{
			Path:  []string{"auth", "username"},
			Value: "op",
			Guards: []patch.Guard{
				{Path: []string{"auth", "type"}, Value: "username"},
			},
		})))
		Expect(res).To(Equal(base))
	})

	It("Should replace the reads and keep the address", func() {
		res := MustSucceed(camera.Reduce(base, set(
			[]string{"reads"},
			[]map[string]any{{"key": "preview", "path": "/preview", "channel": 5}},
		)))
		Expect(res.Reads).To(Equal([]camera.Read{
			{Key: "preview", Path: "/preview", Channel: 5},
		}))
		Expect(res.Address).To(Equal(base.Address))
	})

	It("Should insert and remove one read and keep the others", func() {
		added := MustSucceed(camera.Reduce(base, camera.NewInsertAction(
			camera.InsertPayload{
				Path: []string{"reads"},
				Value: map[string]any{
					"key":     "preview",
					"path":    "/preview",
					"channel": 5,
				},
				After: new("live"),
			},
		)))
		Expect(added.Reads).To(Equal([]camera.Read{
			{Key: "live", Path: "/live", Channel: 4},
			{Key: "preview", Path: "/preview", Channel: 5},
		}))
		removed := MustSucceed(camera.Reduce(added, camera.NewRemoveAction(
			camera.RemovePayload{Path: []string{"reads"}, Key: "live"},
		)))
		Expect(removed.Reads).To(Equal([]camera.Read{
			{Key: "preview", Path: "/preview", Channel: 5},
		}))
	})

	It("Should reject an insert of a read with no key", func() {
		Expect(camera.Reduce(base, camera.NewInsertAction(camera.InsertPayload{
			Path:  []string{"reads"},
			Value: map[string]any{"path": "/preview", "channel": 5},
		}))).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should reject a path past the rack", func() {
		Expect(camera.Reduce(base, set([]string{"rack", "key"}, 2))).Error().
			To(MatchError(validate.ErrValidation))
	})

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(camera.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})

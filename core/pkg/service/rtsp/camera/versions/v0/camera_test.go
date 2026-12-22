// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	"encoding/json/v2"
	"io"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v0 "github.com/synnaxlabs/synnax/pkg/service/rtsp/camera/versions/v0"
	tls "github.com/synnaxlabs/synnax/pkg/service/tls/versions/v0"
	net "github.com/synnaxlabs/x/net/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
)

var _ = Describe("Camera", func() {
	camera := func() v0.Camera {
		return v0.Camera{
			Key:       uuid.MustParse("22222222-2222-4222-8222-222222222222"),
			Rack:      1,
			Name:      "Test Stand Camera",
			Address:   net.Address{Host: "camera.example.com"},
			Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
			Auth:      v0.Auth{Variant: v0.NoneAuth{}},
		}
	}
	full := func() v0.Camera {
		c := camera()
		c.Address.Port = new(uint16(322))
		c.Transport = tls.Transport{Variant: tls.TLSTransport{
			ServerTrust: tls.ServerTrust{
				Variant: tls.CertificateAuthorityServerTrust{Certificate: uuid.New()},
			},
		}}
		c.Auth = v0.Auth{Variant: v0.UsernameAuth{
			Username: "viewer",
			Password: new(uuid.New()),
		}}
		c.Reads = []v0.Read{
			{Key: "live", Path: "/Streaming/Channels/101", Channel: 2},
			{Key: "sub", Path: "/cam/realmonitor?channel=1&subtype=0", Channel: 3},
		}
		return c
	}

	It("Should have a table prefix of its own", func() {
		Expect(types.Name[v0.Camera]()).To(Equal("rtsp_camera"))
	})

	It("Should identify itself by its key", func() {
		c := camera()
		Expect(c.GorpKey()).To(Equal(c.Key))
		Expect(c.ResourceID()).To(Equal(resource.ID{
			Type: resource.TypeRTSPCamera,
			Key:  c.Key.String(),
		}))
	})

	It("Should apply the defaults", func() {
		var c v0.Camera
		Expect(json.Unmarshal([]byte(`{
			"key": "22222222-2222-4222-8222-222222222222",
			"rack": 1,
			"name": "Test Stand Camera",
			"address": {"host": "camera.example.com"}
		}`), &c)).To(Succeed())
		Expect(c).To(Equal(camera()))
		Expect(c.Validate()).To(Succeed())
	})

	It("Should round trip a camera through JSON", func() {
		c := full()
		Expect(c.Validate()).To(Succeed())
		var decoded v0.Camera
		Expect(json.Unmarshal(MustSucceed(json.Marshal(c)), &decoded)).To(Succeed())
		Expect(decoded).To(Equal(c))
	})

	DescribeTable("Should reject an invalid camera",
		func(change func(*v0.Camera), path string) {
			c := camera()
			change(&c)
			Expect(c.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(path)),
			))
		},
		Entry("no name", func(c *v0.Camera) { c.Name = "" }, "name"),
		Entry("no host", func(c *v0.Camera) { c.Address.Host = "" }, "address.host"),
		Entry("a host with a scheme", func(c *v0.Camera) {
			c.Address.Host = "rtsp://camera.example.com"
		}, "address.host"),
		Entry("no transport", func(c *v0.Camera) {
			c.Transport = tls.Transport{}
		}, "transport"),
		Entry("no auth", func(c *v0.Camera) { c.Auth = v0.Auth{} }, "auth.type"),
		Entry("an empty user name", func(c *v0.Camera) {
			c.Auth.Variant = v0.UsernameAuth{}
		}, "auth.username"),
		Entry("a user name with a colon", func(c *v0.Camera) {
			c.Auth.Variant = v0.UsernameAuth{Username: "a:b"}
		}, "auth.username"),
		Entry("a user name with a control character", func(c *v0.Camera) {
			c.Auth.Variant = v0.UsernameAuth{Username: "a\r\nb"}
		}, "auth.username"),
		Entry("a read with no key", func(c *v0.Camera) {
			c.Reads = []v0.Read{{Path: "/live", Channel: 2}}
		}, "reads.0.key"),
		Entry("a read with no path", func(c *v0.Camera) {
			c.Reads = []v0.Read{{Key: "live", Channel: 2}}
		}, "reads.0.path"),
		Entry("a read path with no leading slash", func(c *v0.Camera) {
			c.Reads = []v0.Read{{Key: "live", Path: "live", Channel: 2}}
		}, "reads.0.path"),
		Entry("a read path with a space", func(c *v0.Camera) {
			c.Reads = []v0.Read{{Key: "live", Path: "/live 1", Channel: 2}}
		}, "reads.0.path"),
		Entry("a read path with a fragment", func(c *v0.Camera) {
			c.Reads = []v0.Read{{Key: "live", Path: "/live#1", Channel: 2}}
		}, "reads.0.path"),
		Entry("a read path with a quote", func(c *v0.Camera) {
			c.Reads = []v0.Read{{Key: "live", Path: "/live\"", Channel: 2}}
		}, "reads.0.path"),
		Entry("a read path with a line break", func(c *v0.Camera) {
			c.Reads = []v0.Read{{Key: "live", Path: "/live\r\nX", Channel: 2}}
		}, "reads.0.path"),
		Entry("a read with no channel", func(c *v0.Camera) {
			c.Reads = []v0.Read{{Key: "live", Path: "/live"}}
		}, "reads.0.channel"),
	)

	DescribeTable("Should accept a valid camera",
		func(change func(*v0.Camera)) {
			c := camera()
			change(&c)
			Expect(c.Validate()).To(Succeed())
		},
		Entry("an IPv4 host", func(c *v0.Camera) { c.Address.Host = "192.168.1.64" }),
		Entry("a user name with no password", func(c *v0.Camera) {
			c.Auth.Variant = v0.UsernameAuth{Username: "viewer"}
		}),
		Entry("a read of the root path", func(c *v0.Camera) {
			c.Reads = []v0.Read{{Key: "live", Path: "/", Channel: 2}}
		}),
		Entry("a read path with a query", func(c *v0.Camera) {
			c.Reads = []v0.Read{
				{
					Key:     "live",
					Path:    "/axis-media/media.amp?videocodec=h264",
					Channel: 2,
				},
			}
		}),
	)

	Describe("msgpack", func() {
		roundTrip := func(in, out any) {
			GinkgoHelper()
			Expect(msgpack.Unmarshal(MustSucceed(msgpack.Marshal(in)), out)).
				To(Succeed())
		}

		It("Should round trip a camera", func() {
			c := full()
			var decoded v0.Camera
			roundTrip(c, &decoded)
			Expect(decoded).To(Equal(c))
		})

		DescribeTable("Should round trip an auth",
			func(a v0.Auth) {
				var decoded v0.Auth
				roundTrip(a, &decoded)
				Expect(decoded).To(Equal(a))
			},
			Entry("none", v0.Auth{Variant: v0.NoneAuth{}}),
			Entry("user name", v0.Auth{Variant: v0.UsernameAuth{
				Username: "viewer",
				Password: new(uuid.New()),
			}}),
			Entry("no variant", v0.Auth{}),
		)

		It("Should reject an unknown auth type", func() {
			raw := MustSucceed(msgpack.Marshal(map[string]any{"type": "unknown"}))
			Expect(msgpack.Unmarshal(raw, &v0.Auth{})).
				To(MatchError(validate.ErrValidation))
		})

		DescribeTable("Should reject an auth whose fields have the wrong type",
			func(fields map[string]any) {
				raw := MustSucceed(msgpack.Marshal(fields))
				Expect(msgpack.Unmarshal(raw, &v0.Auth{})).
					To(MatchError(ContainSubstring("msgpack: ")))
			},
			Entry("user name", map[string]any{"type": "username", "username": 1}),
			Entry("type", map[string]any{"type": []int{1}}),
		)

		It("Should reject a truncated auth", func() {
			Expect(msgpack.Unmarshal([]byte{0x81}, &v0.Auth{})).To(MatchError(io.EOF))
		})
	})
})

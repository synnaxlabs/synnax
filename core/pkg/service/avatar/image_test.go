// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package avatar_test

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Prepare", func() {
	var (
		db    *gorp.DB
		svc   *avatar.Service
		alice resource.ID
		red   = color.RGBA{R: 255, A: 255}
		blue  = color.RGBA{B: 255, A: 255}
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		users := openUsers(ctx, db)
		svc = MustOpen(avatar.OpenService(ctx, avatar.ServiceConfig{DB: db}))
		alice = createUser(ctx, db, users)
	})
	// stored prepares data, stores it, and decodes what the service stored.
	stored := func(ctx SpecContext, data []byte) image.Image {
		GinkgoHelper()
		img := MustSucceed(svc.Prepare(ctx, data))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Set(ctx, alice, img)
		})).To(Succeed())
		avatars := retrieve(ctx, db, svc, alice)
		Expect(avatars).To(HaveLen(1))
		return MustSucceed(jpeg.Decode(bytes.NewReader(pictureOf(avatars[0]))))
	}
	beCloseTo := func(c color.RGBA) OmegaMatcher {
		return WithTransform(func(actual color.Color) []int {
			r, g, b, _ := actual.RGBA()
			return []int{int(r >> 8), int(g >> 8), int(b >> 8)}
		}, HaveExactElements(
			BeNumerically("~", int(c.R), 6),
			BeNumerically("~", int(c.G), 6),
			BeNumerically("~", int(c.B), 6),
		))
	}

	DescribeTable("Should store each format as a 256 pixel square JPEG",
		func(ctx SpecContext, data func() []byte) {
			Expect(stored(ctx, data()).Bounds()).To(Equal(image.Rect(0, 0, 256, 256)))
		},
		Entry("PNG", func() []byte { return encodePNG(solid(300, 200, red)) }),
		Entry("JPEG", func() []byte {
			var b bytes.Buffer
			Expect(jpeg.Encode(&b, solid(40, 90, red), nil)).To(Succeed())
			return b.Bytes()
		}),
		Entry("GIF", func() []byte {
			var b bytes.Buffer
			Expect(gif.Encode(&b, solid(64, 64, red), nil)).To(Succeed())
			return b.Bytes()
		}),
		Entry("WebP", func() []byte {
			return MustSucceed(base64.StdEncoding.DecodeString(
				"UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==",
			))
		}),
	)

	DescribeTable("Should keep the center of a picture that is not square",
		func(ctx SpecContext, bounds, center image.Rectangle) {
			img := solid(bounds.Dx(), bounds.Dy(), red)
			draw.Draw(img, center, image.NewUniform(blue), image.Point{}, draw.Src)
			out := stored(ctx, encodePNG(img))
			for _, p := range []image.Point{{2, 2}, {253, 2}, {128, 128}, {2, 253}} {
				Expect(out.At(p.X, p.Y)).To(beCloseTo(blue))
			}
		},
		Entry("wide", image.Rect(0, 0, 900, 300), image.Rect(300, 0, 600, 300)),
		Entry("tall", image.Rect(0, 0, 300, 900), image.Rect(0, 300, 300, 600)),
	)

	It("Should make transparent parts white", func(ctx SpecContext) {
		out := stored(ctx, encodePNG(image.NewNRGBA(image.Rect(0, 0, 64, 64))))
		Expect(out.At(128, 128)).To(beCloseTo(color.RGBA{R: 255, G: 255, B: 255}))
	})

	It("Should drop the metadata of the picture", func(ctx SpecContext) {
		var b bytes.Buffer
		Expect(jpeg.Encode(&b, solid(64, 64, red), nil)).To(Succeed())
		comment := []byte("taken at the pad")
		tagged := append([]byte{0xff, 0xd8, 0xff, 0xfe, 0, byte(len(comment) + 2)},
			append(comment, b.Bytes()[2:]...)...)
		stored(ctx, tagged)
		picture := pictureOf(retrieve(ctx, db, svc, alice)[0])
		Expect(bytes.Contains(tagged, comment)).To(BeTrue())
		Expect(bytes.Contains(picture, comment)).To(BeFalse())
	})

	DescribeTable("Should refuse a picture",
		func(ctx SpecContext, data func() []byte, msg string) {
			Expect(svc.Prepare(ctx, data())).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("image: ")),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("that is empty", func() []byte { return nil }, "must be a JPEG"),
		Entry("that is an SVG", func() []byte {
			return []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
		}, "must be a JPEG"),
		Entry("with a broken header", func() []byte {
			return encodePNG(solid(8, 8, red))[:20]
		}, "cannot be read"),
		Entry("that ends early", func() []byte {
			data := encodePNG(solid(8, 8, red))
			return data[:len(data)-20]
		}, "cannot be read"),
		Entry("over 4096 pixels wide", func() []byte {
			return encodePNG(solid(4097, 1, red))
		}, "must be at most 4096 pixels on a side"),
		Entry("over 4096 pixels tall", func() []byte {
			return encodePNG(solid(1, 4097, red))
		}, "must be at most 4096 pixels on a side"),
	)

	It("Should accept a picture of 4096 pixels on a side", func(ctx SpecContext) {
		MustSucceed(svc.Prepare(ctx, encodePNG(solid(4096, 1, red))))
	})

	It("Should prepare a picture after one that failed to decode", func(
		ctx SpecContext,
	) {
		data := encodePNG(solid(8, 8, red))
		Expect(svc.Prepare(ctx, data[:len(data)-20])).Error().
			To(MatchError(validate.ErrValidation))
		MustSucceed(svc.Prepare(ctx, data))
	}, NodeTimeout(10e9))
})

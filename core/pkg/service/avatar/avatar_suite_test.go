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
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAvatar(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Avatar Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// solid returns an opaque picture of one color.
func solid(width, height int, c color.Color) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	return img
}

func encodePNG(img image.Image) []byte {
	GinkgoHelper()
	var b bytes.Buffer
	Expect(png.Encode(&b, img)).To(Succeed())
	return b.Bytes()
}

// openUsers opens the table of users in db without the user service, whose users each
// need a role.
func openUsers(ctx context.Context, db *gorp.DB) *gorp.Table[user.Key, *user.User] {
	GinkgoHelper()
	return MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[user.Key, *user.User]{
		DB:   db,
		Name: string(resource.TypeUser),
	}))
}

func createUser(
	ctx context.Context,
	db *gorp.DB,
	users *gorp.Table[user.Key, *user.User],
) resource.ID {
	GinkgoHelper()
	u := user.User{Key: uuid.New(), Name: "subject"}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return users.NewCreate().Entry(&u).Exec(ctx, tx)
	})).To(Succeed())
	return u.ResourceID()
}

func deleteUser(
	ctx context.Context,
	db *gorp.DB,
	users *gorp.Table[user.Key, *user.User],
	id resource.ID,
) {
	GinkgoHelper()
	key := MustSucceed(user.KeyFromResourceID(id))
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return users.NewDelete().
			Where(gorp.MatchKeys[user.Key, *user.User](key)).
			Exec(ctx, tx)
	})).To(Succeed())
}

// retrieve returns every stored avatar of subject.
func retrieve(
	ctx context.Context,
	db *gorp.DB,
	svc *avatar.Service,
	subject resource.ID,
) []avatar.Avatar {
	GinkgoHelper()
	var avatars []avatar.Avatar
	Expect(svc.NewRetrieve().
		Where(avatar.MatchSubjects(subject)).
		Entries(&avatars).
		Exec(ctx, db)).To(Succeed())
	return avatars
}

// pictureOf returns the stored picture of a, which must be an upload.
func pictureOf(a avatar.Avatar) []byte {
	GinkgoHelper()
	Expect(a.Variant).To(BeAssignableToTypeOf(avatar.UploadedAvatar{}))
	return a.Variant.(avatar.UploadedAvatar).Image
}

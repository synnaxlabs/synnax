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
	"image/png"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	authtestutil "github.com/synnaxlabs/synnax/pkg/api/auth/testutil"
	apiavatar "github.com/synnaxlabs/synnax/pkg/api/avatar"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAvatar(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Avatar Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db         *gorp.DB
	authSvc    *auth.Service
	createUser func(context.Context, string, string) user.User
	grant      func(context.Context, user.Key, access.Action, resource.ID)
	root       user.User
	creds      = auth.Credentials{
		Username: "api-avatar-suite-root",
		Password: "synnax-password",
	}
	// These handlers run their routes as the API layer binds them.
	setAvatar       freighter.UnaryHandler[apiavatar.SetRequest, struct{}]
	removeAvatar    freighter.UnaryHandler[apiavatar.RemoveRequest, struct{}]
	resetAvatar     freighter.UnaryHandler[apiavatar.ResetRequest, struct{}]
	retrieveAvatars freighter.UnaryHandler[
		apiavatar.RetrieveRequest,
		apiavatar.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	services := authtestutil.Open(ctx, creds)
	db, root = services.DB, services.Root
	createUser, grant = services.CreateUser, services.Grant
	authSvc = services.OpenAuth(ctx, nil)
	svc := MustSucceed(apiavatar.NewService(apiavatar.ServiceConfig{
		DB:     db,
		Avatar: MustOpen(avatar.OpenService(ctx, avatar.ServiceConfig{DB: db})),
		RBAC:   services.RBAC,
	}))
	binder := services.NewBinder()
	setAvatar = bind.WritePrepared(binder, svc.PrepareSet, svc.Set)
	removeAvatar = bind.Write(binder, svc.Remove)
	resetAvatar = bind.Write(binder, svc.Reset)
	retrieveAvatars = bind.Read(binder, svc.Retrieve)
})

// logIn returns the context of a request from the user with username.
func logIn(ctx context.Context, username string) freighter.Context {
	GinkgoHelper()
	_, token := MustSucceed2(authSvc.LogIn(ctx, auth.Proof{
		Variant: auth.PasswordProof{Username: username, Password: "synnax-password"},
	}, auth.Origin{}))
	return authtestutil.Authed(ctx, authSvc, token)
}

// picture returns a PNG file that the Core accepts.
func picture() []byte {
	GinkgoHelper()
	var b bytes.Buffer
	Expect(png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4)))).To(Succeed())
	return b.Bytes()
}

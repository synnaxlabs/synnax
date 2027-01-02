// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"context"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	authtestutil "github.com/synnaxlabs/synnax/pkg/api/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/api/auth/throttle"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestSession(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Auth Session Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db *gorp.DB
	// clock is the clock of authSvc.
	clock       *timetestutil.Clock
	authSvc     *auth.Service
	passwordSvc *password.Service
	apiKeySvc   *apikey.Service
	rbacSvc     *rbac.Service
	userSvc     *user.Service
	apiSvc      *session.Service
	// These handlers run their routes as the API layer binds them.
	deleteSessions   freighter.UnaryHandler[session.DeleteRequest, struct{}]
	retrieveSessions freighter.UnaryHandler[
		session.RetrieveRequest,
		session.RetrieveResponse,
	]
	createUser func(context.Context, string, string) user.User
	createKey  func(context.Context, resource.ID) string
	grant      func(context.Context, user.Key, access.Action, resource.ID)
	root       user.User
	creds      = auth.Credentials{
		Username: "api-session-suite-root",
		Password: "synnax-password",
	}
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	services := authtestutil.Open(ctx, creds)
	db, root = services.DB, services.Root
	passwordSvc, userSvc = services.Password, services.User
	apiKeySvc, rbacSvc = services.APIKey, services.RBAC
	clock = timetestutil.NewClock(time.Now())
	authSvc = services.OpenAuth(ctx, nil, auth.ServiceConfig{Clock: clock})
	createUser, createKey, grant = services.CreateUser, services.CreateKey, services.Grant
	apiSvc = newService(authSvc, newClock())
	binder := services.NewBinder()
	retrieveSessions = bind.Read(binder, func(
		ctx context.Context,
		snap bind.Snapshot,
		req session.RetrieveRequest,
	) (session.RetrieveResponse, error) {
		return apiSvc.Retrieve(ctx, snap, req)
	})
	deleteSessions = bind.Write(binder, apiSvc.Delete)
})

// newClock returns a clock that stands still.
func newClock() *timetestutil.Clock {
	return timetestutil.NewClock(time.Unix(1_700_000_000, 0))
}

func newService(svc *auth.Service, clock xtime.Clock) *session.Service {
	GinkgoHelper()
	return MustSucceed(session.NewService(session.ServiceConfig{
		DB:       db,
		Auth:     svc,
		Password: passwordSvc,
		User:     userSvc,
		Throttle: MustSucceed(throttle.New(throttle.Config{Clock: clock})),
	}))
}

func requestCtx(ctx context.Context) freighter.Context {
	return freighter.Context{Context: ctx, Params: freighter.Params{}}
}

func authed(ctx context.Context, token string) freighter.Context {
	GinkgoHelper()
	return authtestutil.Authed(ctx, authSvc, token)
}

// expectLegacyUser asserts that u encodes with every field a 0.60 client requires of a
// user.
func expectLegacyUser(u session.User, username string) {
	GinkgoHelper()
	var decoded map[string]any
	Expect(json.Codec.Decode(MustSucceed(json.Codec.Encode(u)), &decoded)).To(Succeed())
	Expect(decoded).To(HaveKey("key"))
	Expect(decoded).To(HaveKeyWithValue("username", username))
	Expect(decoded).To(HaveKeyWithValue("first_name", u.Name))
	Expect(decoded).To(HaveKeyWithValue("last_name", ""))
}

func passwordProof(username, pwd string) auth.Proof {
	return auth.Proof{Variant: auth.PasswordProof{
		Username: username, Password: pwd,
	}}
}

func keyProof(key string) auth.Proof {
	return auth.Proof{Variant: auth.APIKeyProof{
		APIKeyCredentials: auth.APIKeyCredentials{Key: key},
	}}
}

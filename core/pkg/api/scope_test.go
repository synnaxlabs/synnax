// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"net/url"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apipolicy "github.com/synnaxlabs/synnax/pkg/api/access/policy"
	apirole "github.com/synnaxlabs/synnax/pkg/api/access/role"
	"github.com/synnaxlabs/synnax/pkg/api/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	apiuser "github.com/synnaxlabs/synnax/pkg/api/user"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("A narrowed session", func() {
	// logIn opens a session of the root user that allows actions on each of types, and
	// returns its token.
	logIn := func(actions []access.Action, types ...resource.Type) string {
		GinkgoHelper()
		var res session.CreateResponse
		Expect(post("", "/api/v1/auth/session/create", session.CreateRequest{
			Proof: auth.Proof{Variant: auth.PasswordProof{
				Credentials: auth.Credentials{
					Username: "root",
					Password: "synnax-password",
				},
			}},
			Scope: &auth.Scope{
				Name:        "root, through Core B",
				Permissions: []auth.Permission{{Types: types, Actions: actions}},
			},
		}, &res)).To(Succeed())
		Expect(res.Session.Scope).ToNot(BeNil())
		return res.Token
	}

	Describe("Of channels alone", func() {
		var token string
		BeforeEach(func() {
			token = logIn(
				[]access.Action{access.ActionRetrieve},
				resource.TypeChannel,
			)
		})
		It("Should read channels", func() {
			var res map[string]any
			Expect(post(token, "/api/v1/channel/retrieve", struct{}{}, &res)).
				To(Succeed())
			Expect(res["channels"]).ToNot(BeEmpty())
		})
		DescribeTable("Should read nothing else that its user can read",
			func(path, field string) {
				var full, narrowed map[string]any
				Expect(post(rootToken, path, struct{}{}, &full)).To(Succeed())
				Expect(full[field]).ToNot(BeEmpty())
				Expect(post(token, path, struct{}{}, &narrowed)).To(Succeed())
				Expect(narrowed[field]).To(BeEmpty())
			},
			Entry("users", "/api/v1/user/retrieve", "users"),
			Entry("roles", "/api/v1/access/role/retrieve", "roles"),
			Entry("policies", "/api/v1/access/policy/retrieve", "policies"),
			Entry("racks", "/api/v1/rack/retrieve", "racks"),
		)
	})

	Describe("Of every record that decides access", func() {
		var (
			// token allows its session all that its scope can express.
			token string
			root  user.User
			// other is a user that the root user can change.
			other user.User
			r     rack.Rack
		)
		BeforeEach(func(ctx SpecContext) {
			token = logIn(
				access.AllActions,
				resource.TypeUser,
				resource.TypeRole,
				resource.TypePolicy,
				resource.TypeRack,
				resource.TypeGroup,
				resource.TypeBuiltin,
				resource.TypeSecret,
				resource.TypeCertificate,
			)
			Expect(svc.User.NewRetrieve().
				Where(user.MatchRootUser(true)).
				Entry(&root).
				Exec(ctx, db)).To(Succeed())
			other = CreateUser(ctx, db, svc)
			r = rack.Rack{Name: uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Rack.NewWriter(tx).Create(ctx, &r)
			})).To(Succeed())
		})

		DescribeTable("Should read users, roles, and policies",
			func(path, field string) {
				var res map[string]any
				Expect(post(token, path, struct{}{}, &res)).To(Succeed())
				Expect(res[field]).ToNot(BeEmpty())
			},
			Entry("users", "/api/v1/user/retrieve", "users"),
			Entry("roles", "/api/v1/access/role/retrieve", "roles"),
			Entry("policies", "/api/v1/access/policy/retrieve", "policies"),
		)

		// Each entry is one route that could give the session, or a new one, more than
		// its scope allows. The root user may do each of them in a full session.
		DescribeTable("Should be refused each route that could widen it",
			func(path string, req func() any) {
				Expect(post(token, "/api/v1"+path, req(), nil)).
					To(MatchError(access.ErrDenied))
			},
			Entry("a new API key of its user", "/auth/api-key/create", func() any {
				return apikey.CreateRequest{Name: "wider"}
			}),
			Entry("a new API key of another user", "/auth/api-key/create", func() any {
				return apikey.CreateRequest{Subject: other.ResourceID(), Name: "wider"}
			}),
			Entry("a new API key of a rack", "/auth/api-key/create", func() any {
				return apikey.CreateRequest{
					Subject: r.Key.ResourceID(),
					Name:    "wider",
				}
			}),
			Entry("the API keys of its user", "/auth/api-key/retrieve", func() any {
				return struct{}{}
			}),
			Entry("the sessions of its user", "/auth/session/retrieve", func() any {
				return struct{}{}
			}),
			Entry("the passwords of its user", "/auth/password/retrieve", func() any {
				return map[string]any{"subjects": []resource.ID{root.ResourceID()}}
			}),
			Entry("a password for another user", "/auth/password/create", func() any {
				return map[string]any{
					"subject":  other.ResourceID(),
					"username": uuid.New().String(),
					"password": "wider-password",
				}
			}),
			Entry("the password of its user", "/auth/password/set", func() any {
				return map[string]any{
					"subject":          root.ResourceID(),
					"password":         "wider-password",
					"current_password": "synnax-password",
				}
			}),
			Entry("the logins of its user", "/auth/oidc/retrieve", func() any {
				return struct{}{}
			}),
			Entry("an invite of another user", "/auth/oidc/invite/create", func() any {
				return map[string]any{"user": other.Key}
			}),
			Entry("the invites of its user", "/auth/oidc/invite/retrieve", func() any {
				return struct{}{}
			}),
			Entry("a new user", "/user/create", func() any {
				return apiuser.CreateRequest{
					Users: []user.User{{Name: "wider", Role: root.Role}},
				}
			}),
			Entry("the role of a user", "/user/dispatch", func() any {
				return apiuser.DispatchRequest{
					Key: other.Key,
					Actions: []user.Action{user.NewSetAction(user.SetPayload{
						Path:  []string{"role"},
						Value: root.Role,
					})},
				}
			}),
			Entry("the role of a user in a batch", "/batch", func() any {
				return map[string]any{"requests": []any{map[string]any{
					"endpoint": "/user/dispatch",
					"payload": apiuser.DispatchRequest{
						Key: other.Key,
						Actions: []user.Action{user.NewSetAction(user.SetPayload{
							Path:  []string{"role"},
							Value: root.Role,
						})},
					},
				}}}
			}),
			Entry("the delete of a user", "/user/delete", func() any {
				return apiuser.DeleteRequest{Keys: []user.Key{other.Key}}
			}),
			Entry("a new role", "/access/role/create", func() any {
				return apirole.CreateRequest{Roles: []role.Role{{Name: "wider"}}}
			}),
			Entry("a new policy", "/access/policy/create", func() any {
				return apipolicy.CreateRequest{Policies: []policy.Policy{{
					Name:    "wider",
					Role:    other.Role,
					Objects: []resource.ID{{Type: resource.TypeChannel}},
					Actions: access.AllActions,
				}}}
			}),
		)

		It("Should be refused the delete of a role", func(ctx SpecContext) {
			unused := role.Role{Name: uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.RBAC.Role.NewWriter(tx, false).Create(ctx, &unused)
			})).To(Succeed())
			Expect(post(token, "/api/v1/access/role/delete", apirole.DeleteRequest{
				Keys: []role.Key{unused.Key},
			}, nil)).To(MatchError(access.ErrDenied))
		})

		It("Should be refused the delete of a policy", func(ctx SpecContext) {
			p := policy.Policy{
				Name:    uuid.New().String(),
				Role:    other.Role,
				Objects: []resource.ID{{Type: resource.TypeChannel}},
				Actions: access.AllActions,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.RBAC.Policy.NewWriter(tx, false).Create(ctx, &p)
			})).To(Succeed())
			Expect(post(token, "/api/v1/access/policy/delete", apipolicy.DeleteRequest{
				Keys: []policy.Key{p.Key},
			}, nil)).To(MatchError(access.ErrDenied))
		})

		It("Should end its own session", func() {
			var res session.RenewResponse
			renew := "/api/v1/auth/session/renew"
			Expect(post(token, renew, struct{}{}, &res)).To(Succeed())
			Expect(post(token, "/api/v1/auth/session/delete", session.DeleteRequest{
				Keys: []auth.SessionKey{res.Session.Key},
			}, nil)).To(Succeed())
			Expect(post(token, renew, struct{}{}, nil)).
				To(MatchError(auth.ErrInvalidToken))
		})

		It("Should be refused a new secret for the API key that it logged in with",
			func() {
				var key apikey.CreateResponse
				Expect(post(
					rootToken,
					"/api/v1/auth/api-key/create",
					apikey.CreateRequest{Name: uuid.New().String()},
					&key,
				)).To(Succeed())
				var opened session.CreateResponse
				Expect(post(
					"",
					"/api/v1/auth/session/create",
					session.CreateRequest{
						Proof: auth.Proof{Variant: auth.APIKeyProof{
							APIKeyCredentials: auth.APIKeyCredentials{Key: key.Token},
						}},
						Scope: &auth.Scope{Name: "narrowed"},
					},
					&opened,
				)).To(Succeed())
				Expect(post(
					opened.Token,
					"/api/v1/auth/api-key/rotate",
					apikey.RotateRequest{Token: key.Token},
					nil,
				)).To(MatchError(access.ErrDenied))
			},
		)

		It("Should not change the role of a rack", func() {
			Expect(post(token, "/api/v1/rack/dispatch", map[string]any{
				"key": r.Key,
				"actions": []any{
					map[string]any{
						"type": "set",
						"set": map[string]any{
							"path":  []string{"role"},
							"value": root.Role,
						},
					},
				},
			}, nil)).To(MatchError(validate.ErrValidation))
		})

		// No importer reads these files yet, so the import refuses them for any
		// session. An importer for one of them must refuse a narrowed session here.
		DescribeTable("Should import no file that changes what a user may do",
			func(typ resource.Type) {
				path := "/api/v1/imex/import?freighterctxparams=" +
					url.QueryEscape(`{"filename":"wider.json"}`)
				Expect(post(token, path, map[string]any{
					"type": typ,
					"name": "wider",
				}, nil)).To(MatchError(ContainSubstring(
					"no importer registered for type",
				)))
			},
			Entry("a role", resource.TypeRole),
			Entry("a policy", resource.TypePolicy),
			Entry("a user", resource.TypeUser),
		)
	})
})

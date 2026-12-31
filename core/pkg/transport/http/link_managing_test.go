// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	"github.com/synnaxlabs/x/query"
)

// createUser creates a user of c with a built-in role, and returns it with an API key.
func (c linkedCore) createUser(
	ctx SpecContext,
	name, roleName string,
) (user.User, string) {
	GinkgoHelper()
	var r role.Role
	Expect(c.RBAC.Role.NewRetrieve().
		Where(role.MatchNames(roleName)).
		Entry(&r).
		Exec(ctx, c.db)).To(Succeed())
	u := user.User{Name: name, Role: r.Key}
	var apiKey string
	c.write(ctx, func(tx gorp.Tx) (err error) {
		if u, err = c.User.NewWriter(tx).Create(ctx, u); err != nil {
			return err
		}
		_, apiKey, err = c.APIKey.NewWriter(tx).Create(
			ctx, u.ResourceID(), "Link", apikey.Expiry{Variant: apikey.LongestExpiry{}},
		)
		return err
	})
	return u, apiKey
}

var _ = Describe("The role of a managing Core", func() {
	var (
		central, engine linkedCore
		onEngine        user.User
	)
	logIn := func(c linkedCore, apiKey string) map[string]string {
		GinkgoHelper()
		var login session.CreateResponse
		Expect(json.Codec.Decode(postJSON(
			c.server.Config.Handler, "/api/v1/auth/session/create", nil,
			session.CreateRequest{Proof: auth.Proof{Variant: auth.APIKeyProof{
				APIKeyCredentials: auth.APIKeyCredentials{Key: apiKey},
			}}},
		).Body, &login)).To(Succeed())
		return map[string]string{"Authorization": "Bearer " + login.Token}
	}
	refusal := func(g Gomega, res httptestutil.Response) error {
		g.Expect(res.StatusCode).To(Equal(http.StatusBadRequest))
		var payload errors.Payload
		g.Expect(json.Codec.Decode(res.Body, &payload)).To(Succeed())
		return api.NewErrorCodec().Decode(payload)
	}
	// updateThrough asks for an update of Engine as a person at Central through a link,
	// whose user on Engine has the role there, and returns the refusal.
	updateThrough := func(ctx SpecContext, here, there string) (refused error) {
		GinkgoHelper()
		visitor, apiKey := engine.createUser(ctx, "Central", there)
		engine.storeLink(ctx, "Central", "unused", link.AnswerRoute{User: visitor.Key})
		key := central.storeLink(ctx, "Engine", apiKey, dialRoute(engine.server.URL))
		_, personKey := central.createUser(ctx, "Alice", here)
		login := logIn(central, personKey)
		Eventually(func(g Gomega) {
			req, err := http.NewRequestWithContext(
				ctx, http.MethodPost,
				central.server.URL+"/api/v1/link/"+key.String()+"/installation/update",
				strings.NewReader(`{"version":"99.0.0"}`),
			)
			g.Expect(err).ToNot(HaveOccurred())
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Authorization", login["Authorization"])
			// A recorder cannot answer while it reads the call, which a link needs.
			res, err := httptestutil.Send(central.server.Client().Do, req)
			g.Expect(err).ToNot(HaveOccurred())
			refused = refusal(g, res)
			g.Expect(refused).ToNot(MatchError(link.ErrDown))
		}, 15*time.Second).Should(Succeed())
		return refused
	}
	BeforeEach(func(ctx SpecContext) {
		central, engine = openLinkedCore(ctx, "Central"), openLinkedCore(ctx, "Engine")
		onEngine, _ = engine.createUser(ctx, "Bob", "Viewer")
	})

	// A Core of a spec is no service, so it refuses an update only after the rights.
	DescribeTable("Should let only an Owner here update the other Core",
		func(ctx SpecContext, here, there string, want error) {
			Expect(updateThrough(ctx, here, there)).To(MatchError(want))
		},
		Entry("an Owner", "Owner", "Managing Core", query.ErrNotFound),
		Entry("an Engineer", "Engineer", "Managing Core", access.ErrDenied),
		Entry("a Managing Core", "Managing Core", "Managing Core", access.ErrDenied),
		Entry("an Owner whose Core is an Engineer there",
			"Owner", "Engineer", access.ErrDenied),
	)

	// A link passes no right on users and roles at all, so this uses the key directly,
	// as
	// somebody who stole it would.
	DescribeTable("Should not let the key of the link change who may do what there",
		func(ctx SpecContext, path string, body func() any) {
			_, apiKey := engine.createUser(ctx, "Central", "Managing Core")
			Expect(refusal(NewWithT(GinkgoT()), postJSON(
				engine.server.Config.Handler,
				"/api/v1/"+path,
				logIn(engine, apiKey),
				body(),
			))).To(MatchError(access.ErrDenied))
		},
		Entry("a new user", "user/create", func() any {
			return map[string]any{
				"users": []user.User{{Name: "Eve", Role: onEngine.Role}},
			}
		}),
		Entry("a removed user", "user/delete", func() any {
			return map[string]any{"keys": []user.Key{onEngine.Key}}
		}),
		Entry("a new role", "access/role/create", func() any {
			return map[string]any{"roles": []role.Role{{Name: "Eve"}}}
		}),
		Entry("an API key of a person", "auth/api-key/create", func() any {
			return map[string]any{"subject": onEngine.ResourceID(), "name": "Eve"}
		}),
		Entry("the license", "license/deactivate", func() any {
			return struct{}{}
		}),
		Entry("the name of the Core", "core/rename", func() any {
			return map[string]any{"name": "Eve"}
		}),
	)
})

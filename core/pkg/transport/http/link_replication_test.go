// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apireplication "github.com/synnaxlabs/synnax/pkg/api/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	httptestutil "github.com/synnaxlabs/x/http/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// pass sends body to path of the Core that the link of c with key leads to, as the
// administrator of c. A recorder cannot answer while it reads the call, which a link
// needs.
func (c linkedCore) pass(
	ctx SpecContext,
	key link.Key,
	path string,
	body any,
) httptestutil.Response {
	GinkgoHelper()
	req := MustSucceed(http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		c.server.URL+"/api/v1/link/"+key.String()+"/"+path,
		bytes.NewReader(MustSucceed(json.Marshal(body))),
	))
	req.Header.Set("Authorization", "Bearer "+c.token())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return MustSucceed(httptestutil.Send(c.server.Client().Do, req))
}

var _ = Describe("Replication over a link", func() {
	It(
		"Should let a person on the Core that gets the copies set the rules of the other",
		func(ctx SpecContext) {
			central := openLinkedCore(ctx, "Central")
			engine := openLinkedCore(ctx, "Engine")
			centralRoot, centralKey := central.rootKey(ctx)
			engineRoot, engineKey := engine.rootKey(ctx)
			toEngine := central.storeLink(
				ctx, "Engine", engineKey, link.AnswerRoute{User: centralRoot},
			)
			// Central can call Engine only when the link of Engine names a user for it.
			route := dialRoute(central.server.URL)
			route.User = &engineRoot
			toCentral := engine.storeLink(ctx, "Central", centralKey, route)
			ch := channel.Channel{Name: "p_01", DataType: telem.Float64T}
			engine.write(ctx, func(tx gorp.Tx) error {
				return engine.Channel.NewWriter(tx).Create(ctx, &ch)
			})

			By("Finding which link of the other Core leads here")
			Eventually(func(g Gomega) {
				res := central.pass(
					ctx,
					toEngine,
					"link/replication/destination/retrieve",
					apireplication.RetrieveDestinationsRequest{
						Cluster: &central.cluster,
					},
				)
				g.Expect(res.StatusCode).To(Equal(http.StatusOK), string(res.Body))
				var found apireplication.RetrieveDestinationsResponse
				g.Expect(json.Unmarshal(res.Body, &found)).To(Succeed())
				g.Expect(found.Destinations).
					To(HaveExactElements(HaveField("Link", toCentral)))
			}).WithTimeout(30 * time.Second).Should(Succeed())

			By("Creating a rule there")
			res := central.pass(
				ctx,
				toEngine,
				"link/replication/rule/create",
				apireplication.CreateRequest{Rules: []replication.Rule{{
					Link:       toCentral,
					Everything: true,
					Samples:    replication.Samples{Variant: replication.AllSamples{}},
				}}},
			)
			Expect(res.StatusCode).To(Equal(http.StatusOK), string(res.Body))
			Expect(MustSucceed(central.Replication.NewRetrieve().Count(
				ctx, central.db,
			))).To(BeZero())
			Expect(MustSucceed(engine.Replication.NewRetrieve().
				Where(replication.MatchLinks(toCentral)).
				Count(ctx, engine.db))).To(Equal(1))
			Eventually(func() (int, error) {
				return central.Channel.NewRetrieve().
					Where(channel.MatchOriginCore(engine.cluster)).
					Count(ctx, central.db)
			}).WithTimeout(30 * time.Second).Should(Equal(1))
		},
	)
})

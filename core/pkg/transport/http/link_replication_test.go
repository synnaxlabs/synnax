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
	apipolicy "github.com/synnaxlabs/synnax/pkg/api/link/replication/policy"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/policy"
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
	It("Should copy from another Core with one policy on the Core that gets the copy",
		func(ctx SpecContext) {
			plant := openLinkedCore(ctx, "Plant")
			engine := openLinkedCore(ctx, "Engine")
			plantRoot, plantKey := plant.rootKey(ctx)
			engineRoot, engineKey := engine.rootKey(ctx)
			toEngine := plant.storeLink(
				ctx, "Engine", engineKey, link.AnswerRoute{User: plantRoot},
			)
			// Plant can call Engine only when the link of Engine names a user for it.
			route := dialRoute(plant.server.URL)
			route.User = &engineRoot
			toPlant := engine.storeLink(ctx, "Plant", plantKey, route)
			ch := channel.Channel{Name: "p_01", DataType: telem.Float64T}
			engine.write(ctx, func(tx gorp.Tx) error {
				return engine.Channel.NewWriter(tx).Create(ctx, &ch)
			})

			By("Finding which link of the other Core leads here")
			Eventually(func(g Gomega) {
				res := plant.pass(
					ctx,
					toEngine,
					"link/replication/destination/retrieve",
					apireplication.RetrieveDestinationsRequest{Cluster: &plant.cluster},
				)
				g.Expect(res.StatusCode).To(Equal(http.StatusOK), string(res.Body))
				var found apireplication.RetrieveDestinationsResponse
				g.Expect(json.Unmarshal(res.Body, &found)).To(Succeed())
				g.Expect(found.Destinations).
					To(HaveExactElements(HaveField("Link", toPlant)))
			}).WithTimeout(30 * time.Second).Should(Succeed())

			By("Creating a policy here")
			res := plant.post(
				"/api/v1/link/replication/policy/create",
				"application/json",
				apipolicy.CreateRequest{Policies: []policy.Policy{{
					Cores:   []policy.Source{{Core: engine.cluster, Everything: true}},
					Samples: replication.Samples{Variant: replication.AllSamples{}},
				}}},
			)
			Expect(res.StatusCode).To(Equal(http.StatusOK), string(res.Body))
			Eventually(func() (int, error) {
				return plant.Channel.NewRetrieve().
					Where(channel.MatchOriginCore(engine.cluster)).
					Count(ctx, plant.db)
			}).WithTimeout(30 * time.Second).Should(Equal(1))
			Expect(MustSucceed(engine.Replication.NewRetrieve().
				Where(replication.MatchLinks(toPlant)).
				Count(ctx, engine.db))).To(Equal(1))
		},
	)
})

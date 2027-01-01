// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
)

var _ = Describe("Destination", func() {
	var (
		e *env
		r remote.Remote
	)
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx)
		r = e.create(ctx, newRemote(address, remote.TokenAuth{
			TLS:      systemRoots,
			Username: "rig",
			Token:    e.secret(ctx, "token"),
		}))
	})

	DescribeTable("Should report whether a change redirects the secret",
		func(ctx SpecContext, path []string, value any, redirects bool) {
			changed := remote.ResourceID(r.Key)
			holders := secrettestutil.Redirected(
				ctx, e.db, e.svc.Destination(), changed,
				func(tx gorp.Tx) error {
					return e.svc.NewWriter(tx).Apply(ctx, r.Key, remote.NewSetAction(
						remote.SetPayload{Path: path, Value: value},
					))
				},
			)
			if redirects {
				Expect(holders).To(ConsistOf(changed))
			} else {
				Expect(holders).To(BeEmpty())
			}
		},
		Entry("the URL", []string{"url"}, "https://other.example.com/rig.git", true),
		Entry("the certificate checks", []string{"auth", "server_trust"},
			map[string]any{"type": "validation_disabled"}, true),
		Entry("the user name", []string{"auth", "username"}, "other", true),
		Entry("the branch", []string{"branch"}, "develop", false),
		Entry("the folder", []string{"folder"}, "synnax", false),
	)
})

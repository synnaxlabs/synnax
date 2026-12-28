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
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		sigs *svctestutil.Signals
		e    *env
		auth remote.TokenAuth
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		sigs = svctestutil.OpenSignals(ctx)
		e = openEnvOn(ctx, sigs.Node.DB, sigs.Status, sigs.Provider)
		auth = remote.TokenAuth{
			TLS:      systemRoots,
			Username: "rig",
			Token:    e.secret(ctx, "token"),
		}
		sigs.Run()
	})

	svctestutil.ItPublishesEntries(
		"remote",
		func() svctestutil.Entries[remote.Remote, remote.Action, remote.Writer] {
			return svctestutil.Entries[remote.Remote, remote.Action, remote.Writer]{
				Signals:   sigs,
				Channel:   "sy_git_remote",
				NewWriter: e.svc.NewWriter,
				New:       func() remote.Remote { return newRemote(address, auth) },
				// A remote has no name, so change its branch.
				SetName: func(name string) remote.Action { return set("branch", name) },
			}
		},
	)
})

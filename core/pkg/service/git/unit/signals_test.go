// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
)

var _ = Describe("Signals", func() {
	It("Should tell clients of a service layer that the units changed", func(
		ctx SpecContext,
	) {
		const stand = "projects/bf_03"
		node := testutil.NewNode(ctx)
		l := layer.Start(ctx, node)
		e := &env{
			db: node.DB, git: l.Git, remote: l.GitRemote, commit: l.Commit,
			projects: l.Project,
		}
		e.storeToken(ctx, l.Secret)
		e.follow(ctx, "")
		head := e.push(ctx, "main", "", files{stand + "/a.json": "1"})
		p := e.project(ctx)
		var ch channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchNames(unit.SetChannelName)).
			Entry(&ch).
			Exec(ctx, node.DB)).To(Succeed())
		changes := svctestutil.OpenStreamer(ctx, l.Framer, ch.Key())
		e.apply(ctx, p, head, stand)
		Expect(svctestutil.ReceiveJSON[string](changes)).To(Equal("units"))
		Expect(l.GitUnit.Retrieve(ctx)).To(Equal([]unit.Unit{
			unitOf(p, unit.CurrentState{}),
		}))
	})
})

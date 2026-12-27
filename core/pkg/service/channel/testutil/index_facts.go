// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"encoding/json"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v3 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// StageIndexFacts stages in tx that the channel index was an index channel, and that it
// timed each channel of timed, as the migration of a v0.62 store does.
func StageIndexFacts(
	ctx context.Context,
	tx gorp.Tx,
	index channel.Key,
	timed ...channel.Key,
) {
	ginkgo.GinkgoHelper()
	for _, key := range append([]channel.Key{index}, timed...) {
		blob := xtestutil.MustSucceed(json.Marshal(v3.StagedIndexFact{
			Index:   index,
			IsIndex: key == index,
		}))
		gomega.Expect(tx.Set(
			ctx, []byte(v3.IndexFactKVPrefix+key.String()), blob,
		)).To(gomega.Succeed())
	}
}

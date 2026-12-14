// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = ShouldNotLeakGoroutinesPerSpec()

func TestImpact(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Impact Suite", SuiteConfig())
}

// picksOf returns picks keyed by the records that their text keys name.
func picksOf(picks map[string]impact.Effect) map[resource.ID]impact.Effect {
	GinkgoHelper()
	parsed := make(map[resource.ID]impact.Effect, len(picks))
	for text, pick := range picks {
		parsed[MustSucceed(resource.ParseID(text))] = pick
	}
	return parsed
}

// noNames returns an empty name for each of ids.
func noNames(_ context.Context, _ gorp.Snapshot, ids []resource.ID) ([]string, error) {
	return make([]string, len(ids)), nil
}

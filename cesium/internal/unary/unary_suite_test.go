// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

func TestUnary(t *testing.T) {
	RegisterFailHandler(Fail)
	SetDefaultEventuallyTimeout(testutil.EventuallyTimeout)
	RunSpecs(t, "Unary Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// hasDataFor returns whether db has data in tr, or true if a writer controls part of
// tr.
func hasDataFor(
	ctx context.Context,
	db *unary.DB,
	tr telem.TimeRange,
) (bool, error) {
	hasData, release, err := db.OpenHold(ctx, tr)
	if err != nil {
		return false, err
	}
	release()
	return hasData, nil
}

func deleteRange(ctx context.Context, db *unary.DB, tr telem.TimeRange) error {
	del, release, err := db.OpenDelete(ctx, tr)
	if err != nil {
		return err
	}
	defer release()
	_, err = del(ctx)
	return err
}

// writeIndexed writes index to indexDB and data to db, both from start.
func writeIndexed(
	ctx context.Context,
	indexDB, db *unary.DB,
	start telem.TimeStamp,
	index, data telem.Series,
) {
	GinkgoHelper()
	Expect(testutil.WriteUnary(ctx, indexDB, start, index)).To(Succeed())
	Expect(testutil.WriteUnary(ctx, db, start, data)).To(Succeed())
}

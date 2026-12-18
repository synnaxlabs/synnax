// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/io/fs"
)

var _ = Describe("Check: a skipped channel that names a live index", func() {
	It("Should close the DB", func(ctx SpecContext) {
		disk := fs.NewMem()
		_, data := createIndexed(ctx, disk)
		setMeta(disk, data, map[string]any{"data_type": ""})
		db, errs := openReporting(ctx, disk)
		Expect(errs).To(Receive(beMarked(cesium.ErrMetaInvalid)))
		Expect(db.Close(ctx)).To(Succeed())
	})
})

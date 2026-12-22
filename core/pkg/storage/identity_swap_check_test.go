// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the telemetry directory of a database after the Core made "+
	"another database in its place", func() {
	It("Should refuse the first database, whose metadata the second one changed", func(
		ctx SpecContext,
	) {
		dir := newDataDir()
		cfg := storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
		}
		l, closeLayer := MustSucceed2(openOnLog(ctx, cfg))
		write(ctx, l, 1, indexCh.Key, dataCh.Key)
		Expect(closeLayer()).To(Succeed())

		// The Core starts on an empty telemetry directory, as on a volume that failed
		// to mount, and makes a second database there.
		ts := filepath.Join(dir, "cesium")
		Expect(os.Rename(ts, ts+".first")).To(Succeed())
		_, closeLayer = MustSucceed2(openOnLog(ctx, cfg))
		Expect(closeLayer()).To(Succeed())
		Expect(os.RemoveAll(ts)).To(Succeed())
		Expect(os.Rename(ts+".first", ts)).To(Succeed())

		Expect(storage.OpenLayer(ctx, cfg)).Error().To(markedBy(cesium.ErrIdentity))
	})
})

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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Empty iterator bounds", func() {
	It("Should keep the view at End when Start exceeds End", func(ctx SpecContext) {
		db := MustOpen(unary.Open(ctx, unary.Config{
			FS: fs.NewMem(),
			Channel: channel.Channel{
				Key: 1, Index: 1, IsIndex: true, DataType: telem.TimestampT,
			},
			Instrumentation: PanicLogger(),
		}))
		i := MustOpen(db.OpenIterator(unary.IteratorConfig{
			Bounds: telem.TimeStampMax.Range(-2),
		}))
		Expect(i.Bounds()).To(Equal(telem.TimeStamp(-2).Range(-2)))
		Expect(i.View()).To(Equal(i.Bounds()))
		i.SetBounds(telem.TimeStamp(9).Range(4))
		Expect(i.Bounds()).To(Equal(telem.TimeStamp(4).Range(4)))
		Expect(i.View()).To(Equal(i.Bounds()))
	})
})

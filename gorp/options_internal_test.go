// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp

import (
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("Options", func() {
	ginkgo.It("Should warn about a wait past 500 ms by default", func() {
		gomega.Expect(newOptions(nil).WaitWarning).
			To(gomega.Equal(500 * time.Millisecond))
	})

	ginkgo.It("Should keep a wait warning that the caller sets", func() {
		o := newOptions([]Option{WithWaitWarning(time.Second)})
		gomega.Expect(o.WaitWarning).To(gomega.Equal(time.Second))
	})
})

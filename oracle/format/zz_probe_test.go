// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package format_test

import (
	"fmt"
	"os"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
)

var _ = ReportAfterSuite("timing probe", func(r Report) {
	if os.Getenv("CI") == "" {
		return
	}
	specs := slices.Clone(r.SpecReports)
	slices.SortFunc(specs, func(a, b SpecReport) int {
		return int(b.RunTime - a.RunTime)
	})
	var b strings.Builder
	for _, s := range specs[:min(15, len(specs))] {
		_, _ = fmt.Fprintf(
			&b,
			"%8.3fs %s %s\n",
			s.RunTime.Seconds(),
			s.State,
			s.FullText(),
		)
	}
	Fail("TIMING PROBE\n" + b.String())
})

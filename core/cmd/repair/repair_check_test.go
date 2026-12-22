// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package repair_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Repair check", func() {
	It("Should repair on the answer yes, written in full", func(ctx SpecContext) {
		dir := GinkgoT().TempDir()
		l, closeLayer := openDir(ctx, dir, false)
		Expect(l.TS.CreateChannel(ctx, cesium.Channel{
			Key:      indexKey,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		commit(ctx, l, 1)
		closeLayer()
		l, closeLayer = openDir(ctx, dir, true)
		commit(ctx, l, 2)
		Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
		closeLayer()
		out := MustSucceed(runRepairIn(strings.NewReader("yes\n"), dir, "--adopt"))
		Expect(out).To(ContainSubstring("Adopted the telemetry files."))
		Expect(stamps(ctx, dir)).
			To(Equal([]telem.TimeStamp{1 * telem.SecondTS, 2 * telem.SecondTS}))
	})

	DescribeTable("Should refuse a data directory that holds no Core, and change "+
		"nothing in it", func(flag string, missing bool) {
		dir := GinkgoT().TempDir()
		if missing {
			dir = filepath.Join(dir, "typo")
		}
		Expect(runRepair(dir, flag, "--yes")).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("found no data of a Core in")),
		))
		if missing {
			Expect(dir).ToNot(BeAnExistingFile())
			return
		}
		Expect(os.ReadDir(dir)).To(BeEmpty())
	},
		Entry("--adopt on an empty directory", "--adopt", false),
		Entry("--convert on an empty directory", "--convert", false),
		Entry("--adopt on a missing directory", "--adopt", true),
		Entry("--convert on a missing directory", "--convert", true),
	)

	It("Should name the file of each file to set aside", func(ctx SpecContext) {
		dir := GinkgoT().TempDir()
		WriteSynced(ctx, dir, []telem.TimeStamp{1, 2}, []telem.TimeStamp{3},
			[]telem.TimeStamp{4})
		BreakCommit(dir, 3*telem.SecondTS)
		key := strconv.Itoa(int(IndexKey))
		// No record names segment 0xff, so the repair sets its file aside.
		stray := filepath.Join(dir, "cesium", key, "00000000000000ff.seg")
		Expect(os.WriteFile(stray, make([]byte, 8), 0o600)).To(Succeed())
		out, err := runRepair(dir)
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(out).To(MatchRegexp(
			`Files to set aside\nCHANNEL +FILE +BYTES +REASON\n%s +%s +8 +no record `+
				`names it\n`,
			key,
			regexp.QuoteMeta(key+"/00000000000000ff.seg"),
		))
	})
})

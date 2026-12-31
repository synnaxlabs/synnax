// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pebblekv_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	pebblev1 "github.com/cockroachdb/pebble"
	"github.com/cockroachdb/pebble/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/kv/pebblekv"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("IsFile", func() {
	expectFiles := func(dir string) {
		GinkgoHelper()
		entries := MustSucceed(os.ReadDir(dir))
		Expect(entries).ToNot(BeEmpty())
		for _, entry := range entries {
			Expect(pebblekv.IsFile(entry.Name())).To(BeTrue(), entry.Name())
		}
	}

	// A backup of the key-value store leaves out each name that IsFile does not know,
	// so a kind of file that a later Pebble adds must fail here.
	It("Should hold for each file of a database", func() {
		dir := GinkgoT().TempDir()
		opts := &pebble.Options{FormatMajorVersion: pebble.FormatNewest}
		opts.Experimental.ValueSeparationPolicy = func() pebble.ValueSeparationPolicy {
			return pebble.ValueSeparationPolicy{
				Enabled:               true,
				MinimumSize:           1 << 10,
				MaxBlobReferenceDepth: 4,
			}
		}
		for i := range 3 {
			db := MustSucceed(pebble.Open(dir, opts))
			key := fmt.Appendf(nil, "key-%d", i)
			Expect(db.Set(key, make([]byte, 1<<16), pebble.Sync)).To(Succeed())
			Expect(db.Flush()).To(Succeed())
			Expect(db.Set([]byte("key"), key, pebble.Sync)).To(Succeed())
			expectFiles(dir)
			Expect(db.Close()).To(Succeed())
			expectFiles(dir)
		}
		for _, kind := range []string{
			"LOCK", "MANIFEST-*", "OPTIONS-*", "marker.*", "*.sst", "*.blob", "*.log",
		} {
			Expect(filepath.Glob(filepath.Join(dir, kind))).ToNot(BeEmpty(), kind)
		}
	})

	It("Should hold for the log that Pebble reads after a failover", func() {
		dir := GinkgoT().TempDir()
		db := MustSucceed(pebble.Open(dir, &pebble.Options{}))
		Expect(db.Set([]byte("key"), []byte("value"), pebble.Sync)).To(Succeed())
		Expect(db.Close()).To(Succeed())
		logs := MustSucceed(filepath.Glob(filepath.Join(dir, "*.log")))
		Expect(logs).To(HaveLen(1))
		failover := strings.TrimSuffix(logs[0], ".log") + "-001.log"
		Expect(os.Rename(logs[0], failover)).To(Succeed())
		Expect(pebblekv.IsFile(filepath.Base(failover))).To(BeTrue())
		db = MustOpen(pebble.Open(dir, &pebble.Options{}))
		value, closer := MustSucceed2(db.Get([]byte("key")))
		Expect(value).To(Equal([]byte("value")))
		Expect(closer.Close()).To(Succeed())
	})

	It("Should hold for each file of a database of the oldest format", func() {
		dir := GinkgoT().TempDir()
		for range 2 {
			db := MustSucceed(pebblev1.Open(dir, &pebblev1.Options{}))
			Expect(db.Set([]byte("key"), []byte("value"), pebblev1.Sync)).To(Succeed())
			Expect(db.Flush()).To(Succeed())
			expectFiles(dir)
			Expect(db.Close()).To(Succeed())
			expectFiles(dir)
		}
	})

	DescribeTable("Should know the files that Pebble writes at times",
		func(name string) { Expect(pebblekv.IsFile(name)).To(BeTrue()) },
		Entry("a blob file", "000012.blob"),
		Entry("the old temporary file", "CURRENT.000012.dbtmp"),
		Entry("the temporary file", "temporary.000012.dbtmp"),
	)

	DescribeTable("Should not hold for another name",
		func(name string) { Expect(pebblekv.IsFile(name)).To(BeFalse()) },
		Entry("no name", ""),
		Entry("a directory of the file system", "lost+found"),
		Entry("the time-series engine", "cesium"),
		Entry("a log of another program", "server.log"),
		Entry("a copy of a file", "CURRENT.old"),
		Entry("a copy of a table", "000012.sst.bak"),
		Entry("a name that ends like one", "old-000012.sst"),
		Entry("a manifest with no number", "MANIFEST-old"),
		Entry("a marker with no value", "marker.txt"),
	)
})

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

	"github.com/cockroachdb/pebble/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	. "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// checkpointer is the part of pebble.DB that copies a store while it is open.
type checkpointer interface {
	Checkpoint(dir string, opts ...pebble.CheckpointOption) error
}

// copyMetadata copies the key-value store of the open Layer l to a new data directory
// that holds nothing else, and returns that directory.
func copyMetadata(l *storage.Layer) string {
	GinkgoHelper()
	dir := filepath.Join(GinkgoT().TempDir(), "rebuilt")
	Expect(os.Mkdir(dir, 0o700)).To(Succeed())
	kv, ok := l.KV.(checkpointer)
	Expect(ok).To(BeTrue(), "the key-value store has no Checkpoint")
	Expect(kv.Checkpoint(
		filepath.Join(dir, "kv"),
		pebble.WithFlushedWAL(),
	)).To(Succeed())
	return dir
}

func listed(dir string) []string {
	GinkgoHelper()
	var names []string
	for _, e := range MustSucceed(os.ReadDir(dir)) {
		names = append(names, e.Name())
	}
	return names
}

var _ = Describe("Proof 1: a rebuild on an empty machine", func() {
	cfgOf := func(dir string) storage.LayerConfig {
		return storage.LayerConfig{
			Dirname:     dir,
			Version:     "0.63.0",
			LogFileSize: LogFileSize,
		}
	}

	DescribeTable("the copy of the key-value store of an open Layer",
		func(ctx SpecContext, withVersion bool) {
			src := filepath.Join(GinkgoT().TempDir(), "source")
			a, closeA := MustSucceed2(openOnLog(ctx, cfgOf(src)))
			DeferCleanup(func() { Expect(closeA()).To(Succeed()) })
			Expect(a.KV.Set(ctx, []byte("proof"), []byte("record"))).To(Succeed())
			write(ctx, a, 100, indexCh.Key, dataCh.Key)
			first := MustSucceed(storedIdentity(a))
			GinkgoWriter.Printf(
				"source: identity %016x, files %v\n",
				first,
				listed(src),
			)

			dir := copyMetadata(a)
			// The source goes on after the copy, so the copy is older than it.
			write(ctx, a, 200, indexCh.Key, dataCh.Key)
			if withVersion {
				writeFile(filepath.Join(dir, "VERSION"), "0.63.0")
			}

			b, err := storage.OpenLayer(ctx, cfgOf(dir))
			GinkgoWriter.Printf("open 1 of the rebuilt folder: err=%v\n", err)
			Expect(err).ToNot(HaveOccurred())
			GinkgoWriter.Printf("starts an update: %v\n", b.Update != nil)
			if b.Update != nil {
				Expect(b.Update.Commit()).To(Succeed())
			}
			stop := GoRun(ctx, b.Run)
			second := MustSucceed(storedIdentity(b))
			GinkgoWriter.Printf(
				"rebuilt: identity in the store %016x, in the files %016x, same as the "+
					"source %v, files %v\n",
				second,
				b.TS.Identity().DB,
				second == first,
				listed(dir),
			)
			Expect(b.TS.Identity().DB).To(Equal(second))
			record, closer := MustSucceed2(b.KV.Get([]byte("proof")))
			Expect(string(record)).To(Equal("record"))
			Expect(closer.Close()).To(Succeed())
			Expect(MustSucceed(samplesOf(ctx, b))).To(BeEmpty())

			// New samples first, then the original older ones behind them.
			write(ctx, b, 300, indexCh.Key, dataCh.Key)
			write(ctx, b, 200, indexCh.Key, dataCh.Key)
			write(ctx, b, 100, indexCh.Key, dataCh.Key)
			Expect(MustSucceed(samplesOf(ctx, b))).To(Equal(oldSamples(100, 200, 300)))
			Expect(stop()).To(Succeed())
			Expect(b.Close(ctx)).To(Succeed())

			again, closeAgain := MustSucceed2(openOnLog(ctx, cfgOf(dir)))
			third := MustSucceed(storedIdentity(again))
			GinkgoWriter.Printf("open 2: identity %016x\n", third)
			Expect(third).To(Equal(second))
			Expect(MustSucceed(samplesOf(ctx, again))).
				To(Equal(oldSamples(100, 200, 300)))
			write(ctx, again, 400, indexCh.Key, dataCh.Key)
			Expect(MustSucceed(samplesOf(ctx, again))).
				To(Equal(oldSamples(100, 200, 300, 400)))
			Expect(closeAgain()).To(Succeed())
		},
		Entry("alone in the folder", false),
		Entry("with the version file beside it", true),
	)

	It("a second backup put over a rebuilt Core that already has samples", func(
		ctx SpecContext,
	) {
		src := filepath.Join(GinkgoT().TempDir(), "source")
		a, closeA := MustSucceed2(openOnLog(ctx, cfgOf(src)))
		DeferCleanup(func() { Expect(closeA()).To(Succeed()) })
		write(ctx, a, 100, indexCh.Key, dataCh.Key)
		dir, newer := copyMetadata(a), copyMetadata(a)

		b, closeB := MustSucceed2(openOnLog(ctx, cfgOf(dir)))
		write(ctx, b, 100, indexCh.Key, dataCh.Key)
		Expect(closeB()).To(Succeed())
		Expect(os.RemoveAll(filepath.Join(dir, "kv"))).To(Succeed())
		Expect(os.Rename(
			filepath.Join(newer, "kv"),
			filepath.Join(dir, "kv"),
		)).To(Succeed())

		l, closeL, err := openOnLog(ctx, cfgOf(dir))
		GinkgoWriter.Printf("open after the second backup: err=%v\n", err)
		if err == nil {
			GinkgoWriter.Printf("samples: %v\n", MustSucceed(samplesOf(ctx, l)))
			Expect(closeL()).To(Succeed())
			return
		}
		GinkgoWriter.Printf("is ErrIdentity: %v\n", MatchesIdentity(err))
	})
})

// MatchesIdentity reports whether err is the refusal of files of another database.
func MatchesIdentity(err error) bool {
	ok, matchErr := MatchError(cesium.ErrIdentity).Match(err)
	return ok && matchErr == nil
}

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
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a take over whose resume finds a corrupt trailer", func() {
	It("Should report the segment to the error handler, seal it, and start a new one",
		func(ctx SpecContext) {
			var (
				mu   sync.Mutex
				errs []error
				fs   = xfs.NewMem()
			)
			db := MustOpenContext(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithErrorHandler(func(err error) {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
				}),
			))
			StartRun(db.Run)
			sent := func() []error {
				mu.Lock()
				defer mu.Unlock()
				return slices.Clone(errs)
			}
			idx, text := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{idx, text}
			types := testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: text, Index: idx, DataType: telem.StringT},
			)
			session := func(start telem.TimeStamp, texts ...string) {
				GinkgoHelper()
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    idx,
					Start:    start,
					Types:    types,
				}))
				stamps := make([]telem.TimeStamp, len(texts))
				for i := range texts {
					stamps[i] = start + telem.TimeStamp(i)*telem.SecondTS
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeries(stamps),
					telem.NewSeriesV(texts...),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			segments := func() []string {
				GinkgoHelper()
				var names []string
				for _, info := range MustSucceed(fs.List(strconv.Itoa(int(text)))) {
					if strings.HasSuffix(info.Name(), ".seg") {
						names = append(names, info.Name())
					}
				}
				return names
			}
			// Sample 1 starts in block 0 and spans block 1, so block 1 has no sample
			// start, and the stream ends 17 bytes into block 2. The check of the tail
			// at a take over reads the tail and block 1. The resume walks back from
			// block 1 to block 0, the last block with a sample start.
			// Each variable sample is a 4 byte length and then its bytes.
			long := 2*segment.BlockSize + 17 - (4 + 1) - 4
			session(10*telem.SecondTS, "a", strings.Repeat("b", long))
			names := segments()
			Expect(names).To(HaveLen(1))
			// Flip a byte of first_pos in the trailer of block 0. The crc of the block
			// data stays intact, so only the checksum of the trailer finds the flip.
			dir := MustSucceed(fs.Sub(strconv.Itoa(int(text))))
			f := MustSucceed(dir.Open(names[0], os.O_RDWR))
			b := make([]byte, 1)
			// The trailer of block 0 follows its data, at file offset BlockSize.
			MustSucceed(f.ReadAt(b, segment.BlockSize))
			b[0] ^= 0xFF
			MustSucceed(f.WriteAt(b, segment.BlockSize))
			Expect(f.Close()).To(Succeed())
			Expect(sent()).To(BeEmpty())
			session(20*telem.SecondTS, "c", "d")
			Eventually(sent).Should(ConsistOf(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(
					MatchRegexp(
						`sealed segment [0-9]+ of channel [0-9]+, whose tail fails its check`,
					),
				),
			)))
			Expect(segments()).To(SatisfyAll(HaveLen(2), ContainElement(names[0])))
			fr := MustSucceed(
				db.Read(ctx, (20 * telem.SecondTS).Range(22*telem.SecondTS), text),
			)
			Expect(fr.Get(text).Series).To(HaveLen(1))
			Expect(fr.Get(text).Series[0]).To(MatchSeriesDataV("c", "d"))
		})
})

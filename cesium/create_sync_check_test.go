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
	"encoding/json"
	"fmt"
	"path"
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// dataFile matches the name of a file that holds the committed data of a channel: its
// samples, or the index of its domains.
var dataFile = regexp.MustCompile(`^(\d+|index)\.domain$`)

var _ = Describe("Create durability", func() {
	// dataIn reports whether fs holds a data file of key with bytes in it.
	dataIn := func(fs xfs.FS, key cesium.ChannelKey) bool {
		infos, err := fs.List(channelKeyToPath(key))
		if err != nil {
			return false
		}
		for _, info := range infos {
			if dataFile.MatchString(info.Name()) && info.Size() > 0 {
				return true
			}
		}
		return false
	}
	// metaIn reports whether fs holds the whole meta file of key: JSON that a crash
	// did not cut or zero.
	metaIn := func(fs xfs.FS, key cesium.ChannelKey) bool {
		data, err := xfs.ReadFile(fs, path.Join(channelKeyToPath(key), "meta.json"))
		return err == nil && len(data) > 0 && json.Valid(data)
	}

	// createAndWrite creates an index and a data channel in one call, then writes and
	// commits to both three times. It returns a crash image of each step after the
	// create returns, and the keys of the channels.
	createAndWrite := func(ctx SpecContext) ([]createImage, []cesium.ChannelKey) {
		GinkgoHelper()
		disk := MustSucceed(fault.New(fault.Config{}))
		m := &createImager{disk: disk}
		db := openDBOnFS(ctx, createImageFS{FS: disk, m: m})
		stop := GoRun(ctx, db.Run)
		index, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{index, data}
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      index,
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      data,
				Index:    index,
				DataType: telem.Int64T,
			},
		)).To(Succeed())
		m.armed.Store(true)
		m.take("return of CreateChannel")
		for i := range 3 {
			first := telem.TimeStamp(10*i + 1)
			Expect(commitFrame(ctx, db, first*telem.SecondTS, telem.MultiFrame(
				keys,
				[]telem.Series{
					telem.NewSeriesSecondsTSV(first, first+1),
					telem.NewSeriesV[int64](1, 2),
				},
			))).To(Succeed())
			m.take(fmt.Sprintf("return of write %d", i+1))
		}
		Expect(stop()).To(Succeed())
		Expect(db.Close()).To(Succeed())
		m.take("return of Close")
		Expect(m.err).ToNot(HaveOccurred())
		Expect(m.images).ToNot(BeEmpty())
		return m.images, keys
	}

	It("Should never leave the data of a channel beside a missing or damaged meta "+
		"file, at a crash at any step after CreateChannel returns",
		func(ctx SpecContext) {
			images, keys := createAndWrite(ctx)
			withData := 0
			for _, img := range images {
				for _, key := range keys {
					if !dataIn(img.disk, key) {
						continue
					}
					withData++
					Expect(metaIn(img.disk, key)).To(
						BeTrue(),
						"channel %d holds data beside a missing or damaged meta file "+
							"after a crash at the %s",
						key,
						img.step,
					)
				}
			}
			Expect(withData).To(BeNumerically(">", 0))
		})

	It(
		"Should keep the whole meta file of each channel that CreateChannel created, at "+
			"a crash at any step after it returns",
		func(ctx SpecContext) {
			images, keys := createAndWrite(ctx)
			for _, img := range images {
				for _, key := range keys {
					Expect(metaIn(img.disk, key)).To(
						BeTrue(),
						"channel %d has no whole meta file after a crash at the %s",
						key,
						img.step,
					)
				}
			}
		},
	)
})

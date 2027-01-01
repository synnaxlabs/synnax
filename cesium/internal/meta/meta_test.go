// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package meta_test

import (
	jsonv2 "encoding/json/v2"
	"os"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Meta", func() {
	for fsName, openFS := range FileSystems {
		var fs fs.FS
		BeforeEach(func() {
			fs = openFS()
		})
		Context("FS: "+fsName, func() {
			Describe("Corrupted Meta file", func() {
				Specify("Corrupted meta.json", func() {
					key := GenerateChannelKey()
					subFs := MustSucceed(fs.Sub(strconv.Itoa(int(key))))
					Expect(writeMeta(
						subFs,
						channel.Channel{
							Key:      key,
							Virtual:  true,
							DataType: telem.Int64T,
						},
						json.Codec,
					)).To(Succeed())

					f := MustSucceed(subFs.Open("meta.json", os.O_WRONLY))
					Expect(f.Write([]byte("heheheha"))).To(Equal(8))
					Expect(f.Close()).To(Succeed())

					Expect(meta.Read(subFs, json.Codec)).Error().
						To(SatisfyAll(
							Satisfy(func(err error) bool {
								return errors.Is(err, meta.ErrInvalid)
							}),
							MatchError(ContainSubstring(
								"error decoding meta in folder for channel %d",
								key,
							)),
						))
				})
			})

			Describe("Legacy meta names", func() {
				// A database written before IsIndex, Virtual and Concurrency carried
				// json tags stored them under their Go field names. The meta codec
				// matches names case-insensitively so those databases still open.
				Specify("Should read a meta.json written under Go field names", func() {
					key := GenerateChannelKey()
					subFs := MustSucceed(fs.Sub(strconv.Itoa(int(key))))
					f := MustSucceed(subFs.Open("meta.json", os.O_CREATE|os.O_WRONLY))
					legacy := []byte(`{"name":"Faraday","data_type":"int64",` +
						`"key":` + strconv.Itoa(int(key)) +
						`,"index":0,"IsIndex":true,"Virtual":false,` +
						`"Concurrency":1,"version":1}`)
					Expect(f.Write(legacy)).To(Equal(len(legacy)))
					Expect(f.Close()).To(Succeed())

					ch := MustSucceed(meta.Read(
						subFs,
						json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true)),
					))
					Expect(ch.Key).To(Equal(key))
					Expect(ch.IsIndex).To(BeTrue())
					Expect(ch.Virtual).To(BeFalse())
				})
			})
		})
	}
})

// writeMeta encodes ch with codec into the metadata file of fsys.
func writeMeta(fsys fs.FS, ch channel.Channel, codec encoding.Codec) error {
	data, err := codec.Encode(ch)
	if err != nil {
		return err
	}
	return fs.WriteFile(fsys, meta.File, data)
}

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
				Specify("Corrupted meta.json", func(ctx SpecContext) {
					key := GenerateChannelKey()
					subFs := MustSucceed(fs.Sub(strconv.Itoa(int(key))))
					ch := MustSucceed(meta.Open(
						ctx,
						subFs,
						channel.Channel{
							Key:      key,
							Virtual:  true,
							DataType: telem.Int64T,
						},
						json.Codec,
					))
					Expect(ch.Key).To(Equal(key))

					f := MustSucceed(subFs.Open("meta.json", os.O_WRONLY))
					Expect(f.Write([]byte("heheheha"))).To(Equal(8))
					Expect(f.Close()).To(Succeed())

					Expect(meta.Open(ctx, subFs, ch, json.Codec)).Error().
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

				Specify("Metadata of another channel", func(ctx SpecContext) {
					key := GenerateChannelKey()
					subFs := MustSucceed(fs.Sub(strconv.Itoa(int(key))))
					other := channel.Channel{
						Key:      GenerateChannelKey(),
						Virtual:  true,
						DataType: telem.Int64T,
					}
					MustSucceed(meta.Open(ctx, subFs, other, json.Codec))
					Expect(
						meta.Open(ctx, subFs, channel.Channel{Key: key}, json.Codec),
					).
						Error().
						To(SatisfyAll(
							Satisfy(func(err error) bool {
								return errors.Is(err, meta.ErrInvalid)
							}),
							MatchError(ContainSubstring(
								"metadata names channel <%d> in the directory of "+
									"channel <%d>",
								other.Key,
								key,
							)),
						))
				})
			})

			Describe("Legacy meta names", func() {
				// A database written before IsIndex, Virtual and Concurrency carried
				// json tags stored them under their Go field names. The meta codec
				// matches names case-insensitively so those databases still open.
				Specify("Should clear the index flag on a virtual channel", func(
					ctx SpecContext,
				) {
					key := GenerateChannelKey()
					subFs := MustSucceed(fs.Sub(strconv.Itoa(int(key))))
					f := MustSucceed(subFs.Open("meta.json", os.O_CREATE|os.O_WRONLY))
					// Validate rejects this pair, so the record only stays readable
					// because the migration runs first.
					legacy := []byte(`{"name":"Faraday","data_type":"timestamp",` +
						`"key":` + strconv.Itoa(int(key)) +
						`,"index":0,"IsIndex":true,"Virtual":true,"version":2}`)
					Expect(f.Write(legacy)).To(Equal(len(legacy)))
					Expect(f.Close()).To(Succeed())

					ch := MustSucceed(meta.Open(
						ctx,
						subFs,
						channel.Channel{Key: key},
						json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true)),
					))
					Expect(ch.Virtual).To(BeTrue())
					Expect(ch.IsIndex).To(BeFalse())
				})

				Specify("Should migrate a legacy file without rewriting it", func(
					ctx SpecContext,
				) {
					key := GenerateChannelKey()
					faulty := WrapFaultyFS(MustSucceed(fs.Sub(strconv.Itoa(int(key)))))
					f := MustSucceed(faulty.Open("meta.json", os.O_CREATE|os.O_WRONLY))
					legacy := []byte(`{"name":"Faraday","data_type":"timestamp",` +
						`"key":` + strconv.Itoa(int(key)) +
						`,"index":0,"IsIndex":true,"version":2}`)
					Expect(f.Write(legacy)).To(Equal(len(legacy)))
					Expect(f.Close()).To(Succeed())

					faulty.SetOptions(WithFailWrite())
					codec := json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true))
					ch := MustSucceed(meta.Open(
						ctx, faulty, channel.Channel{Key: key}, codec,
					))
					Expect(ch.IsIndex).To(BeTrue())
					Expect(ch.Version).To(Equal(channel.VersionCurrent))
					Expect(faulty.Exists("meta.json.tmp")).To(BeFalse())
				})

				Specify("Should read a meta.json written under Go field names", func(
					ctx SpecContext,
				) {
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
						ctx,
						subFs,
						json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true)),
					))
					Expect(ch.Key).To(Equal(key))
					Expect(ch.IsIndex).To(BeTrue())
					Expect(ch.Virtual).To(BeFalse())
				})
			})

			Describe("Impossible meta configurations", func() {
				DescribeTable(
					"meta configs",
					func(ctx SpecContext, ch channel.Channel, badField string) {
						key := GenerateChannelKey()
						subFs := MustSucceed(fs.Sub(strconv.Itoa(int(key))))
						createdChannel := MustSucceed(
							meta.Open(
								ctx,
								subFs,
								channel.Channel{
									Key:      key,
									Virtual:  true,
									DataType: telem.Int64T,
								},
								json.Codec,
							),
						)
						Expect(createdChannel.Key).To(Equal(key))

						f := MustSucceed(subFs.Open("meta.json", os.O_WRONLY))
						Expect(json.Codec.EncodeStream(f, ch)).To(Succeed())
						Expect(f.Close()).To(Succeed())

						Expect(meta.Open(ctx, subFs, ch, json.Codec)).Error().
							To(SatisfyAll(
								Satisfy(func(err error) bool {
									return errors.Is(err, meta.ErrInvalid)
								}),
								MatchError(ContainSubstring(badField)),
							))
					},
					Entry(
						"datatype not set",
						channel.Channel{Key: GenerateChannelKey(), Virtual: true},
						"data_type",
					),
					Entry(
						"virtual indexed",
						channel.Channel{
							Key:      GenerateChannelKey(),
							Virtual:  true,
							Index:    500000000,
							DataType: telem.Int64T,
						},
						"virtual channel cannot be indexed",
					),
					Entry(
						"index not type timestamp",
						channel.Channel{
							Key:      GenerateChannelKey(),
							IsIndex:  true,
							DataType: telem.Float32T,
						},
						"index channel must be of type timestamp",
					),
				)
			})

			Describe("Open", func() {
				It("Should return an encode error and write no meta file", func(
					ctx SpecContext,
				) {
					key := GenerateChannelKey()
					subFs := MustSucceed(fs.Sub(strconv.Itoa(int(key))))
					Expect(meta.Open(
						ctx,
						subFs,
						channel.Channel{
							Key:      key,
							Virtual:  true,
							DataType: telem.Int64T,
						},
						encodeFailCodec{Codec: json.Codec},
					)).Error().To(MatchError(errEncode))
					Expect(subFs.Exists(meta.File)).To(BeFalse())
				})
			})

			Describe("Write", func() {
				It("Should replace the metadata file that a directory holds", func(
					ctx SpecContext,
				) {
					key := GenerateChannelKey()
					subFs := MustSucceed(fs.Sub(strconv.Itoa(int(key))))
					old := channel.Channel{Key: key, Index: 1, DataType: telem.Float32T}
					Expect(meta.Write(subFs, old, json.Codec)).To(Succeed())
					written := channel.Channel{
						Key:      key,
						Index:    1,
						DataType: telem.Int64T,
					}
					Expect(meta.Write(subFs, written, json.Codec)).To(Succeed())
					Expect(meta.Read(ctx, subFs, json.Codec)).
						To(HaveField("DataType", telem.Int64T))
				})

				It("Should refuse an invalid channel and write no meta file", func() {
					subFs := MustSucceed(fs.Sub("1"))
					Expect(meta.Write(
						subFs,
						channel.Channel{Key: 1},
						json.Codec,
					)).To(MatchError(ContainSubstring("data_type")))
					Expect(subFs.Exists(meta.File)).To(BeFalse())
				})
			})
		})
	}
})

var errEncode = errors.New("encode failed")

type encodeFailCodec struct{ encoding.Codec }

func (encodeFailCodec) Encode(any) ([]byte, error) { return nil, errEncode }

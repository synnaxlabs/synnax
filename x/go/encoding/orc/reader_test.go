// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package orc_test

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/encoding/orc"
	. "github.com/synnaxlabs/x/testutil"
)

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

var _ = Describe("Reader", func() {
	It("Should correctly read primitive values", func() {
		w := orc.NewWriter(13)
		w.Uint8(1)
		w.Uint32(256)
		w.Uint64(1024)
		r := orc.NewReader(bytesReader(w.Bytes()))
		Expect(r.Uint8()).To(Equal(uint8(1)))
		Expect(r.Uint32()).To(Equal(uint32(256)))
		Expect(r.Uint64()).To(Equal(uint64(1024)))
	})

	It("Should return error on EOF", func() {
		r := orc.NewReader(bytesReader([]byte{1, 2}))
		Expect(r.Uint8()).To(Equal(uint8(1)))
		Expect(r.Uint32()).Error().To(MatchError(io.ErrUnexpectedEOF))
	})

	It("Should return EOF when no data remains", func() {
		r := orc.NewReader(bytesReader([]byte{1}))
		Expect(r.Uint8()).To(Equal(uint8(1)))
		Expect(r.Uint8()).Error().To(MatchError(io.EOF))
	})

	It("Should read arbitrary bytes", func() {
		data := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
		r := orc.NewReader(bytesReader(data))
		buf := make([]byte, 4)
		Expect(r.Read(buf)).To(Equal(4))
		Expect(buf).To(Equal([]byte{1, 2, 3, 4}))
		Expect(r.Read(buf)).To(Equal(4))
		Expect(buf).To(Equal([]byte{5, 6, 7, 8}))
	})

	It("Should read signed integers", func() {
		w := orc.NewWriter(0)
		w.Int8(-1)
		w.Int16(-256)
		w.Int32(-65536)
		w.Int64(-1)
		r := orc.NewReader(bytesReader(w.Bytes()))
		Expect(r.Int8()).To(Equal(int8(-1)))
		Expect(r.Int16()).To(Equal(int16(-256)))
		Expect(r.Int32()).To(Equal(int32(-65536)))
		Expect(r.Int64()).To(Equal(int64(-1)))
	})

	It("Should read floats", func() {
		w := orc.NewWriter(0)
		w.Float32(3.14)
		w.Float64(2.71828)
		r := orc.NewReader(bytesReader(w.Bytes()))
		f32 := MustSucceed(r.Float32())
		Expect(math.Abs(float64(f32) - 3.14)).To(BeNumerically("<", 0.001))
		f64 := MustSucceed(r.Float64())
		Expect(math.Abs(f64 - 2.71828)).To(BeNumerically("<", 0.00001))
	})

	It("Should read bools", func() {
		w := orc.NewWriter(0)
		w.Bool(true)
		w.Bool(false)
		w.Bool(true)
		r := orc.NewReader(bytesReader(w.Bytes()))
		Expect(r.Bool()).To(BeTrue())
		Expect(r.Bool()).To(BeFalse())
		Expect(r.Bool()).To(BeTrue())
	})

	It("Should read length-prefixed bytes", func() {
		w := orc.NewWriter(0)
		w.WriteWithLen([]byte{10, 20, 30})
		w.WriteWithLen([]byte{})
		r := orc.NewReader(bytesReader(w.Bytes()))
		Expect(r.ReadWithLen()).To(Equal([]byte{10, 20, 30}))
		Expect(r.ReadWithLen()).To(Equal([]byte{}))
	})

	It("Should reject ReadWithLen exceeding Config.MaxCollectionLen", func() {
		w := orc.NewWriter(0)
		w.WriteWithLen([]byte{1, 2, 3})
		r := orc.NewReader(bytesReader(w.Bytes()), orc.Config{MaxCollectionLen: 2})
		Expect(r.ReadWithLen()).Error().To(MatchError(orc.ErrExceedCollectionLen))
	})

	It("Should read length-prefixed strings", func() {
		w := orc.NewWriter(0)
		w.String("hello")
		w.String("")
		w.String("world")
		r := orc.NewReader(bytesReader(w.Bytes()))
		Expect(r.String()).To(Equal("hello"))
		Expect(r.String()).To(Equal(""))
		Expect(r.String()).To(Equal("world"))
	})

	It("Should return error on truncated string", func() {
		buf := make([]byte, 7)
		binary.BigEndian.PutUint32(buf, 100)
		buf[4], buf[5], buf[6] = 'a', 'b', 'c'
		r := orc.NewReader(bytesReader(buf))
		Expect(r.String()).Error().To(MatchError(io.ErrUnexpectedEOF))
	})

	It("Should reject string exceeding Config.MaxStringLen in io.Reader mode", func() {
		buf := make([]byte, 4)
		binary.BigEndian.PutUint32(buf, 9)
		r := orc.NewReader(bytesReader(buf), orc.Config{MaxStringLen: 8})
		Expect(r.String()).Error().To(MatchError(orc.ErrExceedStringLen))
	})

	It("Should allow string within Config.MaxStringLen in io.Reader mode", func() {
		w := orc.NewWriter(0)
		w.String("hello")
		r := orc.NewReader(bytesReader(w.Bytes()), orc.Config{MaxStringLen: 8})
		Expect(r.String()).To(Equal("hello"))
	})

	It("Should read string bytes in io.Reader mode", func() {
		w := orc.NewWriter(0)
		w.String("hello")
		w.String("")
		r := orc.NewReader(bytesReader(w.Bytes()))
		Expect(r.StringBytes()).To(Equal([]byte("hello")))
		Expect(r.StringBytes()).To(BeEmpty())
	})

	It("Should reject string bytes over Config.MaxStringLen in io.Reader mode", func() {
		buf := make([]byte, 4)
		binary.BigEndian.PutUint32(buf, 9)
		r := orc.NewReader(bytesReader(buf), orc.Config{MaxStringLen: 8})
		Expect(r.StringBytes()).Error().To(MatchError(orc.ErrExceedStringLen))
	})

	It("Should read uint16 in io.Reader mode", func() {
		w := orc.NewWriter(0)
		w.Uint16(1000)
		w.Uint16(65535)
		r := orc.NewReader(bytesReader(w.Bytes()))
		Expect(r.Uint16()).To(Equal(uint16(1000)))
		Expect(r.Uint16()).To(Equal(uint16(65535)))
	})

	It("Should return error on truncated uint16 in io.Reader mode", func() {
		r := orc.NewReader(bytesReader([]byte{1}))
		Expect(r.Uint16()).Error().To(MatchError(io.ErrUnexpectedEOF))
	})

	It("Should read uint64 in io.Reader mode", func() {
		w := orc.NewWriter(0)
		w.Uint64(0x123456789ABCDEF0)
		r := orc.NewReader(bytesReader(w.Bytes()))
		Expect(r.Uint64()).To(Equal(uint64(0x123456789ABCDEF0)))
	})

	It("Should return error on truncated uint64 in io.Reader mode", func() {
		r := orc.NewReader(bytesReader([]byte{1, 2, 3}))
		Expect(r.Uint64()).Error().To(MatchError(io.ErrUnexpectedEOF))
	})

	Describe("CollectionLen", func() {
		It("Should read a valid collection length", func() {
			w := orc.NewWriter(0)
			w.Uint32(100)
			r := orc.NewReader(bytesReader(w.Bytes()))
			Expect(r.CollectionLen()).To(Equal(uint32(100)))
		})

		It("Should reject collection length exceeding Config.MaxCollectionLen", func() {
			w := orc.NewWriter(0)
			w.Uint32(6)
			r := orc.NewReader(bytesReader(w.Bytes()), orc.Config{MaxCollectionLen: 5})
			Expect(r.CollectionLen()).Error().To(MatchError(orc.ErrExceedCollectionLen))
		})

		It("Should read a valid collection length in direct mode", func() {
			w := orc.NewWriter(0)
			w.Uint32(50)
			w.Write(make([]byte, 50))
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			Expect(r.CollectionLen()).To(Equal(uint32(50)))
		})

		It("Should reject a length above the unread bytes in direct mode", func() {
			w := orc.NewWriter(0)
			w.Uint32(50)
			w.Write(make([]byte, 49))
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			Expect(r.CollectionLen()).Error().To(MatchError(io.ErrUnexpectedEOF))
		})

		It(
			"Should reject collection length exceeding Config.MaxCollectionLen in direct mode",
			func() {
				w := orc.NewWriter(0)
				w.Uint32(6)
				r := orc.NewReader(nil, orc.Config{MaxCollectionLen: 5})
				r.ResetBytes(w.Bytes())
				Expect(
					r.CollectionLen(),
				).Error().
					To(MatchError(orc.ErrExceedCollectionLen))
			},
		)

		It("Should take the default limit for a zero Config field", func() {
			w := orc.NewWriter(0)
			w.Uint32(6)
			r := orc.NewReader(bytesReader(w.Bytes()), orc.Config{MaxStringLen: 1})
			Expect(r.CollectionLen()).To(Equal(uint32(6)))
		})

		It("Should let a later Config override an earlier one", func() {
			w := orc.NewWriter(0)
			w.Uint32(6)
			r := orc.NewReader(
				bytesReader(w.Bytes()),
				orc.Config{MaxCollectionLen: 10},
				orc.Config{MaxCollectionLen: 5},
				orc.Config{},
			)
			Expect(r.CollectionLen()).Error().To(MatchError(orc.ErrExceedCollectionLen))
		})

		It("Should return error on truncated data", func() {
			r := orc.NewReader(bytesReader([]byte{0, 0}))
			Expect(r.CollectionLen()).Error().To(MatchError(io.ErrUnexpectedEOF))
		})
	})

	Describe("Depth tracking", func() {
		It("Should track and limit recursion depth", func() {
			r := orc.NewReader(bytesReader(nil))
			Expect(r.PushDepth(3)).To(Succeed())
			Expect(r.PushDepth(3)).To(Succeed())
			Expect(r.PushDepth(3)).To(Succeed())
			Expect(r.PushDepth(3)).To(MatchError(orc.ErrRecursionDepth))
			r.PopDepth()
			Expect(r.PushDepth(3)).To(Succeed())
		})

		It("Should reset depth on ResetBytes", func() {
			r := orc.NewReader(bytesReader(nil))
			Expect(r.PushDepth(2)).To(Succeed())
			Expect(r.PushDepth(2)).To(Succeed())
			r.ResetBytes(nil)
			Expect(r.PushDepth(2)).To(Succeed())
			Expect(r.PushDepth(2)).To(Succeed())
			Expect(r.PushDepth(2)).To(MatchError(orc.ErrRecursionDepth))
		})
	})

	Describe("Round-trip with Writer", func() {
		It("Should correctly round-trip complex data", func() {
			w := orc.NewWriter(0)
			w.Uint8(255)
			w.Uint32(0xDEADBEEF)
			w.Uint64(0x123456789ABCDEF0)
			w.String("hello")
			w.Bool(true)
			w.Float32(1.5)
			w.Float64(2.5)
			w.Int32(-42)

			r := orc.NewReader(bytesReader(w.Bytes()))
			Expect(r.Uint8()).To(Equal(uint8(255)))
			Expect(r.Uint32()).To(Equal(uint32(0xDEADBEEF)))
			Expect(r.Uint64()).To(Equal(uint64(0x123456789ABCDEF0)))
			Expect(r.String()).To(Equal("hello"))
			Expect(r.Bool()).To(BeTrue())
			Expect(r.Float32()).To(Equal(float32(1.5)))
			Expect(r.Float64()).To(Equal(float64(2.5)))
			Expect(r.Int32()).To(Equal(int32(-42)))
		})
	})

	Describe("ResetBytes (direct byte-slice mode)", func() {
		It("Should correctly read primitive values", func() {
			w := orc.NewWriter(0)
			w.Uint8(1)
			w.Uint32(256)
			w.Uint64(1024)
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			Expect(r.Uint8()).To(Equal(uint8(1)))
			Expect(r.Uint32()).To(Equal(uint32(256)))
			Expect(r.Uint64()).To(Equal(uint64(1024)))
		})

		It("Should return EOF when no data remains", func() {
			r := orc.NewReader(nil)
			r.ResetBytes([]byte{1})
			Expect(r.Uint8()).To(Equal(uint8(1)))
			Expect(r.Uint8()).Error().To(MatchError(io.EOF))
		})

		It("Should return ErrUnexpectedEOF on truncated data", func() {
			r := orc.NewReader(nil)
			r.ResetBytes([]byte{1, 2})
			Expect(r.Uint32()).Error().To(MatchError(io.ErrUnexpectedEOF))
		})

		It("Should return EOF on truncated uint16 when at end of data", func() {
			r := orc.NewReader(nil)
			r.ResetBytes([]byte{})
			Expect(r.Uint16()).Error().To(MatchError(io.EOF))
		})

		It(
			"Should return ErrUnexpectedEOF on truncated uint16 with partial data",
			func() {
				r := orc.NewReader(nil)
				r.ResetBytes([]byte{1})
				Expect(r.Uint16()).Error().To(MatchError(io.ErrUnexpectedEOF))
			},
		)

		It("Should return EOF on truncated uint64 when at end of data", func() {
			r := orc.NewReader(nil)
			r.ResetBytes([]byte{})
			Expect(r.Uint64()).Error().To(MatchError(io.EOF))
		})

		It(
			"Should return ErrUnexpectedEOF on truncated uint64 with partial data",
			func() {
				r := orc.NewReader(nil)
				r.ResetBytes([]byte{1, 2, 3})
				Expect(r.Uint64()).Error().To(MatchError(io.ErrUnexpectedEOF))
			},
		)

		It("Should return EOF on Read with no data remaining", func() {
			r := orc.NewReader(nil)
			r.ResetBytes([]byte{})
			buf := make([]byte, 4)
			n, err := r.Read(buf)
			Expect(n).To(Equal(0))
			Expect(err).To(MatchError(io.EOF))
		})

		It("Should read length-prefixed bytes in direct mode", func() {
			w := orc.NewWriter(0)
			w.WriteWithLen([]byte{1, 2, 3})
			w.WriteWithLen([]byte{})
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			Expect(r.ReadWithLen()).To(Equal([]byte{1, 2, 3}))
			Expect(r.ReadWithLen()).To(Equal([]byte{}))
		})

		It("Should read length-prefixed strings", func() {
			w := orc.NewWriter(0)
			w.String("hello")
			w.String("")
			w.String("world")
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			Expect(r.String()).To(Equal("hello"))
			Expect(r.String()).To(Equal(""))
			Expect(r.String()).To(Equal("world"))
		})

		It("Should return error on truncated string", func() {
			buf := make([]byte, 7)
			binary.BigEndian.PutUint32(buf, 100)
			buf[4], buf[5], buf[6] = 'a', 'b', 'c'
			r := orc.NewReader(nil)
			r.ResetBytes(buf)
			Expect(r.String()).Error().To(MatchError(io.ErrUnexpectedEOF))
		})

		It("Should read signed integers and floats", func() {
			w := orc.NewWriter(0)
			w.Int8(-1)
			w.Int16(-256)
			w.Int32(-65536)
			w.Int64(-1)
			w.Float32(1.5)
			w.Float64(2.5)
			w.Bool(true)
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			Expect(r.Int8()).To(Equal(int8(-1)))
			Expect(r.Int16()).To(Equal(int16(-256)))
			Expect(r.Int32()).To(Equal(int32(-65536)))
			Expect(r.Int64()).To(Equal(int64(-1)))
			Expect(r.Float32()).To(Equal(float32(1.5)))
			Expect(r.Float64()).To(Equal(float64(2.5)))
			Expect(r.Bool()).To(BeTrue())
		})

		It("Should read arbitrary bytes", func() {
			data := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
			r := orc.NewReader(nil)
			r.ResetBytes(data)
			buf := make([]byte, 4)
			Expect(r.Read(buf)).To(Equal(4))
			Expect(buf).To(Equal([]byte{1, 2, 3, 4}))
			Expect(r.Read(buf)).To(Equal(4))
			Expect(buf).To(Equal([]byte{5, 6, 7, 8}))
		})

		It("Should read string bytes without copying them", func() {
			w := orc.NewWriter(0)
			w.String("hello")
			data := w.Bytes()
			r := orc.NewReader(nil)
			r.ResetBytes(data)
			b := MustSucceed(r.StringBytes())
			Expect(b).To(Equal([]byte("hello")))
			Expect(&b[0]).To(BeIdenticalTo(&data[4]))
			var err error
			Expect(testing.AllocsPerRun(100, func() {
				r.ResetBytes(data)
				_, err = r.StringBytes()
			})).To(BeZero())
			Expect(err).ToNot(HaveOccurred())
		})

		It("Should copy strings out of the decoded data", func() {
			w := orc.NewWriter(0)
			w.String("hello")
			w.String("")
			w.String("world")
			data := w.Bytes()
			r := orc.NewReader(nil)
			r.ResetBytes(data)
			hello := MustSucceed(r.String())
			Expect(r.String()).To(BeEmpty())
			world := MustSucceed(r.String())
			clear(data)
			Expect(hello).To(Equal("hello"))
			Expect(world).To(Equal("world"))
		})

		It("Should keep strings valid after the reader decodes new data", func() {
			w := orc.NewWriter(0)
			w.String("hello")
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			hello := MustSucceed(r.String())
			next := orc.NewWriter(0)
			next.String("other")
			r.ResetBytes(next.Bytes())
			Expect(r.String()).To(Equal("other"))
			Expect(hello).To(Equal("hello"))
		})

		It("Should read strings that do not fit in one buffer", func() {
			values := []string{
				strings.Repeat("a", 5000),
				strings.Repeat("b", 5000),
				strings.Repeat("c", 10000),
			}
			w := orc.NewWriter(0)
			for _, v := range values {
				w.String(v)
			}
			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			read := make([]string, len(values))
			for i := range values {
				read[i] = MustSucceed(r.String())
			}
			Expect(read).To(Equal(values))
		})

		It("Should make one allocation for the strings of a small decode", func() {
			w := orc.NewWriter(0)
			w.String("key")
			w.String("name")
			w.String("port")
			data := w.Bytes()
			r := orc.NewReader(nil)
			var err error
			Expect(testing.AllocsPerRun(100, func() {
				r.ResetBytes(data)
				for range 3 {
					if _, err = r.String(); err != nil {
						return
					}
				}
			})).To(Equal(1.0))
			Expect(err).ToNot(HaveOccurred())
		})

		It("Should return ErrUnexpectedEOF on truncated string bytes", func() {
			buf := make([]byte, 7)
			binary.BigEndian.PutUint32(buf, 100)
			r := orc.NewReader(nil)
			r.ResetBytes(buf)
			Expect(r.StringBytes()).Error().To(MatchError(io.ErrUnexpectedEOF))
		})

		It("Should return ErrUnexpectedEOF on partial Read", func() {
			r := orc.NewReader(nil)
			r.ResetBytes([]byte{1, 2})
			buf := make([]byte, 4)
			n, err := r.Read(buf)
			Expect(n).To(Equal(2))
			Expect(err).To(MatchError(io.ErrUnexpectedEOF))
		})

		It("Should round-trip complex data", func() {
			w := orc.NewWriter(0)
			w.Uint8(255)
			w.Uint32(0xDEADBEEF)
			w.Uint64(0x123456789ABCDEF0)
			w.String("hello")
			w.Bool(true)
			w.Float32(1.5)
			w.Float64(2.5)
			w.Int32(-42)

			r := orc.NewReader(nil)
			r.ResetBytes(w.Bytes())
			Expect(r.Uint8()).To(Equal(uint8(255)))
			Expect(r.Uint32()).To(Equal(uint32(0xDEADBEEF)))
			Expect(r.Uint64()).To(Equal(uint64(0x123456789ABCDEF0)))
			Expect(r.String()).To(Equal("hello"))
			Expect(r.Bool()).To(BeTrue())
			Expect(r.Float32()).To(Equal(float32(1.5)))
			Expect(r.Float64()).To(Equal(float64(2.5)))
			Expect(r.Int32()).To(Equal(int32(-42)))
		})

		Describe("ResetBytes after Reset", func() {
			It("Should switch modes correctly", func() {
				w := orc.NewWriter(0)
				w.Uint32(42)
				w.String("test")

				r := orc.NewReader(bytesReader(w.Bytes()))
				Expect(r.Uint32()).To(Equal(uint32(42)))
				Expect(r.String()).To(Equal("test"))

				r.ResetBytes(w.Bytes())
				Expect(r.Uint32()).To(Equal(uint32(42)))
				Expect(r.String()).To(Equal("test"))
			})
		})

		Describe("Depth tracking", func() {
			It("Should reset depth on ResetBytes", func() {
				r := orc.NewReader(nil)
				Expect(r.PushDepth(2)).To(Succeed())
				Expect(r.PushDepth(2)).To(Succeed())
				r.ResetBytes(nil)
				Expect(r.PushDepth(2)).To(Succeed())
				Expect(r.PushDepth(2)).To(Succeed())
				Expect(r.PushDepth(2)).To(MatchError(orc.ErrRecursionDepth))
			})
		})
	})
})

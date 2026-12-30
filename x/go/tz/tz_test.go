// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words Inuvik

package tz_test

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/tz"
)

// winter is before daylight time starts, and summer is in it.
var (
	winter = time.Date(2026, time.March, 7, 15, 4, 5, 0, time.UTC)
	summer = time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC)
)

// nextWinter and nextSummer are after some zones ended their clock changes in 2026.
var (
	nextWinter = time.Date(2026, time.December, 23, 12, 0, 0, 0, time.UTC)
	nextSummer = time.Date(2027, time.July, 15, 12, 0, 0, 0, time.UTC)
)

func zoneAt(loc *time.Location, t time.Time) (string, int) { return t.In(loc).Zone() }

// ruleZone returns the TZif data gen.go builds for testdata/rules.tsv.
func ruleZone(rule string) []byte {
	GinkgoHelper()
	var b bytes.Buffer
	header := func(types, chars uint32) {
		GinkgoHelper()
		b.WriteString("TZif2")
		b.Write(make([]byte, 15))
		for _, n := range []uint32{0, 0, 0, 0, types, chars} {
			Expect(binary.Write(&b, binary.BigEndian, n)).To(Succeed())
		}
	}
	header(0, 0)
	header(1, 4)
	Expect(binary.Write(&b, binary.BigEndian, int32(3600))).To(Succeed())
	b.Write([]byte{0, 0})
	b.WriteString("FAL\x00")
	b.WriteString("\n" + rule + "\n")
	return b.Bytes()
}

// eachVector calls check with the fields of every data line in the named testdata file.
func eachVector(name string, check func(fields []string)) int {
	GinkgoHelper()
	f := MustSucceed(os.DirFS("testdata").Open(name))
	DeferCleanup(f.Close)
	scanner := bufio.NewScanner(f)
	count := 0
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		Expect(fields).To(HaveLen(4), line)
		check(fields)
		count++
	}
	Expect(scanner.Err()).To(Succeed())
	return count
}

var _ = Describe("Database", func() {
	var db *tz.Database
	BeforeEach(func() { db = tz.Open() })

	Describe("Load", func() {
		It("Should load a zone by its exact name", func() {
			loc := MustSucceed(db.Load("America/Denver"))
			Expect(loc.String()).To(Equal("America/Denver"))
			name, offset := zoneAt(loc, winter)
			Expect(name).To(Equal("MST"))
			Expect(offset).To(Equal(-7 * 3600))
			name, offset = zoneAt(loc, summer)
			Expect(name).To(Equal("MDT"))
			Expect(offset).To(Equal(-6 * 3600))
		})

		DescribeTable("Should match a name without regard to case",
			func(name string) {
				Expect(MustSucceed(db.Load(name)).String()).To(Equal("America/Denver"))
			},
			Entry("lower case", "america/denver"),
			Entry("upper case", "AMERICA/DENVER"),
			Entry("mixed case", "aMeRiCa/DeNvEr"),
		)

		It("Should load a short alias with the same rules as its zone", func() {
			alias := MustSucceed(db.Load("us/mountain"))
			Expect(alias.String()).To(Equal("US/Mountain"))
			denver := MustSucceed(db.Load("America/Denver"))
			for _, t := range []time.Time{winter, summer} {
				aliasName, aliasOffset := zoneAt(alias, t)
				denverName, denverOffset := zoneAt(denver, t)
				Expect(aliasName).To(Equal(denverName))
				Expect(aliasOffset).To(Equal(denverOffset))
			}
		})

		It("Should load a fixed zone that has no daylight time", func() {
			loc := MustSucceed(db.Load("EST"))
			name, offset := zoneAt(loc, summer)
			Expect(name).To(Equal("EST"))
			Expect(offset).To(Equal(-5 * 3600))
		})

		DescribeTable(
			"Should keep a zone that ended its clock changes in 2026",
			func(name string, t time.Time, abbreviation string, offset int) {
				gotAbbreviation, gotOffset := zoneAt(MustSucceed(db.Load(name)), t)
				Expect(gotAbbreviation).To(Equal(abbreviation))
				Expect(gotOffset).To(Equal(offset))
			},
			Entry("Cuba in winter", "America/Havana", nextWinter, "CDT", -4*3600),
			Entry("Cuba in summer", "America/Havana", nextSummer, "CDT", -4*3600),
			Entry("Manitoba in winter", "America/Winnipeg", nextWinter, "EST", -5*3600),
			Entry("Manitoba in summer", "America/Winnipeg", nextSummer, "EST", -5*3600),
			Entry(
				"the Manitoba alias in winter",
				"Canada/Central",
				nextWinter,
				"EST",
				-5*3600,
			),
			Entry(
				"the Manitoba alias in summer",
				"Canada/Central",
				nextSummer,
				"EST",
				-5*3600,
			),
			Entry(
				"the Northwest Territories in winter",
				"America/Inuvik",
				nextWinter,
				"CST",
				-6*3600,
			),
			Entry(
				"the Northwest Territories in summer",
				"America/Inuvik",
				nextSummer,
				"CST",
				-6*3600,
			),
		)

		It("Should return the same location for a name loaded twice", func() {
			Expect(db.Load("Europe/Berlin")).
				To(BeIdenticalTo(MustSucceed(db.Load("europe/berlin"))))
		})

		DescribeTable("Should reject a name that is not a zone",
			func(name string) {
				Expect(db.Load(name)).Error().To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring(strconv.Quote(name))),
				))
			},
			Entry("an unknown zone", "America/Nowhere"),
			Entry("an empty name", ""),
			Entry("an abbreviation the database does not define", "PST"),
		)
	})

	Describe("Open", func() {
		It("Should let two databases load zones at the same time", func() {
			other := tz.Open()
			done := make(chan *time.Location)
			go func() {
				defer GinkgoRecover()
				done <- MustSucceed(other.Load("Asia/Tokyo"))
			}()
			berlin := MustSucceed(db.Load("Europe/Berlin"))
			var tokyo *time.Location
			Eventually(done).Should(Receive(&tokyo))
			Expect(berlin.String()).To(Equal("Europe/Berlin"))
			Expect(tokyo.String()).To(Equal("Asia/Tokyo"))
		})

		It("Should keep the loaded locations of each database apart", func() {
			other := tz.Open()
			Expect(db.Load("UTC")).
				ToNot(BeIdenticalTo(MustSucceed(other.Load("UTC"))))
		})
	})

	Describe("Names", func() {
		It("Should list every zone in sorted order", func() {
			names := db.Names()
			vectorZones := set.New[string]()
			eachVector("vectors.tsv", func(fields []string) {
				vectorZones.Add(fields[0])
			})
			Expect(names).To(HaveLen(len(vectorZones)))
			Expect(slices.IsSorted(names)).To(BeTrue())
			Expect(names).To(ContainElements(
				"America/Denver",
				"America/Edmonton",
				"US/Mountain",
				"Canada/Mountain",
				"EST",
				"UTC",
			))
		})

		It("Should load every listed zone", func() {
			for _, name := range db.Names() {
				Expect(db.Load(name)).Error().ToNot(HaveOccurred(), name)
			}
		})
	})

	It("Should agree with the zone vectors the C++ reader checks", func() {
		count := eachVector("vectors.tsv", func(fields []string) {
			sec := MustSucceed(strconv.ParseInt(fields[1], 10, 64))
			name, offset := zoneAt(MustSucceed(db.Load(fields[0])), time.Unix(sec, 0))
			Expect([]string{strconv.Itoa(offset), name}).
				To(Equal(fields[2:]), "%v, run go generate in x/go/tz", fields)
		})
		Expect(count).To(BeNumerically(">", 15_000))
	})

	It("Should agree with the rule string vectors the C++ reader checks", func() {
		count := eachVector("rules.tsv", func(fields []string) {
			loc := MustSucceed(time.LoadLocationFromTZData("rule", ruleZone(fields[0])))
			sec := MustSucceed(strconv.ParseInt(fields[1], 10, 64))
			name, offset := zoneAt(loc, time.Unix(sec, 0))
			Expect([]string{strconv.Itoa(offset), name}).
				To(Equal(fields[2:]), "%v, run go generate in x/go/tz", fields)
		})
		Expect(count).To(BeNumerically(">", 1_500))
	})
})

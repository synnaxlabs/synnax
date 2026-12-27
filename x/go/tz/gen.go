// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:words backzone packratdata packratlist

//go:build ignore

// gen writes the zone database in zoneinfo.zip as text for x/cpp/tz, and writes the
// test vectors that both zone readers must match.
//
// To move to a newer IANA release, change release and releaseSHA256 below and run
// go run gen.go -update. It downloads the release, checks its hash, and rebuilds
// zoneinfo.zip. It needs make, awk, a C compiler, and a tar that reads lzip files.
// Without -update, gen uses no network.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/synnaxlabs/x/errors"
)

const (
	// release is the IANA release that zoneinfo.zip holds.
	// .github/scripts/check_zone_data.py compares it to the newest one.
	release = "2026f"
	// releaseSHA256 is the hash of the complete tarball of the release.
	releaseSHA256 = "357829e3a16a78224d23f1ae2327704c1da1fd35f6769a7aac0682755fb9027a"
	database      = "zoneinfo.zip"
)

// focusZones get a vector on each side of every change from 1900 to 2100. They cover
// each kind of rule.
var focusZones = []string{
	"Africa/Casablanca",
	"America/Denver",
	"America/Edmonton",
	"America/Havana",
	"America/Nuuk",
	"America/Phoenix",
	"America/Santiago",
	"America/Scoresbysund",
	"America/St_Johns",
	"America/Toronto",
	"America/Winnipeg",
	"Antarctica/Troll",
	"Asia/Gaza",
	"Asia/Jerusalem",
	"Asia/Kathmandu",
	"Asia/Kolkata",
	"Asia/Tehran",
	"Australia/Eucla",
	"Australia/Lord_Howe",
	"Australia/Sydney",
	"EST",
	"Etc/GMT+5",
	"Etc/GMT-14",
	"Europe/Berlin",
	"Europe/Dublin",
	"Europe/London",
	"Europe/Moscow",
	"Pacific/Apia",
	"Pacific/Chatham",
	"Pacific/Kiritimati",
	"US/Mountain",
	"UTC",
}

func main() {
	update := flag.Bool("update", false, "download the release and rebuild "+database)
	flag.Parse()
	if *update {
		if err := updateDatabase(); err != nil {
			log.Fatal(err)
		}
	}
	data, err := os.ReadFile(database)
	if err != nil {
		log.Fatal(err)
	}
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		log.Fatal(err)
	}
	if r.Comment != release {
		log.Fatalf(
			"%s holds release %q, not %q: run go run gen.go -update",
			database,
			r.Comment,
			release,
		)
	}
	files := slices.Clone(r.File)
	slices.SortFunc(
		files,
		func(a, b *zip.File) int { return strings.Compare(a.Name, b.Name) },
	)
	for _, name := range focusZones {
		if !slices.ContainsFunc(
			files,
			func(f *zip.File) bool { return f.Name == name },
		) {
			log.Fatalf("focus zone %q is not in the zone database", name)
		}
	}
	write(filepath.Join("..", "..", "cpp", "tz", "zoneinfo.inc"), cppData(files))
	write(filepath.Join("testdata", "vectors.tsv"), zoneVectors(files))
	write(filepath.Join("testdata", "rules.tsv"), ruleVectors())
}

func write(path, content string) {
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		log.Fatal(err)
	}
}

// updateDatabase builds the pinned release with its own compiler and writes the zones
// to zoneinfo.zip.
func updateDatabase() (err error) {
	dir, err := os.MkdirTemp("", "tzdb")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	archive := filepath.Join(dir, "tzdb.tar.lz")
	if err := download(archive); err != nil {
		return err
	}
	if err := run("tar", "-xf", archive, "-C", dir); err != nil {
		return err
	}
	zones := filepath.Join(dir, "zoneinfo")
	// These are the options of lib/time/update.bash in Go. The backzone data keeps the
	// history before 1970 of zones that are now links.
	if err := run(
		"make",
		"-C", filepath.Join(dir, "tzdb-"+release),
		"AWK=awk",
		"TZDIR="+zones,
		"PACKRATDATA=backzone",
		"PACKRATLIST=zone.tab",
		"posix_only",
	); err != nil {
		return err
	}
	return pack(zones)
}

// download writes the tarball of the pinned release to path, or fails when its hash is
// not the pinned one.
func download(path string) (err error) {
	url := fmt.Sprintf(
		"https://data.iana.org/time-zones/releases/tzdb-%s.tar.lz",
		release,
	)
	client := http.Client{Timeout: 2 * time.Minute}
	res, err := client.Get(url)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	if res.StatusCode != http.StatusOK {
		return errors.Newf("get %s: %s", url, res.Status)
	}
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != releaseSHA256 {
		return errors.Newf("%s has the hash %s, not %s", url, got, releaseSHA256)
	}
	return os.WriteFile(path, data, 0o600)
}

func run(name string, args ...string) error {
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		return errors.Wrapf(err, "%s: %s", name, out)
	}
	return nil
}

// pack writes the zone files under dir to zoneinfo.zip. The output depends only on
// their names and content.
func pack(dir string) error {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	if err := w.SetComment(release); err != nil {
		return err
	}
	// WalkDir visits the files in a fixed order.
	if err := filepath.WalkDir(
		dir,
		func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			name, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			f, err := w.CreateHeader(
				&zip.FileHeader{Name: filepath.ToSlash(name), Method: zip.Store},
			)
			if err != nil {
				return err
			}
			_, err = f.Write(data)
			return err
		},
	); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return os.WriteFile(database, b.Bytes(), 0o644)
}

// cppData returns the zone database as C++ arrays for x/cpp/tz.
func cppData(files []*zip.File) string {
	var data, entries strings.Builder
	offset := 0
	line := 0
	for _, f := range files {
		content := read(f)
		fmt.Fprintf(&entries, "    {\"%s\", %d, %d},\n", f.Name, offset, len(content))
		offset += len(content)
		for _, c := range content {
			n := fmt.Sprintf("%d,", c)
			if line+len(n) > 84 {
				data.WriteString("\n")
				line = 0
			}
			if line == 0 {
				data.WriteString("    ")
				line = 4
			}
			data.WriteString(n)
			line += len(n)
		}
	}
	var b strings.Builder
	b.WriteString("// Code generated by x/go/tz/gen.go. DO NOT EDIT.\n\n")
	b.WriteString("constexpr unsigned char DATA[] = {\n")
	b.WriteString(data.String())
	b.WriteString("\n};\n\nconstexpr Entry ENTRIES[] = {\n")
	b.WriteString(entries.String())
	b.WriteString("};\n")
	return b.String()
}

// zoneVectors returns Go's offset and abbreviation for every zone at the sample,
// random, and transition instants.
func zoneVectors(files []*zip.File) string {
	var b strings.Builder
	b.WriteString("# Generated by gen.go. DO NOT EDIT.\n")
	b.WriteString("# zone\tunix seconds\toffset seconds\tabbreviation\n")
	// A fixed seed keeps go generate output stable.
	random := rand.New(rand.NewPCG(5006, 0))
	for _, f := range files {
		loc, err := time.LoadLocationFromTZData(f.Name, read(f))
		if err != nil {
			log.Fatal(err)
		}
		secs := append(sampleSeconds(), randomSeconds(random)...)
		if slices.Contains(focusZones, f.Name) {
			secs = append(secs, transitionSeconds(loc)...)
		}
		slices.Sort(secs)
		for _, sec := range slices.Compact(secs) {
			name, offset := time.Unix(sec, 0).In(loc).Zone()
			fmt.Fprintf(&b, "%s\t%d\t%d\t%s\n", f.Name, sec, offset, name)
		}
	}
	return b.String()
}

// randomSeconds returns 10 instants across the timestamp range and 10 from 1900 to
// 2100.
func randomSeconds(random *rand.Rand) []int64 {
	const first, last = -9_223_372_037, 9_223_372_036
	start := time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC).Unix()
	stop := time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC).Unix()
	secs := make([]int64, 0, 20)
	for range 10 {
		secs = append(secs, first+random.Int64N(last-first+1))
		secs = append(secs, start+random.Int64N(stop-start))
	}
	return secs
}

func read(f *zip.File) []byte {
	rc, err := f.Open()
	if err != nil {
		log.Fatal(err)
	}
	data, err := io.ReadAll(rc)
	if err != nil {
		log.Fatal(err)
	}
	if err := rc.Close(); err != nil {
		log.Fatal(err)
	}
	return data
}

// rules are rule strings for synthetic zones, one per form, plus malformed ones.
var rules = []string{
	"EST5",
	"<+03>-3",
	"<-0330>3:30",
	"<+0545>-5:45:30",
	"MST7MDT,M3.2.0,M11.1.0",
	"CET-1CEST,M3.5.0,M10.5.0/3",
	"AEST-10AEDT,M10.1.0,M4.1.0/3",
	"IST-1GMT0,M10.5.0,M3.5.0/1",
	"<-02>2<-01>,M3.5.0/-1,M10.5.0/0",
	"<+00>0<+02>-2,M3.5.0/1,M10.5.0/3",
	"<+1030>-10:30<+11>-11,M10.1.0,M4.1.0",
	"XXX3YYY,J60/2,J300/2",
	"XXX3YYY,59/2,299/2",
	"XXX3YYY,0/0,365/23:59:59",
	"XXX3YYY,M3.2.0/26,M11.1.0/-25",
	"XXX3YYY,M2.5.6/167,M12.5.0/-167",
	"XXX3YYY",
	"XXX3YYY2",
	"XXX3YYY;M3.2.0,M11.1.0",
	"XX3",
	"XXX3YYY,M3.2.0",
	"XXX3YYY,M13.1.0,M11.1.0",
	"<XXX3",
	"",
}

// ruleVectors returns Go's answers for each synthetic rule zone around every change in
// 1960, 2023 to 2025, and 2261.
func ruleVectors() string {
	var b strings.Builder
	b.WriteString("# Generated by gen.go. DO NOT EDIT.\n")
	b.WriteString("# rule\tunix seconds\toffset seconds\tabbreviation\n")
	for _, rule := range rules {
		loc, err := time.LoadLocationFromTZData("rule", RuleZone(rule))
		if err != nil {
			log.Fatal(err)
		}
		var secs []int64
		for _, year := range []int{1960, 2023, 2024, 2025, 2261} {
			for month := time.January; month <= time.December; month++ {
				secs = append(
					secs,
					time.Date(year, month, 1, 12, 0, 0, 0, time.UTC).Unix(),
				)
			}
			start := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
			secs = append(
				secs,
				transitionsBetween(loc, start, start.AddDate(1, 0, 0))...,
			)
		}
		slices.Sort(secs)
		for _, sec := range slices.Compact(secs) {
			name, offset := time.Unix(sec, 0).In(loc).Zone()
			fmt.Fprintf(&b, "%s\t%d\t%d\t%s\n", rule, sec, offset, name)
		}
	}
	return b.String()
}

// RuleZone returns TZif data for a zone with no transitions and rule as its rule
// string.
func RuleZone(rule string) []byte {
	var b []byte
	header := func(types, chars uint32) {
		b = append(b, "TZif2"...)
		b = append(b, make([]byte, 15)...)
		for _, n := range []uint32{0, 0, 0, 0, types, chars} {
			b = binary.BigEndian.AppendUint32(b, n)
		}
	}
	header(0, 0)
	header(1, 4)
	b = binary.BigEndian.AppendUint32(b, 3600)
	b = append(b, 0, 0)
	b = append(b, "FAL\x00"...)
	return append(b, "\n"+rule+"\n"...)
}

// sampleSeconds are the instants every zone is checked at.
func sampleSeconds() []int64 {
	day := func(year int, month time.Month) int64 {
		return time.Date(year, month, 15, 12, 0, 0, 0, time.UTC).Unix()
	}
	return []int64{
		-9_223_372_037,
		9_223_372_036,
		0,
		day(1900, time.July),
		day(2026, time.January),
		day(2026, time.July),
		day(2100, time.January),
		day(2100, time.July),
		day(2200, time.July),
	}
}

// transitionSeconds returns the second before and the second of each zone change
// from 1900 to 2100.
func transitionSeconds(loc *time.Location) []int64 {
	return transitionsBetween(
		loc,
		time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC),
	)
}

// transitionsBetween returns the second before and the second of each zone change
// from start until stop.
func transitionsBetween(loc *time.Location, start, stop time.Time) []int64 {
	var secs []int64
	t := start.In(loc)
	for t.Before(stop) {
		_, end := t.ZoneBounds()
		if end.IsZero() {
			break
		}
		// Go ends a daylight rule year at day 365, short of a leap year's end.
		if !end.After(t) {
			t = t.Add(24 * time.Hour)
			continue
		}
		before, _ := end.Add(-time.Second).Zone()
		after, _ := end.Zone()
		_, beforeOffset := end.Add(-time.Second).Zone()
		_, afterOffset := end.Zone()
		if before != after || beforeOffset != afterOffset {
			secs = append(secs, end.Unix()-1, end.Unix())
		}
		t = end
	}
	return secs
}

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pack_test

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/pack"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var limits = pack.Limits{Pack: telem.Megabyte, Object: telem.Megabyte}

const channels = "projects/fridge/channels/stage/channels.json"

// content returns files that Git stores as deltas of each other.
func content(last string) map[string]string {
	lines := strings.Repeat(`{"name": "stage_temp", "data_type": "float32"}`+"\n", 200)
	return map[string]string{
		channels:                    lines + last,
		"channels/site/power.json":  lines + last + "power",
		"channels/site/cooler.json": lines + last + "cooler",
	}
}

var _ = Describe("Pack", func() {
	var (
		repository testutil.Repository
		folder     string
	)
	BeforeEach(func() {
		repository = testutil.NewRepository()
		folder = GinkgoT().TempDir()
		// os.CreateTemp reads these on Unix and on Windows.
		GinkgoT().Setenv("TMPDIR", folder)
		GinkgoT().Setenv("TMP", folder)
	})
	open := func(revisions ...string) *pack.Pack {
		GinkgoHelper()
		return MustOpen(pack.Open(repository.Pack(revisions...), limits))
	}
	hashes := func(p *pack.Pack) (found []string) {
		GinkgoHelper()
		for o, err := range p.Objects() {
			Expect(err).ToNot(HaveOccurred())
			found = append(found, o.Hash().String())
		}
		return found
	}

	Describe("Objects", func() {
		It("Should give each object that Git put in the pack", func() {
			repository.Commit(content("1"))
			head := repository.Commit(content("2"))
			Expect(hashes(open(head))).To(ConsistOf(repository.Objects(head)))
		})

		It("Should give the content of a file", func() {
			head := repository.Commit(content("1"))
			hash := repository.Git(nil, "rev-parse", head+":"+channels)
			for o, err := range open(head).Objects() {
				Expect(err).ToNot(HaveOccurred())
				if o.Hash().String() != hash {
					continue
				}
				Expect(o.Type()).To(Equal(plumbing.BlobObject))
				Expect(o.Size()).To(Equal(int64(len(content("1")[channels]))))
				return
			}
			Fail("the pack lacks the file")
		})

		It("Should give none for a pack with no objects", func() {
			head := repository.Commit(content("1"))
			Expect(hashes(open(head, "^"+head))).To(BeEmpty())
		})
	})

	Describe("External", func() {
		It("Should be empty for a whole history", func() {
			Expect(open(repository.Commit(content("1"))).External()).To(BeEmpty())
		})

		It("Should name what a newer pack builds on", func() {
			first := repository.Commit(content("1"))
			second := repository.Commit(map[string]string{channels: "{}"})
			external := MustSucceed(open(second, "^"+first).External())
			Expect(external.Slice()).To(ConsistOf(
				plumbing.NewHash(first),
				plumbing.NewHash(repository.Git(nil, "rev-parse", first+":channels")),
			))
		})

		It("Should leave out the commit of a submodule", func() {
			repository.Commit(content("1"))
			repository.Git(nil, "update-index", "--add",
				"--cacheinfo", "160000,"+strings.Repeat("1", 40)+",shared")
			tree := repository.Git(nil, "write-tree")
			head := repository.Git(nil, "commit-tree", "-m", "Add a submodule", tree)
			Expect(open(head).External()).To(BeEmpty())
		})
	})

	Describe("Open", func() {
		files := func() []string {
			GinkgoHelper()
			return MustSucceed(filepath.Glob(filepath.Join(folder, "*")))
		}

		It("Should keep its file until Close", func() {
			p := MustSucceed(pack.Open(
				repository.Pack(repository.Commit(content("1"))), limits,
			))
			Expect(files()).To(HaveLen(1))
			Expect(p.Close()).To(Succeed())
			Expect(files()).To(BeEmpty())
		})

		It("Should refuse a pack over the limit", func() {
			head := repository.Commit(content("1"))
			Expect(pack.Open(repository.Pack(head), pack.Limits{
				Pack: 100, Object: telem.Megabyte,
			})).Error().To(SatisfyAll(
				MatchError(pack.ErrTooLarge),
				MatchError(ContainSubstring("its download has more than the limit of")),
			))
			Expect(files()).To(BeEmpty())
		})

		It("Should name a file over the limit", func() {
			head := repository.Commit(map[string]string{
				"data/cooldown.csv": strings.Repeat("0", 2_000_000),
			})
			hash := repository.Git(nil, "rev-parse", head+":data/cooldown.csv")
			Expect(pack.Open(repository.Pack(head), limits)).Error().To(SatisfyAll(
				MatchError(pack.ErrTooLarge),
				MatchError(
					ContainSubstring(hash+" has 2.0 MB, more than the limit of 1.0 MB"),
				),
			))
			Expect(files()).To(BeEmpty())
		})

		DescribeTable("Should refuse a damaged pack",
			func(damage func([]byte) []byte, message string) {
				head := repository.Commit(content("1"))
				sent := MustSucceed(io.ReadAll(repository.Pack(head)))
				Expect(pack.Open(bytes.NewReader(damage(sent)), limits)).
					Error().To(MatchError(ContainSubstring(message)))
				Expect(files()).To(BeEmpty())
			},
			Entry("that is empty", func([]byte) []byte { return nil }, "empty"),
			Entry("that stops early",
				func(b []byte) []byte { return b[:len(b)/2] }, "EOF"),
			Entry(
				"of another format",
				func([]byte) []byte { return []byte("<html>Sign in</html>") },
				"malformed",
			),
		)
	})
})

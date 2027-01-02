// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package backup_test

import (
	"io"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/backup"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service", func() {
	var (
		b         openCore
		svc       *backup.Service
		one, two  uuid.UUID
		early     = time.Unix(1_700_000_000, 0)
		late      = early.Add(time.Hour)
		earlyFile = "1700000000_0.63.0-rc.1_Core A.tar"
		lateFile  = "1700003600_0.63.0_Core_A.tar"
	)
	BeforeEach(func(ctx SpecContext) {
		b = open(ctx, "Core B")
		svc = b.LinkBackup
		one, two = uuid.New(), uuid.New()
		b.writeFile(one, lateFile, []byte("late"))
		b.writeFile(one, earlyFile, []byte("early"))
	})

	Describe("List", func() {
		It("Should return the backups of each Core, the oldest first", func() {
			b.writeFile(two, earlyFile, nil)
			ofOne := []backup.Backup{
				{Key: at(one, early), Name: "Core A", Version: "0.63.0-rc.1", Size: 5},
				{Key: at(one, late), Name: "Core_A", Version: "0.63.0", Size: 4},
			}
			ofTwo := backup.Backup{
				Key: at(two, early), Name: "Core A", Version: "0.63.0-rc.1",
			}
			Expect(svc.List()).To(Or(
				HaveExactElements(ofOne[0], ofOne[1], ofTwo),
				HaveExactElements(ofTwo, ofOne[0], ofOne[1]),
			))
		})

		It("Should list and delete a backup of a link named with only dots", func() {
			// A file name cannot end in a dot, so nothing is left of the name.
			b.writeFile(two, "1700000000_0.63.0_.tar", nil)
			Expect(svc.List()).To(ContainElement(
				backup.Backup{Key: at(two, early), Version: "0.63.0"},
			))
			Expect(svc.Delete(at(two, early))).To(Succeed())
			Expect(b.files(two)).To(BeEmpty())
		})

		It("Should leave out every file that is no backup", func() {
			b.writeFile(two, "download.partial", nil)
			b.writeFile(two, "notes_from_me.tar", nil)
			b.writeFile(two, "1700000000_0.63.0_Core A.zip", nil)
			MustSucceed(MustSucceed(b.storage.Folder("linked-backups")).
				Sub("not a key/" + earlyFile))
			Expect(svc.List()).To(HaveLen(2))
		})
	})

	Describe("Open", func() {
		It("Should open the archive of a backup", func() {
			archive := DeferClose(MustSucceed(svc.Open(at(one, late))))
			Expect(io.ReadAll(archive)).To(BeEquivalentTo("late"))
		})

		DescribeTable("Should return ErrNotFound for",
			func(key func() backup.Key) {
				Expect(svc.Open(key())).Error().To(MatchError(query.ErrNotFound))
			},
			Entry("a Core with no backup", func() backup.Key { return at(two, late) }),
			Entry("another time", func() backup.Key {
				return at(one, late.Add(time.Second))
			}),
		)
	})

	Describe("Delete", func() {
		It("Should delete only the backups that it names", func() {
			Expect(svc.Delete(at(two, early), at(one, early))).To(Succeed())
			Expect(b.files(one)).To(HaveExactElements(lateFile))
			Expect(svc.Delete(at(one, early))).To(Succeed())
		})
	})
})

var _ = Describe("OpenService", func() {
	DescribeTable("Should refuse a config with no",
		func(unset func(*backup.ServiceConfig), msg string) {
			cfg := backup.ServiceConfig{
				DB:      &gorp.DB{},
				Storage: &storage.Layer{},
				Link:    &link.Service{},
				Core:    &core.Service{},
				Status:  &status.Service{},
			}
			unset(&cfg)
			Expect(backup.OpenService(cfg)).Error().To(MatchError(msg))
		},
		Entry("database", func(c *backup.ServiceConfig) { c.DB = nil },
			"db: must be non-nil"),
		Entry("storage", func(c *backup.ServiceConfig) { c.Storage = nil },
			"storage: must be non-nil"),
		Entry("link service", func(c *backup.ServiceConfig) { c.Link = nil },
			"link: must be non-nil"),
		Entry("core service", func(c *backup.ServiceConfig) { c.Core = nil },
			"core: must be non-nil"),
		Entry("status service", func(c *backup.ServiceConfig) { c.Status = nil },
			"status: must be non-nil"),
	)
})

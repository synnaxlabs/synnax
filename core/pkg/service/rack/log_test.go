// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Log", func() {
	var (
		db  *gorp.DB
		svc *rack.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = DeferClose(openStack(ctx, db, rack.ServiceConfig{})).rack
	})

	entry := func(time telem.TimeStamp, message string) installation.LogEntry {
		return installation.LogEntry{
			Time:    time,
			Level:   installation.LogLevelInfo,
			Message: message,
		}
	}

	It("Should return no entries for a rack that sent none", func() {
		Expect(svc.Log(5)).To(BeEmpty())
	})

	It("Should return the entries of each rack, oldest first", func() {
		svc.AppendLog(5, entry(1, "one"), entry(2, "two"))
		svc.AppendLog(6, entry(3, "other"))
		svc.AppendLog(5, entry(4, "three"))
		Expect(svc.Log(5)).To(Equal([]installation.LogEntry{
			entry(1, "one"),
			entry(2, "two"),
			entry(4, "three"),
		}))
		Expect(svc.Log(6)).To(Equal([]installation.LogEntry{entry(3, "other")}))
	})

	It("Should drop the oldest entries of a full log", func() {
		text := strings.Repeat("a", 1000)
		for i := range telem.TimeStamp(1000) {
			svc.AppendLog(5, entry(i, text))
		}
		entries := svc.Log(5)
		Expect(len(entries)).To(BeNumerically("~", 250, 20))
		Expect(entries[len(entries)-1].Time).To(Equal(telem.TimeStamp(999)))
		Expect(entries[0].Time).To(Equal(telem.TimeStamp(1000 - len(entries))))
	})

	It("Should keep the line breaks of a message, and no color codes", func() {
		svc.AppendLog(5, entry(1, "config:\n  \x1b[31mport\x1b[0m: 1\n  host: a"))
		Expect(svc.Log(5)[0].Message).To(Equal("config:\n  port: 1\n  host: a"))
	})

	It("Should make every other text one line with no color codes", func() {
		svc.AppendLog(5, installation.LogEntry{
			Level:   installation.LogLevelError,
			Logger:  "a\nb",
			Message: "\x1b[31mred\x1b[0m\x07",
			Error:   new("c\rd"),
			Fields:  new("e\tf"),
		})
		Expect(svc.Log(5)).To(Equal([]installation.LogEntry{{
			Level:   installation.LogLevelError,
			Logger:  "a b",
			Message: "red ",
			Error:   new("c d"),
			Fields:  new("e f"),
		}}))
	})

	It("Should cut a long text without a part of a character", func() {
		svc.AppendLog(5, entry(1, "a"+strings.Repeat("é", 8<<10)))
		message := svc.Log(5)[0].Message
		Expect(message).To(HavePrefix("aé"))
		Expect(message).To(HaveSuffix("é..."))
		Expect(len(message)).To(BeNumerically("<=", 8<<10+3))
	})

	It("Should drop the log of a deleted rack", func(ctx SpecContext) {
		r := rack.Rack{Name: "deleted"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		svc.AppendLog(r.Key, entry(1, "one"))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, nil, r.Key)
		})).To(Succeed())
		Expect(svc.Log(r.Key)).To(BeEmpty())
	})
})

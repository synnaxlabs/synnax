// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus_test

import (
	"context"
	"encoding/json/v2"
	"io/fs"
	"os"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// taskFixture is the config of a bus read task, with its ICDs and channels. The
// Driver's Receiver runs the same fixtures. An invalid one holds the error of the
// first problem and its path in the config. DriverError holds the error of the Driver
// when the Driver refuses the task through a lower check that words it differently.
type taskFixture struct {
	Description string          `json:"description"`
	Error       string          `json:"error"`
	DriverError string          `json:"driver_error"`
	Path        string          `json:"path"`
	ICDs        []icd.ICD       `json:"icds"`
	Channels    []taskChannel   `json:"channels"`
	Entries     []bus.ReadEntry `json:"entries"`
}

// taskChannel is a channel of a task fixture, in the form that the Driver parses.
type taskChannel struct {
	Key      channel.Key    `json:"key"`
	Name     string         `json:"name"`
	DataType telem.DataType `json:"data_type"`
	IsIndex  bool           `json:"is_index"`
	Index    channel.Key    `json:"index"`
}

var taskFixtures = os.DirFS("testdata/task")

func taskFixtureEntries(kind string) []TableEntry {
	GinkgoHelper()
	paths := MustSucceed(fs.Glob(taskFixtures, kind+"/*.json"))
	Expect(paths).ToNot(BeEmpty())
	return lo.Map(paths, func(path string, _ int) TableEntry {
		name := strings.TrimSuffix(strings.TrimPrefix(path, kind+"/"), ".json")
		return Entry(name, path)
	})
}

func loadTask(path string) taskFixture {
	GinkgoHelper()
	var f taskFixture
	Expect(json.Unmarshal(MustSucceed(fs.ReadFile(taskFixtures, path)), &f)).
		To(Succeed())
	Expect(f.Description).ToNot(BeEmpty())
	return f
}

// startTask stores the ICDs of f, saves the entries of f as the config of a read task
// that binds the channels of f, and checks the task as it does before the task starts.
func startTask(ctx context.Context, f taskFixture) error {
	GinkgoHelper()
	for _, ic := range f.ICDs {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
	}
	chs := channels(lo.SliceToMap(
		f.Channels,
		func(ch taskChannel) (channel.Key, icdv0.Channel) {
			return ch.Key, icdv0.Channel{
				Name:     ch.Name,
				DataType: ch.DataType,
				Index:    ch.IsIndex,
				IndexKey: ch.Index,
			}
		},
	))
	svc := MustOpen(bus.OpenService(ctx, newTestConfig(chs)))
	data := msgpack.EncodedJSON{"entries": f.Entries}
	if _, err := svc.Read.Prepare(ctx, db, uuid.New(), "Task", data); err != nil {
		return err
	}
	tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
		DB:     db,
		Stores: svc.Stores(),
	}))
	return svc.Read.Check(ctx, db, MustSucceed(tasks.Create(ctx, svc.Read, data)))
}

var _ = Describe("Task fixtures", func() {
	DescribeTable("Should accept a valid bus read task", func(
		ctx SpecContext,
		path string,
	) {
		f := loadTask(path)
		Expect(f.Error).To(BeEmpty())
		Expect(startTask(ctx, f)).To(Succeed())
	}, taskFixtureEntries("valid"))

	DescribeTable("Should refuse an invalid bus read task with its error at its path",
		func(ctx SpecContext, path string) {
			f := loadTask(path)
			Expect(startTask(ctx, f)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(f.Path+": "+f.Error),
			))
		},
		taskFixtureEntries("invalid"),
	)
})

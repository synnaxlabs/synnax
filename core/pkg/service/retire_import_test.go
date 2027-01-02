// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	groupv1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Import of a v0.62 file that reads a removed index channel", func() {
	var (
		n    testutil.Node
		l    *service.Layer
		logs *observer.ObservedLogs
		proj project.Project
		// channels holds the stored v0.62 channels by path, at the keys that the files
		// of testdata/released/v0.62.1 hold.
		channels map[string]channelv1.Channel
	)
	folders := []groupv1.Group{
		{Key: uuid.New(), Name: "left", Scope: resource.TypeChannel},
		{Key: uuid.New(), Name: "right", Scope: resource.TypeChannel},
	}
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewUpgradedNode(ctx)
		storeV062(ctx, n, nil, func([]channelv1.Channel) {}, folders...)
		type stored struct {
			local distchannel.LocalKey
			index distchannel.LocalKey
			name  string
			group int
		}
		records := []stored{
			{local: 7, index: 7, name: "feed_time"},
			{local: 8, index: 7, name: "feed_a"},
			{local: 9, index: 7, name: "feed_b"},
			{local: 10, index: 10, name: "lone_time"},
			{local: 11, index: 11, name: "empty_time"},
			{local: 12, index: 12, name: "clock", group: 1},
			{local: 13, index: 12, name: "pressure", group: 1},
			{local: 37, index: 37, name: "clock", group: 2},
			{local: 38, index: 37, name: "pressure", group: 2},
			{local: 46, index: 46, name: "own_time"},
			{local: 47, index: 46, name: "own_a"},
		}
		channels = make(map[string]channelv1.Channel, len(records))
		w := gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB)
		for _, r := range records {
			key := hostKeyV062(n, r.local)
			ch := channelv1.Channel{
				Name:        r.name,
				Leaseholder: key.Lease(),
				LocalKey:    r.local,
				LocalIndex:  r.index,
				DataType:    telem.Float32T,
			}
			if r.local == r.index {
				ch.DataType, ch.IsIndex = telem.TimestampT, true
			}
			path := r.name
			if r.group > 0 {
				ch.Group = &folders[r.group-1].Key
				path = folders[r.group-1].Name + "." + r.name
			}
			Expect(w.Set(ctx, &ch)).To(Succeed())
			channels[path] = ch
		}
		// Each write is one index, one channel that it times or none, and the stamps.
		for _, wr := range []struct {
			index, data string
			stamps      telem.Series
		}{
			{"feed_time", "feed_a", telem.NewSeriesSecondsTSV(1, 2, 3)},
			{"feed_time", "feed_b", telem.NewSeriesSecondsTSV(4)},
			{"left.clock", "left.pressure", telem.NewSeriesSecondsTSV(1, 2)},
			{"right.clock", "right.pressure", telem.NewSeriesSecondsTSV(1, 2)},
			{"own_time", "own_a", telem.NewSeriesSecondsTSV(1, 2)},
			{"lone_time", "", telem.NewSeriesSecondsTSV(1, 2)},
		} {
			clock := uint32(channels[wr.index].Key())
			keys := []cesium.ChannelKey{clock}
			types := map[cesium.ChannelKey]telem.DataType{clock: telem.TimestampT}
			series := []telem.Series{wr.stamps}
			if wr.data != "" {
				data := uint32(channels[wr.data].Key())
				keys, types[data] = append(keys, data), telem.Float32T
				series = append(
					series, telem.MakeSeries(telem.Float32T, int(wr.stamps.Len())),
				)
			}
			tw := MustSucceed(n.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Types:    types,
				Clock:    clock,
				Start:    wr.stamps.ValueAt[telem.TimeStamp](0),
			}))
			MustSucceed2(tw.Write(ctx, telem.MultiFrame(keys, series), nil))
			MustSucceed2(tw.Commit(ctx, nil))
			Expect(tw.Close(ctx)).To(Succeed())
		}
		var ins alamos.Instrumentation
		ins, logs = ObservedInstrumentation(zapcore.WarnLevel)
		l = MustOpenContext(
			layer.Open(ctx, n, service.LayerConfig{Instrumentation: ins}),
		)
		proj = project.Project{Name: "Stand"}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})

	allowAll := func(access.Action, resource.ID) bool { return true }
	allowRetrieve := func(resource.ID) bool { return true }
	released := func(name string) string {
		return filepath.Join("testdata", "released", "v0.62.1", name+".json")
	}
	file := func(name string) imex.Envelope {
		GinkgoHelper()
		return LoadEnvelope(released(name))
	}
	// decode returns the envelope of text.
	decode := func(text []byte) (env imex.Envelope) {
		GinkgoHelper()
		Expect(json.Unmarshal(text, &env)).To(Succeed())
		return env
	}
	// commandFile returns the file of the write task name, with feed_time in place of
	// the channel key command.
	commandFile := func(name, command string) imex.Envelope {
		GinkgoHelper()
		text := string(MustSucceed(os.ReadFile(filepath.Clean(filepath.Join(
			"task", "testdata", "released", "v0.59.2", name+".json",
		)))))
		Expect(strings.Count(text, command)).To(Equal(1))
		return decode([]byte(strings.Replace(
			text, command, channels["feed_time"].Key().String(), 1,
		)))
	}
	// httpFile returns the file of an HTTP task that sends feed_time.
	httpFile := func() imex.Envelope {
		GinkgoHelper()
		return decode(fmt.Appendf(nil, `{
			"type": "http_write", "version": 4, "name": "http sends an index",
			"auto_start": false, "endpoints": [{
				"key": "a", "disabled": false, "method": "POST", "path": "/t",
				"headers": [], "query_params": [], "fields": [], "channel": {
					"pointer": "/t", "json_type": "number", "channel": %d, "name": "",
					"data_type": "timestamp", "time_format": "unix_ms",
					"enum_values": []
				}
			}]
		}`, channels["feed_time"].Key()))
	}
	// edgeFile returns the file of a Sparkplug edge task that sends feed_time.
	edgeFile := func() imex.Envelope {
		GinkgoHelper()
		return decode(fmt.Appendf(nil, `{
			"type": "mqtt_sparkplug_edge", "version": 2, "name": "edge",
			"auto_start": false, "device": "", "group": "stand", "edge_node": "one",
			"authority": 1, "tags": [{
				"key": "a", "disabled": false, "name": "time", "channel": %d,
				"tag_type": "date_time", "command_channel": 0
			}]
		}`, channels["feed_time"].Key()))
	}
	// importWith imports env as the import route does for a person with allows.
	importWith := func(
		ctx context.Context,
		tx gorp.Tx,
		env imex.Envelope,
		allows func(access.Action, resource.ID) bool,
	) (resource.ID, error) {
		readable := func(id resource.ID) bool {
			return allows(access.ActionRetrieve, id)
		}
		imp := session.NewImport(ctx, l.ImEx, l.Channel, tx, uuid.Nil(), readable)
		imp.DropNew()
		write, err := imp.Decode(env, "file.json")
		if err = errors.Combine(err, imp.Err()); err != nil {
			return resource.ID{}, err
		}
		return write(ctx, tx, imex.ImportOptions{
			Parent:        project.ResourceID(proj.Key),
			Filename:      "file.json",
			Retrievable:   readable,
			Allows:        allows,
			RenameIfTaken: true,
		})
	}
	importFile := func(
		ctx context.Context,
		env imex.Envelope,
		allows func(access.Action, resource.ID) bool,
	) (id resource.ID) {
		GinkgoHelper()
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = importWith(ctx, tx, env, allows)
			return err
		})).To(Succeed())
		return id
	}
	// pathsOf returns the path of each channel that has a record.
	pathsOf := func(ctx context.Context) map[channel.Key]string {
		GinkgoHelper()
		var live []channel.Channel
		Expect(l.Channel.NewRetrieve().Entries(&live).Exec(ctx, n.DB)).To(Succeed())
		texts := channel.PathTexts(MustSucceed(channel.Paths(ctx, n.DB, live)))
		paths := make(map[channel.Key]string, len(live))
		for i, ch := range live {
			paths[ch.Key()] = texts[i]
		}
		return paths
	}
	// linksOf returns each channel that the record id reads or writes, as its direction
	// and its path, and "gone" for a channel with no record.
	linksOf := func(ctx context.Context, id resource.ID) (links []string) {
		GinkgoHelper()
		paths := pathsOf(ctx)
		for _, ch := range channels {
			if _, ok := paths[ch.Key()]; !ok {
				paths[ch.Key()] = "gone"
			}
		}
		keys := lo.Keys(paths)
		for i, uses := range MustSucceed(l.Channel.Uses(ctx, n.DB, keys)) {
			for _, use := range uses {
				if use.Holder.Key == id.Key {
					links = append(links, string(use.Direction)+" "+paths[keys[i]])
				}
			}
		}
		return links
	}
	warnings := func(ctx context.Context) []status.Status[any] {
		GinkgoHelper()
		return retrieveWarnings(ctx, n, l, "Imported without a time channel")
	}
	// expressionAt returns the expression of the calculated channel at path.
	expressionAt := func(ctx context.Context, path string) string {
		GinkgoHelper()
		var ch channel.Channel
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchPaths(path)).
			Entry(&ch).
			Exec(ctx, n.DB)).To(Succeed())
		var c calculation.Calculation
		Expect(l.Calculation.NewRetrieve().
			Where(calculation.MatchOutputs(ch.Key())).
			Entry(&c).
			Exec(ctx, n.DB)).To(Succeed())
		return c.Expression
	}

	DescribeTable("Should move each link that reads one to a channel of its times",
		func(ctx SpecContext, name string, links ...string) {
			env := file(name)
			id := importFile(ctx, env, allowAll)
			Expect(linksOf(ctx, id)).To(ConsistOf(links))
			Expect(warnings(ctx)).To(BeEmpty())
			// A later import of the record must not take it for a v0.62 file.
			Expect(MustSucceed(l.ImEx.Export(ctx, n.DB, id)).Version).
				To(BeNumerically(">", env.Version))
		},
		Entry("in the values of a log", "log_index_log",
			"read feed_a", "read feed_time", "read lone_time", "read left.clock"),
		Entry("in the cells of a table", "table_index_table",
			"read feed_a", "read feed_time", "read lone_time",
			"read left.clock"),
		Entry("in the values of a schematic", "schematic_index_schematic",
			"read feed_a", "read feed_time", "read lone_time",
			"read left.clock"),
		Entry("in the state of a button, and keep the command",
			"schematic_button_on_the_index",
			"read own_time", "write gone", "write own_a"),
		Entry("in the lines of a plot, and clear the X axis", "lineplot_two_folders",
			"read left.clock", "read right.clock", "read right.pressure"),
		Entry("in no line of a plot, and clear the X axis",
			"lineplot_x_axis_is_the_index", "read feed_a", "read feed_b"),
		Entry("in a line of a plot of the index against itself, and clear the X axis",
			"lineplot_index_against_itself", "read feed_time"),
		Entry("in no line of a plot against the clock of other channels, and clear "+
			"the X axis", "lineplot_x_is_another_clock", "read left.pressure"),
		Entry("in a Kafka task that sends", "task_kafka_sends_an_index",
			"read feed_time", "read lone_time", "read feed_a"),
		Entry("in an MQTT task that sends", "task_mqtt_sends_an_index",
			"read feed_time", "read lone_time"),
	)

	It("Should read the times of the channel with the newest sample", func(
		ctx SpecContext,
	) {
		importFile(ctx, file("log_index_log"), allowAll)
		Expect(expressionAt(ctx, "feed_time")).To(Equal("return time.of(feed_b)"))
	})

	It("Should warn once that a channel has the times of one of several", func(
		ctx SpecContext,
	) {
		for _, name := range []string{"log_index_log", "table_index_table"} {
			importFile(ctx, file(name), allowAll)
		}
		Expect(retrieveWarnings(
			ctx, n, l, "Imported with the times of one channel",
		)).To(HaveExactElements(SatisfyAll(
			HaveField("Name", file("log_index_log").Name),
			HaveField("Description", SatisfyAll(
				ContainSubstring("the time channel `feed_time`"),
				ContainSubstring("the times of `feed_b`"),
			)),
		)))
	})

	It("Should create no channel for a plot that has the index on its X axis", func(
		ctx SpecContext,
	) {
		before := pathsOf(ctx)
		importFile(ctx, file("lineplot_x_axis_is_the_index"), allowAll)
		Expect(pathsOf(ctx)).To(Equal(before))
	})

	It("Should share one channel between the files of one import and a later one", func(
		ctx SpecContext,
	) {
		before := pathsOf(ctx)
		var first, second resource.ID
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			if first, err = importWith(
				ctx, tx, file("log_index_log"), allowAll,
			); err != nil {
				return err
			}
			second, err = importWith(ctx, tx, file("table_index_table"), allowAll)
			return err
		})).To(Succeed())
		third := importFile(ctx, file("task_kafka_sends_an_index"), allowAll)
		for _, id := range []resource.ID{first, second, third} {
			Expect(linksOf(ctx, id)).To(ContainElement("read feed_time"))
		}
		Expect(pathsOf(ctx)).To(HaveLen(len(before) + 2))
	})

	It("Should share one channel between the records of a project", func(
		ctx SpecContext,
	) {
		files := zip.Files{
			"manifest.json": []byte(
				`{"version": 1, "type": "project", "name": "Index uses"}`,
			),
		}
		for _, name := range []string{"log_index_log", "table_index_table"} {
			files[name+".json"] = MustSucceed(os.ReadFile(released(name)))
		}
		b := MustSucceed(l.Bundle.Decode(
			ctx, files, "uses.zip", allowRetrieve, allowAll,
		))
		before := pathsOf(ctx)
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := l.Bundle.Import(ctx, tx, b)
			return err
		})).To(Succeed())
		paths := pathsOf(ctx)
		Expect(paths).To(HaveLen(len(before) + 2))
		times := lo.Invert(paths)["feed_time"]
		uses := MustSucceed(l.Channel.Uses(ctx, n.DB, []channel.Key{times}))[0]
		Expect(uses).To(ConsistOf(
			HaveField("Holder.Table", string(resource.TypeCalculation)),
			HaveField("Holder.Table", string(resource.TypeLog)),
			HaveField("Holder.Table", string(resource.TypeTable)),
		))
		Expect(warnings(ctx)).To(BeEmpty())
	})

	It("Should number the channel when another one has the name", func(
		ctx SpecContext,
	) {
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Create(ctx, &channel.Channel{
				Name: "feed_time", DataType: telem.Float32T, Virtual: true,
			})
		})).To(Succeed())
		id := importFile(ctx, file("task_kafka_sends_an_index"), allowAll)
		Expect(linksOf(ctx, id)).
			To(ConsistOf("read feed_time_2", "read lone_time", "read feed_a"))
	})

	It("Should create the channel beside its source when the folder is gone", func(
		ctx SpecContext,
	) {
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := l.Channel.NewWriter(tx).
				SetGroup(ctx, nil, channels["left.pressure"].Key()); err != nil {
				return err
			}
			return l.Group.NewWriter(tx).Delete(ctx, folders[0].Key)
		})).To(Succeed())
		id := importFile(ctx, file("log_index_log"), allowAll)
		Expect(linksOf(ctx, id)).To(ConsistOf(
			"read feed_a", "read feed_time", "read lone_time", "read clock",
		))
	})

	It("Should drop the link with a warning when no channel of its times is left", func(
		ctx SpecContext,
	) {
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := l.Channel.NewWriter(tx)
			for _, path := range []string{"feed_a", "feed_b"} {
				key := channels[path].Key()
				if err := w.Delete(ctx, key, false); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		before := pathsOf(ctx)
		id := importFile(ctx, file("task_kafka_sends_an_index"), allowAll)
		Expect(linksOf(ctx, id)).ToNot(ContainElement("read gone"))
		Expect(linksOf(ctx, id)).To(ContainElement("read lone_time"))
		Expect(pathsOf(ctx)).To(Equal(before))
		Expect(warnings(ctx)).To(HaveExactElements(SatisfyAll(
			HaveField("Name", "kafka sends an index"),
			HaveField("Description", ContainSubstring("`feed_time`")),
		)))
	})

	Describe("Import route", func() {
		// need is a right that the import of a file with new channels needs.
		type need struct {
			action  access.Action
			objects []resource.ID
		}
		var (
			anyChannel     = resource.ID{Type: resource.TypeChannel}
			anyFolder      = resource.ID{Type: resource.TypeGroup}
			anyCalculation = resource.ID{Type: resource.TypeCalculation}
			createStatus   = need{
				access.ActionCreate, []resource.ID{{Type: resource.TypeStatus}},
			}
		)
		// importAs imports a log that reads feed_time and left.clock through the
		// route, as a user with needs and the rights to import a log.
		importAs := func(ctx SpecContext, needs ...need) resource.ID {
			GinkgoHelper()
			grants := map[access.Action][]resource.ID{
				access.ActionCreate: {{Type: resource.TypeLog}},
				access.ActionUpdate: {project.ResourceID(proj.Key)},
				access.ActionRetrieve: {
					project.ResourceID(proj.Key), anyChannel, anyFolder, anyCalculation,
				},
			}
			for _, r := range needs {
				grants[r.action] = append(grants[r.action], r.objects...)
			}
			return importThroughRoute(
				ctx, n, l, file("log_index_log"),
				fmt.Sprintf(
					`{"filename":"times.json","parent":"project:%s","rename_if_taken":true}`,
					proj.Key,
				),
				grants,
			)
		}

		It("Should create the channels for a person with each right", func(
			ctx SpecContext,
		) {
			id := importAs(ctx,
				need{access.ActionCreate, []resource.ID{anyChannel, anyCalculation}},
				need{access.ActionUpdate, []resource.ID{anyFolder}},
			)
			Expect(linksOf(ctx, id)).To(ConsistOf(
				"read feed_a", "read feed_time", "read lone_time", "read left.clock",
			))
			Expect(warnings(ctx)).To(BeEmpty())
		})

		It("Should use the channels that exist for a person who may create none", func(
			ctx SpecContext,
		) {
			importFile(ctx, file("log_index_log"), allowAll)
			before := pathsOf(ctx)
			Expect(linksOf(ctx, importAs(ctx))).To(ConsistOf(
				"read feed_a", "read feed_time", "read lone_time", "read left.clock",
			))
			Expect(pathsOf(ctx)).To(Equal(before))
			Expect(warnings(ctx)).To(BeEmpty())
		})

		DescribeTable(
			"Should import without the link and warn when a person may not",
			func(ctx SpecContext, why string, needs ...need) {
				id := importAs(ctx, append(needs, createStatus)...)
				links := linksOf(ctx, id)
				Expect(links).To(ContainElements("read feed_a", "read lone_time"))
				Expect(links).ToNot(ContainElement("read left.clock"))
				Expect(links).ToNot(ContainElement("read gone"))
				Expect(lo.Values(pathsOf(ctx))).ToNot(ContainElement("left.clock"))
				Expect(warnings(ctx)).To(ContainElement(HaveField(
					"Description", SatisfyAll(
						ContainSubstring("`clock`"),
						ContainSubstring(why),
					),
				)))
			},
			Entry("create channels", "the right to create channels and calculations",
				need{access.ActionCreate, []resource.ID{anyCalculation}},
				need{access.ActionUpdate, []resource.ID{anyFolder}},
			),
			Entry("create channels but one named channel",
				"the right to create channels and calculations",
				need{access.ActionCreate, []resource.ID{
					{Type: resource.TypeChannel, Key: "1048583"}, anyCalculation,
				}},
				need{access.ActionUpdate, []resource.ID{anyFolder}},
			),
			Entry(
				"create calculations",
				"the right to create channels and calculations",
				need{access.ActionCreate, []resource.ID{anyChannel}},
				need{access.ActionUpdate, []resource.ID{anyFolder}},
			),
			Entry("change the folder", "the right to change its folder",
				need{access.ActionCreate, []resource.ID{anyChannel, anyCalculation}},
			),
		)

		It("Should log the warning for a person who may create no status", func(
			ctx SpecContext,
		) {
			Expect(linksOf(ctx, importAs(ctx))).
				To(ConsistOf("read feed_a", "read lone_time"))
			Expect(warnings(ctx)).To(BeEmpty())
			logged := logs.FilterMessage("Imported without a time channel").All()
			Expect(lo.Map(logged, func(e observer.LoggedEntry, _ int) any {
				return e.ContextMap()["description"]
			})).To(ConsistOf(
				ContainSubstring("`feed_time`"), ContainSubstring("`clock`"),
			))
		})
	})

	It("Should move the channel that an HTTP task sends", func(ctx SpecContext) {
		env := httpFile()
		id := importFile(ctx, env, allowAll)
		Expect(linksOf(ctx, id)).To(ConsistOf("read feed_time"))
		Expect(warnings(ctx)).To(BeEmpty())
		// A later import of the record must not take it for a v0.62 file.
		Expect(MustSucceed(l.ImEx.Export(ctx, n.DB, id)).Version).
			To(BeNumerically(">", env.Version))
	})

	DescribeTable("Should move the command channel of a task that writes to a device",
		func(ctx SpecContext, name, command string) {
			id := importFile(ctx, commandFile(name, command), allowAll)
			Expect(linksOf(ctx, id)).To(ConsistOf("read feed_time"))
			Expect(warnings(ctx)).To(BeEmpty())
		},
		Entry("over EtherCAT", "ethercat_write", "9110"),
		Entry("over LabJack", "labjack_write", "7110"),
		Entry("over Modbus", "modbus_write", "8110"),
		Entry("over an NI analog output", "ni_analog_write", "2010"),
		Entry("over an NI digital output", "ni_digital_write", "4010"),
		Entry("over OPC UA", "opc_write", "6110"),
	)

	It("Should move the channel that a tag of a Sparkplug edge task sends", func(
		ctx SpecContext,
	) {
		id := importFile(ctx, edgeFile(), allowAll)
		Expect(linksOf(ctx, id)).To(ConsistOf("read feed_time"))
		Expect(warnings(ctx)).To(BeEmpty())
	})

	It("Should take the channel out of the list of a Sift stream, as the upgrade does",
		func(ctx SpecContext) {
			var env imex.Envelope
			Expect(json.Unmarshal(fmt.Appendf(nil, `{
				"type": "sift_stream", "version": 0, "name": "stream",
				"auto_start": false, "device": "", "asset": "stand", "labels": [],
				"channels": [%d, %d]
			}`, channels["feed_time"].Key(), channels["feed_a"].Key()), &env)).
				To(Succeed())
			before := pathsOf(ctx)
			id := importFile(ctx, env, allowAll)
			Expect(linksOf(ctx, id)).To(ConsistOf("read feed_a"))
			Expect(pathsOf(ctx)).To(Equal(before))
			Expect(warnings(ctx)).To(BeEmpty())
		},
	)

	It("Should name no channel and no folder that the person may not retrieve", func(
		ctx SpecContext,
	) {
		hidden := func(a access.Action, id resource.ID) bool {
			return a == access.ActionRetrieve && (id.Type == resource.TypeGroup ||
				id == channel.ResourceID(channels["left.clock"].Key()) ||
				id == channel.ResourceID(channels["left.pressure"].Key()))
		}
		importFile(ctx, file("log_index_log"), func(
			a access.Action, id resource.ID,
		) bool {
			return !hidden(a, id)
		})
		Expect(warnings(ctx)).To(HaveExactElements(HaveField("Description", SatisfyAll(
			ContainSubstring(fmt.Sprintf("key %d", channels["left.clock"].Key())),
			Not(ContainSubstring("clock")),
			Not(ContainSubstring("left.")),
			Not(ContainSubstring("pressure")),
		))))
	})

	DescribeTable("Should move no link of a file that this version exports",
		func(ctx SpecContext, old func() imex.Envelope) {
			id := importFile(ctx, old(), allowAll)
			Expect(linksOf(ctx, id)).To(ContainElement("read feed_time"))
			var made channel.Channel
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchPaths("feed_time")).
				Entry(&made).
				Exec(ctx, n.DB)).To(Succeed())
			env := decode([]byte(strings.ReplaceAll(
				string(MustSucceed(json.Marshal(
					MustSucceed(l.ImEx.Export(ctx, n.DB, id)),
				))),
				made.Key().String(),
				channels["feed_time"].Key().String(),
			)))
			before := pathsOf(ctx)
			id = importFile(ctx, env, allowAll)
			Expect(linksOf(ctx, id)).ToNot(ContainElement("read feed_time"))
			Expect(pathsOf(ctx)).To(Equal(before))
			Expect(warnings(ctx)).To(BeEmpty())
		},
		Entry("of a line plot", func() imex.Envelope {
			return file("lineplot_index_against_itself")
		}),
		Entry("of a log", func() imex.Envelope { return file("log_index_log") }),
		Entry("of a schematic", func() imex.Envelope {
			return file("schematic_index_schematic")
		}),
		Entry("of a table", func() imex.Envelope { return file("table_index_table") }),
		Entry("of a Kafka task", func() imex.Envelope {
			return file("task_kafka_sends_an_index")
		}),
		Entry("of an MQTT task", func() imex.Envelope {
			return file("task_mqtt_sends_an_index")
		}),
		Entry("of a Sparkplug edge task", edgeFile),
		Entry("of an HTTP task", httpFile),
		Entry("of an EtherCAT task", func() imex.Envelope {
			return commandFile("ethercat_write", "9110")
		}),
		Entry("of a LabJack task", func() imex.Envelope {
			return commandFile("labjack_write", "7110")
		}),
		Entry("of a Modbus task", func() imex.Envelope {
			return commandFile("modbus_write", "8110")
		}),
		Entry("of an NI analog output task", func() imex.Envelope {
			return commandFile("ni_analog_write", "2010")
		}),
		Entry("of an NI digital output task", func() imex.Envelope {
			return commandFile("ni_digital_write", "4010")
		}),
		Entry("of an OPC UA task", func() imex.Envelope {
			return commandFile("opc_write", "6110")
		}),
	)

	It("Should drop the link with a warning when the Core refuses the channel", func(
		ctx SpecContext,
	) {
		before := pathsOf(ctx)
		refusal := errors.Wrap(validate.ErrValidation, "name is taken")
		var id resource.ID
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = importWith(
				ctx, fullTx{Tx: tx, err: refusal}, file("log_index_log"), allowAll,
			)
			return err
		})).To(Succeed())
		// The link index takes no change of a wrapped transaction, so read the record.
		Expect(string(MustSucceed(json.Marshal(
			MustSucceed(l.ImEx.Export(ctx, n.DB, id)),
		)))).To(SatisfyAll(
			ContainSubstring(channels["feed_a"].Key().String()),
			Not(ContainSubstring(channels["feed_time"].Key().String())),
		))
		Expect(pathsOf(ctx)).To(Equal(before))
		Expect(warnings(ctx)).To(ContainElement(HaveField("Description", SatisfyAll(
			ContainSubstring("the time channel `feed_time`"),
			HaveSuffix("could not create the channel of its times: name is taken"),
		))))
	})

	It("Should fail the import when storage cannot take the channel", func(
		ctx SpecContext,
	) {
		full := errors.New("no space left")
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := importWith(
				ctx, fullTx{Tx: tx, err: full}, file("log_index_log"), allowAll,
			)
			return err
		})).To(MatchError(full))
		Expect(warnings(ctx)).To(BeEmpty())
	})

	DescribeTable("Should show each link in the plan as the import changes it",
		func(ctx SpecContext, name string, moved, dropped []string) {
			f := session.File{
				Text: string(MustSucceed(os.ReadFile(released(name)))),
				Options: imex.ImportOptions{
					Filename: "file.json",
					Parent:   project.ResourceID(proj.Key),
					Allows:   allowAll,
				},
			}
			before := pathsOf(ctx)
			plan := MustSucceed(session.PlanImport(
				ctx, l.ImEx, l.Channel, l.Resource, n.DB, f, impact.PlanOptions{},
			))
			Expect(pathsOf(ctx)).To(Equal(before))
			entries := lo.KeyBy(plan.Entries, func(e impact.Entry) resource.ID {
				return e.Record
			})
			entryOf := func(path string) impact.Entry {
				return entries[channel.ResourceID(channels[path].Key())]
			}
			for _, path := range moved {
				Expect(entryOf(path).Effect).To(Equal(impact.EffectRetarget))
				Expect(entryOf(path).Path).To(HaveValue(Equal(path)))
				Expect(entryOf(path).Choices).To(BeEmpty())
			}
			for _, path := range dropped {
				Expect(entryOf(path).Effect).To(Equal(impact.EffectDrop))
				Expect(entryOf(path).Path).To(BeNil())
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := session.ApplyImport(
					ctx,
					l.ImEx,
					l.Channel,
					l.Resource,
					l.Status,
					alamos.Instrumentation{},
					tx,
					f,
					impact.ApplyOptions{Token: plan.Token},
				)
				return err
			})).To(Succeed())
			made := lo.Without(lo.Values(pathsOf(ctx)), lo.Values(before)...)
			Expect(made).To(ConsistOf(moved))
			Expect(warnings(ctx)).To(BeEmpty())
		},
		Entry("in a log", "log_index_log", []string{"feed_time", "left.clock"}, nil),
		Entry("on the X axis of a plot", "lineplot_x_axis_is_the_index",
			nil, []string{"feed_time"}),
		Entry("in the lines of a plot", "lineplot_two_folders",
			[]string{"left.clock", "right.clock"}, nil),
		Entry("in a button", "schematic_button_on_the_index",
			[]string{"own_time"}, nil),
		Entry("in a task", "task_kafka_sends_an_index", []string{"feed_time"}, nil),
	)
})

var _ = Describe(
	"Import of a v0.62 file that reads the time channel of a calculation",
	func() {
		It("Should move the link to a channel of the times of the calculation", func(
			ctx SpecContext,
		) {
			n := testutil.NewNode(ctx)
			names := []string{"trig", "doubled_time", "doubled"}
			var gone channel.Key
			storeV062(ctx, n, names, func(cs []channelv1.Channel) {
				cs[1].DataType, cs[1].IsIndex = telem.TimestampT, true
				cs[1].LocalIndex, cs[2].LocalIndex = cs[1].LocalKey, cs[1].LocalKey
				cs[2].Expression = "return trig * 2"
				gone = cs[1].Key()
			})
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchKeys(gone)).
				Exists(ctx, n.DB)).To(BeFalse())
			proj := project.Project{Name: "Stand"}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Project.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())

			// The file is a log that a v0.62 Core exported, with the key of this store.
			// Its other keys are of no channel here.
			file := string(MustSucceed(os.ReadFile(filepath.Join(
				"testdata", "released", "v0.62.1", "log_index_log.json",
			))))
			const exported = "1048584"
			Expect(file).To(ContainSubstring(exported))
			var env imex.Envelope
			Expect(json.Unmarshal([]byte(strings.Replace(
				file, exported, strconv.FormatUint(uint64(gone), 10), 1,
			)), &env)).To(Succeed())
			var id resource.ID
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				imp := session.NewImport(ctx, l.ImEx, l.Channel, tx, uuid.Nil(), nil)
				write, err := imp.Decode(env, "log.json")
				if err = errors.Combine(err, imp.Err()); err != nil {
					return err
				}
				id, err = write(ctx, tx, imex.ImportOptions{
					Parent: project.ResourceID(proj.Key),
					Allows: func(access.Action, resource.ID) bool { return true },
				})
				return err
			})).To(Succeed())

			var made channel.Channel
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchPaths("doubled_time")).
				Entry(&made).
				Exec(ctx, n.DB)).To(Succeed())
			var c calculation.Calculation
			Expect(l.Calculation.NewRetrieve().
				Where(calculation.MatchOutputs(made.Key())).
				Entry(&c).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(c.Expression).To(Equal("return time.of(doubled)"))
			uses := MustSucceed(l.Channel.Uses(ctx, n.DB, channel.Keys{made.Key()}))
			Expect(uses[0]).To(ContainElement(SatisfyAll(
				HaveField("Holder.Key", id.Key),
				HaveField("Direction", channel.DirectionRead),
			)))
			Expect(retrieveWarnings(ctx, n, l, "Imported without a time channel")).
				To(BeEmpty())
		})
	},
)

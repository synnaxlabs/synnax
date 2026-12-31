// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signals_test

import (
	"encoding/binary"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	policyversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	roleversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions"
	arcversions "github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	canbusversions "github.com/synnaxlabs/synnax/pkg/service/can/bus/versions"
	certificateversions "github.com/synnaxlabs/synnax/pkg/service/certificate/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions"
	ethercatmasterversions "github.com/synnaxlabs/synnax/pkg/service/ethercat/master/versions"
	ethercatslaveversions "github.com/synnaxlabs/synnax/pkg/service/ethercat/slave/versions"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	gitremoteversions "github.com/synnaxlabs/synnax/pkg/service/git/remote/versions"
	groupversions "github.com/synnaxlabs/synnax/pkg/service/group/versions"
	httpserverversions "github.com/synnaxlabs/synnax/pkg/service/http/server/versions"
	icdversions "github.com/synnaxlabs/synnax/pkg/service/icd/versions"
	kafkaclusterversions "github.com/synnaxlabs/synnax/pkg/service/kafka/cluster/versions"
	labelversions "github.com/synnaxlabs/synnax/pkg/service/label/versions"
	labjackdeviceversions "github.com/synnaxlabs/synnax/pkg/service/labjack/device/versions"
	legacydeviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	lineplotversions "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions"
	logversions "github.com/synnaxlabs/synnax/pkg/service/log/versions"
	logixcontrollerversions "github.com/synnaxlabs/synnax/pkg/service/logix/controller/versions"
	modbusserverversions "github.com/synnaxlabs/synnax/pkg/service/modbus/server/versions"
	mqttbrokerversions "github.com/synnaxlabs/synnax/pkg/service/mqtt/broker/versions"
	nichassisversions "github.com/synnaxlabs/synnax/pkg/service/ni/chassis/versions"
	nideviceversions "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions"
	opcuaserverversions "github.com/synnaxlabs/synnax/pkg/service/opcua/server/versions"
	panelversions "github.com/synnaxlabs/synnax/pkg/service/panel/versions"
	projectversions "github.com/synnaxlabs/synnax/pkg/service/project/versions"
	rackversions "github.com/synnaxlabs/synnax/pkg/service/rack/versions"
	rangerversions "github.com/synnaxlabs/synnax/pkg/service/ranger/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	rtspcameraversions "github.com/synnaxlabs/synnax/pkg/service/rtsp/camera/versions"
	schematicversions "github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	secretversions "github.com/synnaxlabs/synnax/pkg/service/secret/versions"
	serialportversions "github.com/synnaxlabs/synnax/pkg/service/serial/port/versions"
	siftenvironmentversions "github.com/synnaxlabs/synnax/pkg/service/sift/environment/versions"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	statusversions "github.com/synnaxlabs/synnax/pkg/service/status/versions"
	tableversions "github.com/synnaxlabs/synnax/pkg/service/table/versions"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	tcpserverversions "github.com/synnaxlabs/synnax/pkg/service/tcp/server/versions"
	udpsocketversions "github.com/synnaxlabs/synnax/pkg/service/udp/socket/versions"
	userversions "github.com/synnaxlabs/synnax/pkg/service/user/versions"
	videoversions "github.com/synnaxlabs/synnax/pkg/service/video/versions"
	viewversions "github.com/synnaxlabs/synnax/pkg/service/view/versions"
	websocketserverversions "github.com/synnaxlabs/synnax/pkg/service/websocket/server/versions"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// receiveSamples returns the samples of the first series of the next frame.
func receiveSamples(responses confluence.Outlet[framer.StreamerResponse]) [][]byte {
	GinkgoHelper()
	var res framer.StreamerResponse
	Eventually(responses.Outlet(), 5*time.Second).Should(Receive(&res))
	var samples [][]byte
	for s := range SeriesAt(res.Frame, 0).Samples() {
		samples = append(samples, s)
	}
	return samples
}

// defaultChannelNames returns the default set and delete channel names of the table of
// E, then those of the table of *E.
func defaultChannelNames[
	K gorp.Key,
	E gorp.Entry[K],
	P interface {
		*E
		gorp.Entry[K]
	},
]() []string {
	value := signals.DefaultTableConfig[K, E]()
	pointer := signals.DefaultTableConfig[K, P]()
	return []string{
		value.SetName,
		value.DeleteName,
		pointer.SetName,
		pointer.DeleteName,
	}
}

var _ = Describe("Table", func() {
	Describe("MarshalJSON", func() {
		It("Should marshal an entry as a variable JSON sample", func() {
			e := testUUIDEntry{
				Key:  uuid.MustParse("12345678-1234-1234-1234-123456789012"),
				Name: "test",
			}
			b := MustSucceed(signals.MarshalJSON(e))
			Expect(binary.LittleEndian.Uint32(b[:4])).To(BeEquivalentTo(len(b) - 4))
			Expect(string(b[4:])).To(ContainSubstring(`"name":"test"`))
		})
	})

	Describe("TableConfig", func() {
		It("Should name the channels after the entry type by default", func() {
			cfg := signals.DefaultTableConfig[uuid.UUID, *testUUIDEntry]()
			Expect(cfg.SetName).To(Equal("sy_testuuidentry_set"))
			Expect(cfg.DeleteName).To(Equal("sy_testuuidentry_delete"))
			Expect(*cfg.SetDisabled).To(BeFalse())
		})

		It("Should fail without a function that decodes changes", func() {
			cfg := signals.DefaultTableConfig[uuid.UUID, *testUUIDEntry]()
			Expect(cfg.Validate()).To(MatchError(ContainSubstring("changes")))
		})

		It("Should fail without a function that returns the resource of a key", func() {
			cfg := signals.DefaultTableConfig[uuid.UUID, *testUUIDEntry]().Override(
				signals.TableConfig[uuid.UUID, *testUUIDEntry]{
					Changes: uuidTable.Changes,
				},
			)
			Expect(cfg.Validate()).To(MatchError(ContainSubstring("resource")))
		})

		It("Should fail without a function that reads the key of a set", func() {
			cfg := signals.DefaultTableConfig[uuid.UUID, *testUUIDEntry]().Override(
				signals.TableConfig[uuid.UUID, *testUUIDEntry]{
					Changes:  uuidTable.Changes,
					Resource: testResource[uuid.UUID],
				},
			)
			cfg.SetKey = nil
			Expect(cfg.Validate()).To(MatchError(ContainSubstring("set_key")))
		})

		It("Should fail without set_disabled", func() {
			cfg := signals.TableConfig[uuid.UUID, *testUUIDEntry]{
				Changes:    uuidTable.Changes,
				Resource:   testResource[uuid.UUID],
				DeleteName: "sy_testuuidentry_delete",
			}
			Expect(cfg.Validate()).To(MatchError("set_disabled: must be non-nil"))
		})

		It("Should need no set channel name when the set channel is disabled", func() {
			cfg := signals.DefaultTableConfig[uuid.UUID, *testUUIDEntry]().Override(
				signals.TableConfig[uuid.UUID, *testUUIDEntry]{
					Changes:     uuidTable.Changes,
					Resource:    testResource[uuid.UUID],
					SetDisabled: new(true),
				},
			)
			cfg.SetName = ""
			Expect(cfg.Validate()).To(Succeed())
		})

		DescribeTable("Should keep the stored channel names of each table",
			func(names []string, set, del string) {
				Expect(names).To(Equal([]string{set, del, set, del}))
			},
			Entry(
				"arc.Arc",
				defaultChannelNames[arcversions.Key, arcversions.Arc](),
				"sy_arc_set",
				"sy_arc_delete",
			),
			Entry(
				"certificate.Certificate",
				defaultChannelNames[certificateversions.Key, certificateversions.Certificate](),
				"sy_certificate_set",
				"sy_certificate_delete",
			),
			Entry(
				"channel.Channel",
				defaultChannelNames[channelversions.Key, channelversions.Channel](),
				"sy_channel_set",
				"sy_channel_delete",
			),
			Entry(
				"gitremote.Remote",
				defaultChannelNames[gitremoteversions.Key, gitremoteversions.Remote](),
				"sy_git_remote_set",
				"sy_git_remote_delete",
			),
			Entry(
				"group.Group",
				defaultChannelNames[groupversions.Key, groupversions.Group](),
				"sy_group_set",
				"sy_group_delete",
			),
			Entry(
				"httpserver.Server",
				defaultChannelNames[httpserverversions.Key, httpserverversions.Server](),
				"sy_http_server_set",
				"sy_http_server_delete",
			),
			Entry(
				"icd.ICD",
				defaultChannelNames[icdversions.Key, icdversions.ICD](),
				"sy_icd_set",
				"sy_icd_delete",
			),
			Entry(
				"labjackdevice.Device",
				defaultChannelNames[labjackdeviceversions.Key, labjackdeviceversions.Device](),
				"sy_labjack_device_set",
				"sy_labjack_device_delete",
			),
			Entry(
				"label.Label",
				defaultChannelNames[labelversions.Key, labelversions.Label](),
				"sy_label_set",
				"sy_label_delete",
			),
			Entry(
				"legacydevice.Device",
				defaultChannelNames[legacydeviceversions.Key, legacydeviceversions.Device](),
				"sy_device_set",
				"sy_device_delete",
			),
			Entry(
				"lineplot.LinePlot",
				defaultChannelNames[lineplotversions.Key, lineplotversions.LinePlot](),
				"sy_lineplot_set",
				"sy_lineplot_delete",
			),
			Entry(
				"log.Log",
				defaultChannelNames[logversions.Key, logversions.Log](),
				"sy_log_set",
				"sy_log_delete",
			),
			Entry(
				"mqttbroker.Broker",
				defaultChannelNames[mqttbrokerversions.Key, mqttbrokerversions.Broker](),
				"sy_mqtt_broker_set",
				"sy_mqtt_broker_delete",
			),
			Entry(
				"panel.Panel",
				defaultChannelNames[panelversions.Key, panelversions.Panel](),
				"sy_panel_set",
				"sy_panel_delete",
			),
			Entry(
				"policy.Policy",
				defaultChannelNames[policyversions.Key, policyversions.Policy](),
				"sy_policy_set",
				"sy_policy_delete",
			),
			Entry(
				"project.Project",
				defaultChannelNames[projectversions.Key, projectversions.Project](),
				"sy_project_set",
				"sy_project_delete",
			),
			Entry(
				"rack.Rack",
				defaultChannelNames[rackversions.Key, rackversions.Rack](),
				"sy_rack_set",
				"sy_rack_delete",
			),
			Entry(
				"ranger.Range",
				defaultChannelNames[rangerversions.Key, rangerversions.Range](),
				"sy_range_set",
				"sy_range_delete",
			),
			Entry(
				"role.Role",
				defaultChannelNames[roleversions.Key, roleversions.Role](),
				"sy_role_set",
				"sy_role_delete",
			),
			Entry(
				"schematic.Schematic",
				defaultChannelNames[schematicversions.Key, schematicversions.Schematic](),
				"sy_schematic_set",
				"sy_schematic_delete",
			),
			Entry(
				"secret.Secret",
				defaultChannelNames[secretversions.Key, secretversions.Secret](),
				"sy_secret_set",
				"sy_secret_delete",
			),
			Entry(
				"status.Status[any]",
				defaultChannelNames[statusversions.Key, statusversions.Status[any]](),
				"sy_status_set",
				"sy_status_delete",
			),
			Entry(
				"table.Table",
				defaultChannelNames[tableversions.Key, tableversions.Table](),
				"sy_table_set",
				"sy_table_delete",
			),
			Entry(
				"task.Task",
				defaultChannelNames[taskversions.Key, taskversions.Task](),
				"sy_task_set",
				"sy_task_delete",
			),
			Entry(
				"user.User",
				defaultChannelNames[userversions.Key, userversions.User](),
				"sy_user_set",
				"sy_user_delete",
			),
			Entry(
				"video.Video",
				defaultChannelNames[videoversions.Key, videoversions.Video](),
				"sy_video_set",
				"sy_video_delete",
			),
			Entry(
				"view.View",
				defaultChannelNames[viewversions.Key, viewversions.View](),
				"sy_view_set",
				"sy_view_delete",
			),
			Entry(
				"canbus.Bus",
				defaultChannelNames[canbusversions.Key, canbusversions.Bus](),
				"sy_can_bus_set",
				"sy_can_bus_delete",
			),
			Entry(
				"ethercatmaster.Master",
				defaultChannelNames[ethercatmasterversions.Key, ethercatmasterversions.Master](),
				"sy_ethercat_master_set",
				"sy_ethercat_master_delete",
			),
			Entry(
				"ethercatslave.Slave",
				defaultChannelNames[ethercatslaveversions.Key, ethercatslaveversions.Slave](),
				"sy_ethercat_slave_set",
				"sy_ethercat_slave_delete",
			),
			Entry(
				"kafkacluster.Cluster",
				defaultChannelNames[kafkaclusterversions.Key, kafkaclusterversions.Cluster](),
				"sy_kafka_cluster_set",
				"sy_kafka_cluster_delete",
			),
			Entry(
				"logixcontroller.Controller",
				defaultChannelNames[logixcontrollerversions.Key, logixcontrollerversions.Controller](),
				"sy_logix_controller_set",
				"sy_logix_controller_delete",
			),
			Entry(
				"modbusserver.Server",
				defaultChannelNames[modbusserverversions.Key, modbusserverversions.Server](),
				"sy_modbus_server_set",
				"sy_modbus_server_delete",
			),
			Entry(
				"nichassis.Chassis",
				defaultChannelNames[nichassisversions.Key, nichassisversions.Chassis](),
				"sy_ni_chassis_set",
				"sy_ni_chassis_delete",
			),
			Entry(
				"nidevice.Device",
				defaultChannelNames[nideviceversions.Key, nideviceversions.Device](),
				"sy_ni_device_set",
				"sy_ni_device_delete",
			),
			Entry(
				"opcuaserver.Server",
				defaultChannelNames[opcuaserverversions.Key, opcuaserverversions.Server](),
				"sy_opcua_server_set",
				"sy_opcua_server_delete",
			),
			Entry(
				"serialport.Port",
				defaultChannelNames[serialportversions.Key, serialportversions.Port](),
				"sy_serial_port_set",
				"sy_serial_port_delete",
			),
			Entry(
				"siftenvironment.Environment",
				defaultChannelNames[siftenvironmentversions.Key, siftenvironmentversions.Environment](),
				"sy_sift_environment_set",
				"sy_sift_environment_delete",
			),
			Entry(
				"tcpserver.Server",
				defaultChannelNames[tcpserverversions.Key, tcpserverversions.Server](),
				"sy_tcp_server_set",
				"sy_tcp_server_delete",
			),
			Entry(
				"udpsocket.Socket",
				defaultChannelNames[udpsocketversions.Key, udpsocketversions.Socket](),
				"sy_udp_socket_set",
				"sy_udp_socket_delete",
			),
			Entry(
				"websocketserver.Server",
				defaultChannelNames[websocketserverversions.Key, websocketserverversions.Server](),
				"sy_websocket_server_set",
				"sy_websocket_server_delete",
			),
			Entry(
				"rtspcamera.Camera",
				defaultChannelNames[rtspcameraversions.Key, rtspcameraversions.Camera](),
				"sy_rtsp_camera_set",
				"sy_rtsp_camera_delete",
			),
		)
	})

	Describe("PublishTable", func() {
		var sigs *signals.Provider
		BeforeEach(func() {
			sigs = MustSucceed(signals.New(signals.Config{
				DB:      db,
				Channel: channelSvc,
				Framer:  nodeFramer,
			}))
		})

		It("Should write sets as JSON and UUID deletes as 16 bytes", func(
			ctx SpecContext,
		) {
			setName, deleteName := nextName(), nextName()
			Expect(
				sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
					Changes:    uuidTable.Changes,
					Resource:   testResource[uuid.UUID],
					SetName:    setName,
					DeleteName: deleteName,
				}),
			).To(Succeed())
			StartRun(sigs.Run)
			set, del := retrieveChannel(ctx, setName), retrieveChannel(ctx, deleteName)
			Expect(set.DataType).To(Equal(telem.JSONT))
			Expect(del.DataType).To(Equal(telem.UUIDT))
			sets, deletes := openStreamer(ctx, set.Key()), openStreamer(ctx, del.Key())
			e := testUUIDEntry{Key: uuid.New(), Name: "published"}
			Expect(uuidTable.NewCreate().Entry(&e).Exec(ctx, db)).To(Succeed())
			Expect(receiveSamples(sets)).To(ConsistOf(
				WithTransform(func(b []byte) string { return string(b) },
					ContainSubstring(`"name":"published"`)),
			))
			Expect(uuidTable.NewDelete().
				Where(gorp.MatchKeys[uuid.UUID, *testUUIDEntry](e.Key)).
				Exec(ctx, db)).To(Succeed())
			Expect(receiveSamples(deletes)).To(Equal([][]byte{e.Key[:]}))
		})

		It("Should check a set once by the check that its commit made", func(
			ctx SpecContext,
		) {
			setName := nextName()
			marker := resource.ID{Type: "marker", Key: "set"}
			checks := 0
			Expect(
				sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
					Changes:    uuidTable.Changes,
					Resource:   testResource[uuid.UUID],
					SetName:    setName,
					DeleteName: nextName(),
					SetCheck: func(e *testUUIDEntry) func(func(resource.ID) bool) bool {
						checks++
						return func(allowed func(resource.ID) bool) bool {
							return allowed(marker) && e.Name == "published"
						}
					},
				}),
			).To(Succeed())
			StartRun(sigs.Run)
			set := retrieveChannel(ctx, setName)
			sets := openStreamer(ctx, set.Key())
			e := testUUIDEntry{Key: uuid.New(), Name: "published"}
			Expect(uuidTable.NewCreate().Entry(&e).Exec(ctx, db)).To(Succeed())
			sample := receiveSamples(sets)[0]
			record := sigs.Records()[set.Key()]
			admit := func(id resource.ID) bool { return id == marker }
			Expect(MustBeOK(record.Check(sample))(admit)).To(BeTrue())
			Expect(MustBeOK(record.Check(sample))(
				func(resource.ID) bool { return false },
			)).To(BeFalse())
			Expect(checks).To(Equal(1))
			unpublished := []byte(`{"key":"` + uuid.New().String() + `"}`)
			check, found := record.Check(unpublished)
			Expect(found).To(BeFalse())
			Expect(check).To(BeNil())
		})

		It("Should check a delete by the check that its commit made", func(
			ctx SpecContext,
		) {
			deleteName := nextName()
			marker := resource.ID{Type: "marker", Key: "delete"}
			commits := 0
			Expect(
				sigs.PublishTable(ctx, signals.TableConfig[uint32, *testNumericEntry]{
					Changes:     numTable.Changes,
					Resource:    testResource[uint32],
					DeleteName:  deleteName,
					SetDisabled: new(true),
					DeleteChecks: func(
						gorp.Commit,
					) func(uint32) (func(func(resource.ID) bool) bool, bool) {
						commits++
						return func(key uint32) (func(func(resource.ID) bool) bool, bool) {
							return func(allowed func(resource.ID) bool) bool {
								return allowed(marker) && key == 42
							}, true
						}
					},
				}),
			).To(Succeed())
			StartRun(sigs.Run)
			del := retrieveChannel(ctx, deleteName)
			deletes := openStreamer(ctx, del.Key())
			entries := []*testNumericEntry{{Key: 42}, {Key: 43}}
			Expect(numTable.NewCreate().Entries(&entries).Exec(ctx, db)).To(Succeed())
			Expect(numTable.NewDelete().
				Where(gorp.MatchKeys[uint32, *testNumericEntry](42, 43)).
				Exec(ctx, db)).To(Succeed())
			Expect(receiveSamples(deletes)).To(HaveLen(2))
			record := sigs.Records()[del.Key()]
			admit := func(id resource.ID) bool { return id == marker }
			sample := func(key uint32) []byte {
				return binary.LittleEndian.AppendUint32(nil, key)
			}
			Expect(MustBeOK(record.Check(sample(42)))(admit)).To(BeTrue())
			Expect(MustBeOK(record.Check(sample(43)))(admit)).To(BeFalse())
			Expect(commits).To(Equal(1))
			_, found := record.Check(sample(44))
			Expect(found).To(BeFalse())
		})

		It("Should check the delete of a string key by the key alone", func(
			ctx SpecContext,
		) {
			deleteName := nextName()
			Expect(sigs.PublishTable(ctx, signals.TableConfig[string, *testStringEntry]{
				Changes:     stringTable.Changes,
				Resource:    testResource[string],
				DeleteName:  deleteName,
				SetDisabled: new(true),
				DeleteChecks: func(
					gorp.Commit,
				) func(string) (func(func(resource.ID) bool) bool, bool) {
					return func(key string) (func(func(resource.ID) bool) bool, bool) {
						return func(func(resource.ID) bool) bool {
							return key == "checked-key"
						}, true
					}
				},
			})).To(Succeed())
			StartRun(sigs.Run)
			del := retrieveChannel(ctx, deleteName)
			deletes := openStreamer(ctx, del.Key())
			e := testStringEntry{Key: "checked-key", Value: 1}
			Expect(stringTable.NewCreate().Entry(&e).Exec(ctx, db)).To(Succeed())
			Expect(stringTable.NewDelete().
				Where(gorp.MatchKeys[string, *testStringEntry]("checked-key")).
				Exec(ctx, db)).To(Succeed())
			sample := receiveSamples(deletes)[0]
			Expect(MustBeOK(sigs.Records()[del.Key()].Check(sample))(nil)).To(BeTrue())
		})

		It("Should leave out a set that fails to marshal", func(ctx SpecContext) {
			setName := nextName()
			Expect(
				sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
					Changes:    uuidTable.Changes,
					Resource:   testResource[uuid.UUID],
					SetName:    setName,
					DeleteName: nextName(),
					MarshalSet: func(e *testUUIDEntry) ([]byte, error) {
						if e.Name == "broken" {
							return nil, errors.New("no sample")
						}
						return telem.MarshalVariableSample([]byte(e.Name)), nil
					},
				}),
			).To(Succeed())
			StartRun(sigs.Run)
			sets := openStreamer(ctx, retrieveChannel(ctx, setName).Key())
			entries := []*testUUIDEntry{
				{Key: uuid.New(), Name: "broken"},
				{Key: uuid.New(), Name: "whole"},
			}
			Expect(uuidTable.NewCreate().Entries(&entries).Exec(ctx, db)).To(Succeed())
			Expect(receiveSamples(sets)).To(Equal([][]byte{[]byte("whole")}))
		})

		It("Should write a numeric key as its raw bytes", func(ctx SpecContext) {
			deleteName := nextName()
			Expect(sigs.PublishTable(
				ctx,
				signals.TableConfig[uint32, *testNumericEntry]{
					Changes:     numTable.Changes,
					Resource:    testResource[uint32],
					DeleteName:  deleteName,
					SetDisabled: new(true),
				},
			)).To(Succeed())
			StartRun(sigs.Run)
			del := retrieveChannel(ctx, deleteName)
			Expect(del.DataType).To(Equal(telem.Uint32T))
			deletes := openStreamer(ctx, del.Key())
			e := testNumericEntry{Key: 42, Value: "numeric"}
			Expect(numTable.NewCreate().Entry(&e).Exec(ctx, db)).To(Succeed())
			Expect(numTable.NewDelete().
				Where(gorp.MatchKeys[uint32, *testNumericEntry](42)).
				Exec(ctx, db)).To(Succeed())
			Expect(receiveSamples(deletes)).
				To(Equal([][]byte{binary.LittleEndian.AppendUint32(nil, 42)}))
		})

		It("Should write a string key as a variable sample", func(ctx SpecContext) {
			deleteName := nextName()
			Expect(sigs.PublishTable(
				ctx,
				signals.TableConfig[string, *testStringEntry]{
					Changes:     stringTable.Changes,
					Resource:    testResource[string],
					DeleteName:  deleteName,
					SetDisabled: new(true),
				},
			)).To(Succeed())
			StartRun(sigs.Run)
			del := retrieveChannel(ctx, deleteName)
			Expect(del.DataType).To(Equal(telem.StringT))
			deletes := openStreamer(ctx, del.Key())
			e := testStringEntry{Key: "entry-key", Value: 1}
			Expect(stringTable.NewCreate().Entry(&e).Exec(ctx, db)).To(Succeed())
			Expect(stringTable.NewDelete().
				Where(gorp.MatchKeys[string, *testStringEntry]("entry-key")).
				Exec(ctx, db)).To(Succeed())
			Expect(receiveSamples(deletes)).To(Equal([][]byte{[]byte("entry-key")}))
		})

		It("Should encode sets with MarshalSet", func(ctx SpecContext) {
			setName := nextName()
			Expect(
				sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
					Changes:    uuidTable.Changes,
					Resource:   testResource[uuid.UUID],
					SetName:    setName,
					DeleteName: nextName(),
					MarshalSet: func(e *testUUIDEntry) ([]byte, error) {
						return telem.MarshalVariableSample(
							[]byte(`"` + e.Name + `"`),
						), nil
					},
				}),
			).To(Succeed())
			StartRun(sigs.Run)
			sets := openStreamer(ctx, retrieveChannel(ctx, setName).Key())
			e := testUUIDEntry{Key: uuid.New(), Name: "custom"}
			Expect(uuidTable.NewCreate().Entry(&e).Exec(ctx, db)).To(Succeed())
			Expect(receiveSamples(sets)).To(Equal([][]byte{[]byte(`"custom"`)}))
		})

		It("Should create no set channel when the set channel is disabled", func(
			ctx SpecContext,
		) {
			setName := nextName()
			Expect(
				sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
					Changes:     uuidTable.Changes,
					Resource:    testResource[uuid.UUID],
					SetName:     setName,
					DeleteName:  nextName(),
					SetDisabled: new(true),
				}),
			).To(Succeed())
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchHandles(setName)).
				Exists(ctx, db)).To(BeFalse())
		})
	})
})

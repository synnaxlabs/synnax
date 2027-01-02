// Copyright 2026 Synnax Labs, Inc.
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
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	labjackdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	modbusserver "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	nidevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	opcuaserver "github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	tcpserver "github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/synnax/pkg/service/view"
	websocketserver "github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type validated interface{ Validate() error }

// named returns, for each resource type whose schema holds the name rule, a record with
// a name. The other fields are empty.
var named = map[resource.Type]func(name string) validated{
	resource.TypeCANBus: func(name string) validated {
		return bus.Bus{Name: name}
	},
	resource.TypeColor: func(name string) validated {
		return color.Named{Name: name}
	},
	resource.TypeEnumeration: func(name string) validated {
		return enumeration.Enumeration{Name: name}
	},
	resource.TypeEtherCATMaster: func(name string) validated {
		return master.Master{Name: name}
	},
	resource.TypeEtherCATSlave: func(name string) validated {
		return slave.Slave{Name: name}
	},
	resource.TypeGroup: func(name string) validated {
		return group.Group{Name: name}
	},
	resource.TypeHTTPServer: func(name string) validated {
		return httpserver.Server{Name: name}
	},
	resource.TypeICD: func(name string) validated {
		return icd.ICD{Name: name}
	},
	resource.TypeKafkaCluster: func(name string) validated {
		return cluster.Cluster{Name: name}
	},
	resource.TypeLabel: func(name string) validated {
		return label.Label{Name: name}
	},
	resource.TypeLabjackDevice: func(name string) validated {
		return labjackdevice.Device{Name: name}
	},
	resource.TypeLineplot: func(name string) validated {
		return lineplot.LinePlot{Name: name}
	},
	resource.TypeLog: func(name string) validated {
		return log.Log{Name: name}
	},
	resource.TypeLogixController: func(name string) validated {
		return controller.Controller{Name: name}
	},
	resource.TypeModbusServer: func(name string) validated {
		return modbusserver.Server{Name: name}
	},
	resource.TypeMqttBroker: func(name string) validated {
		return broker.Broker{Name: name}
	},
	resource.TypeNIChassis: func(name string) validated {
		return chassis.Chassis{Name: name}
	},
	resource.TypeNIDevice: func(name string) validated {
		return nidevice.Device{Name: name}
	},
	resource.TypeOPCUAServer: func(name string) validated {
		return opcuaserver.Server{Name: name}
	},
	resource.TypePanel: func(name string) validated {
		return panel.Panel{Name: name}
	},
	resource.TypePolicy: func(name string) validated {
		return policy.Policy{Name: name}
	},
	resource.TypeProject: func(name string) validated {
		return project.Project{Name: name}
	},
	resource.TypeRTSPCamera: func(name string) validated {
		return camera.Camera{Name: name}
	},
	resource.TypeRack: func(name string) validated {
		return rack.Rack{Name: name}
	},
	resource.TypeRange: func(name string) validated {
		return ranger.Range{Name: name}
	},
	resource.TypeRole: func(name string) validated {
		return role.Role{Name: name}
	},
	resource.TypeScale: func(name string) validated {
		return scale.Scale{Name: name}
	},
	resource.TypeSchematic: func(name string) validated {
		return schematic.Schematic{Name: name}
	},
	resource.TypeSchematicSymbol: func(name string) validated {
		return symbol.Symbol{Name: name}
	},
	resource.TypeSerialPort: func(name string) validated {
		return port.Port{Name: name}
	},
	resource.TypeSiftEnvironment: func(name string) validated {
		return environment.Environment{Name: name}
	},
	resource.TypeTCPServer: func(name string) validated {
		return tcpserver.Server{Name: name}
	},
	resource.TypeTable: func(name string) validated {
		return table.Table{Name: name}
	},
	resource.TypeTextStyle: func(name string) validated {
		return text.Style{Name: name}
	},
	resource.TypeUDPSocket: func(name string) validated {
		return socket.Socket{Name: name}
	},
	resource.TypeUser: func(name string) validated {
		return user.User{Name: name}
	},
	resource.TypeVideo: func(name string) validated {
		return video.Video{Name: name}
	},
	resource.TypeWebsocketServer: func(name string) validated {
		return websocketserver.Server{Name: name}
	},
	resource.TypeArc: func(name string) validated {
		return arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{Name: name}}}
	},
	resource.TypeCertificate: func(name string) validated {
		return certificate.Certificate{Variant: certificate.FileCertificate{
			Base: certificate.Base{Name: name},
		}}
	},
	resource.TypeSecret: func(name string) validated {
		return secret.Secret{Variant: secret.FileSecret{
			Base: secret.Base{Name: name},
		}}
	},
	resource.TypeView: func(name string) validated {
		return view.View{Variant: view.StatusView{Base: view.Base{Name: name}}}
	},
}

// createFunc creates a record with a name through its writer.
type createFunc = func(
	ctx context.Context, l *service.Layer, tx gorp.Tx, name string,
) error

// written creates, for each resource type whose writer holds the name rule, a record
// with a name.
var written = map[resource.Type]createFunc{
	resource.TypeChannel: func(
		ctx context.Context, l *service.Layer, tx gorp.Tx, name string,
	) error {
		return l.Channel.NewWriter(tx).Create(ctx, &channel.Channel{
			Name: name, DataType: telem.Float32T, Virtual: true,
		})
	},
	resource.TypeTask: func(
		ctx context.Context, l *service.Layer, tx gorp.Tx, name string,
	) error {
		return l.Task.NewWriter(tx).Create(ctx, &task.Task{
			Key:    uuid.New(),
			Name:   name,
			Type:   "modbus_write",
			Config: msgpack.EncodedJSON{"channels": []any{}},
		})
	},
}

// unruled holds the reason why this spec does not check each other resource type.
var unruled = map[resource.Type]string{
	resource.TypeArcFolder:     "its name must be an identifier, which is stricter",
	resource.TypeCalculation:   "it takes the name of its channel",
	resource.TypeCommit:        "it has a message and no name",
	resource.TypeGitRemote:     "it has a URL and no name",
	resource.TypeNode:          "the Core names it",
	resource.TypeRetentionRule: "it has no name",
	resource.TypeStatus:        "programs name it, and a refusal would lose the status",
}

// resourceTypes returns every constant of resource.Type once. The spec reads the
// source, because no code of the Core needs the list.
func resourceTypes() []resource.Type {
	GinkgoHelper()
	files := MustSucceed(filepath.Glob("resource/versions/v*/types.gen.go"))
	Expect(files).ToNot(BeEmpty())
	var types []resource.Type
	for _, file := range files {
		parsed := MustSucceed(parser.ParseFile(token.NewFileSet(), file, nil, 0))
		ast.Inspect(parsed, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			if t, ok := spec.Type.(*ast.Ident); !ok || t.Name != "Type" {
				return true
			}
			for _, value := range spec.Values {
				if lit, ok := value.(*ast.BasicLit); ok {
					types = append(
						types, resource.Type(MustSucceed(strconv.Unquote(lit.Value))),
					)
				}
			}
			return true
		})
	}
	return lo.Uniq(types)
}

// entriesOf returns one table entry for each resource type of records.
func entriesOf[T any](records map[resource.Type]T) []TableEntry {
	return lo.Map(slices.Sorted(maps.Keys(records)), func(
		t resource.Type, _ int,
	) TableEntry {
		return Entry(string(t), records[t])
	})
}

// atName matches an error at the path of the name, and not at one such as
// resource_name.
var atName = MatchRegexp(`\bname: `)

// refusalsOf returns one table entry for each resource type of records and each name
// that breaks the rule.
func refusalsOf[T any](records map[resource.Type]T) []TableEntry {
	names := []string{"", "  ", " Tank", "Tank ", "Tank\t"}
	entries := make([]TableEntry, 0, len(records)*len(names))
	for _, t := range slices.Sorted(maps.Keys(records)) {
		for _, name := range names {
			entries = append(
				entries, Entry(fmt.Sprintf("%s %q", t, name), records[t], name),
			)
		}
	}
	return entries
}

var _ = Describe("Name rule", func() {
	It("Should cover each resource type of the Core", func(ctx SpecContext) {
		l := MustOpenContext(layer.Open(ctx, testutil.NewNode(ctx)))
		covered := slices.Concat(
			slices.Collect(maps.Keys(named)),
			slices.Collect(maps.Keys(written)),
			slices.Collect(maps.Keys(unruled)),
		)
		Expect(covered).To(ConsistOf(lo.Filter(
			resourceTypes(),
			func(t resource.Type, _ int) bool { return l.Resource.Provides(t) },
		)), "add a new type to one map of this file")
	})

	DescribeTable("Should refuse a bad name in the schema of the type",
		func(record func(name string) validated, name string) {
			Expect(record(name).Validate()).To(
				SatisfyAll(MatchError(validate.ErrValidation), MatchError(atName)),
			)
		},
		refusalsOf(named),
	)

	DescribeTable("Should take a good name in the schema of the type",
		func(record func(name string) validated) {
			// Other required fields are empty, so the record itself can be invalid.
			Expect(fmt.Sprint(record("Tank  1").Validate())).ToNot(atName)
		},
		entriesOf(named),
	)

	DescribeTable("Should refuse a bad name in the writer of the type",
		func(ctx SpecContext, create createFunc, name string) {
			n := testutil.NewNode(ctx)
			l := MustOpenContext(layer.Open(ctx, n))
			tx := DeferClose(n.DB.OpenTx())
			Expect(create(ctx, l, tx, name)).To(
				SatisfyAll(MatchError(validate.ErrValidation), MatchError(atName)),
			)
		},
		refusalsOf(written),
	)

	DescribeTable("Should take a good name in the writer of the type",
		func(ctx SpecContext, create createFunc) {
			n := testutil.NewNode(ctx)
			l := MustOpenContext(layer.Open(ctx, n))
			tx := DeferClose(n.DB.OpenTx())
			Expect(create(ctx, l, tx, "Tank  1")).To(Succeed())
		},
		entriesOf(written),
	)
})

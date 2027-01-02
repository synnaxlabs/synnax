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
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"image"
	"image/png"
	nethttp "net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	sectestutil "github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	policyversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	roleversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	oidctestutil "github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/auth/testutil"
	authv0 "github.com/synnaxlabs/synnax/pkg/service/auth/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	ethercatmaster "github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	ethercatslave "github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	groupv0 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	httpauth "github.com/synnaxlabs/synnax/pkg/service/http/auth"
	httpserver "github.com/synnaxlabs/synnax/pkg/service/http/server"
	httpv2 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v2"
	httpv3 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v3"
	httpv4 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v4"
	httpv5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	kafkav0 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v0"
	kafkav1 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v1"
	labjackdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	lineplotversions "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions"
	lineplotv0 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	logv0 "github.com/synnaxlabs/synnax/pkg/service/log/versions/v0"
	logixcontroller "github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	modbusserver "github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	svcnode "github.com/synnaxlabs/synnax/pkg/service/node"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	pagerdutyv1 "github.com/synnaxlabs/synnax/pkg/service/pagerduty/versions/v1"
	pagerdutyv2 "github.com/synnaxlabs/synnax/pkg/service/pagerduty/versions/v2"
	panelversions "github.com/synnaxlabs/synnax/pkg/service/panel/versions"
	panelv0 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	projectv0 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	schematicv0 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	tablev0 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	taskv0 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v0"
	taskv2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	taskv3 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v3"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	userv0 "github.com/synnaxlabs/synnax/pkg/service/user/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/crypto/bcrypt"
)

// markTaskChain marks the task migrations up to lastApplied as applied, as a Core of
// that release leaves the store.
func markTaskChain(ctx context.Context, db *gorp.DB, lastApplied string) {
	GinkgoHelper()
	chain := lo.Map(
		taskversions.NewMigrations(taskversions.MigrationsConfig{}),
		func(m gorp.Migration, _ int) string { return m.Key() },
	)
	Expect(chain).To(ContainElement(lastApplied))
	markApplied(ctx, db, "Task", chain[:slices.Index(chain, lastApplied)+1]...)
}

// markApplied marks the migrations of namespace with keys as applied.
func markApplied(ctx context.Context, db *gorp.DB, namespace string, keys ...string) {
	GinkgoHelper()
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		DB:        db,
		Namespace: namespace,
		Migrations: lo.Map(keys, func(key string, _ int) gorp.Migration {
			return migrate.New(
				key,
				func(context.Context, gorp.Tx, alamos.Instrumentation) error {
					return nil
				},
			)
		}),
	})).To(Succeed())
}

// forgetApplied records in db that the migration of namespace with key has not run.
func forgetApplied(ctx context.Context, db *gorp.DB, namespace, key string) {
	GinkgoHelper()
	applied := []byte("gorp.migration." + namespace)
	raw, closer := MustSucceed2(db.Get(applied))
	var keys []string
	Expect(json.Unmarshal(raw, &keys)).To(Succeed())
	Expect(closer.Close()).To(Succeed())
	Expect(keys).To(ContainElement(key))
	Expect(db.Set(ctx, applied, MustSucceed(json.Marshal(lo.Without(keys, key))))).
		To(Succeed())
}

// storeRetrievePolicy stores, on a store that has not opened a layer, a policy that
// lets a new role retrieve objects.
func storeRetrievePolicy(
	ctx context.Context,
	db *gorp.DB,
	objects ...resource.ID,
) policy.Key {
	GinkgoHelper()
	chainKeys := func(chain []gorp.Migration) []string {
		return lo.Map(chain, func(m gorp.Migration, _ int) string { return m.Key() })
	}
	markApplied(ctx, db, types.Name[role.Role](), chainKeys(roleversions.Migrations)...)
	markApplied(
		ctx,
		db,
		types.Name[policy.Policy](),
		chainKeys(policyversions.Migrations)...,
	)
	r := role.Role{Key: uuid.New(), Name: "Operator"}
	Expect(gorp.WrapWriter[role.Key, *role.Role](db).Set(ctx, &r)).To(Succeed())
	p := policy.Policy{
		Key:     uuid.New(),
		Name:    "Retrieve",
		Role:    r.Key,
		Objects: objects,
		Actions: []access.Action{access.ActionRetrieve},
	}
	Expect(gorp.WrapWriter[policy.Key, *policy.Policy](db).Set(ctx, &p)).To(Succeed())
	return p.Key
}

// policyObjects returns the objects of the policy stored under key.
func policyObjects(
	ctx context.Context,
	layer *service.Layer,
	db *gorp.DB,
	key policy.Key,
) []resource.ID {
	GinkgoHelper()
	var p policy.Policy
	Expect(layer.RBAC.Policy.NewRetrieve().
		Where(policy.MatchKeys(key)).
		Entry(&p).
		Exec(ctx, db)).To(Succeed())
	return p.Objects
}

// readConfigV4 returns an HTTP read config with one field, as Core v0.61 and v0.62
// export it.
func readConfigV4() map[string]any {
	return map[string]any{"endpoints": []any{map[string]any{
		"key":    "ep",
		"method": "GET",
		"path":   "/level",
		"fields": []any{map[string]any{
			"key":       "level",
			"pointer":   "/level",
			"data_type": "float64",
		}},
	}}}
}

// storeReadConfigV4 stores config as the HTTP read v4 config of key, as Core v0.61 and
// v0.62 leave it.
func storeReadConfigV4(
	ctx context.Context,
	db *gorp.DB,
	key uuid.UUID,
	config map[string]any,
) error {
	GinkgoHelper()
	markApplied(
		ctx,
		db,
		types.Name[httpv4.ReadConfig](),
		httpv3.Migration.Key(),
		httpv4.Migration.Key(),
		"v61_dangling_references",
	)
	b, err := json.Marshal(config)
	if err != nil {
		return err
	}
	var cfg httpv4.ReadConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return err
	}
	cfg.Key = key
	return gorp.WrapWriter[uuid.UUID, *httpv4.ReadConfig](db).Set(ctx, &cfg)
}

// createLegacyUser stores a user and its bcrypt password as a Core before 0.59 did.
func createLegacyUser(
	ctx context.Context,
	node testutil.Node,
	username, pwd string,
) userv0.User {
	GinkgoHelper()
	u := userv0.User{Key: uuid.New(), Username: username}
	hash := MustSucceed(bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.MinCost))
	Expect(gorp.WrapWriter[string, *ontology.Resource](node.DB).
		Set(ctx, &ontology.Resource{ID: u.ResourceID()})).To(Succeed())
	legacyDB := gorp.Wrap(node.DB.KV(), gorp.WithCodec(msgpack.Codec))
	Expect(gorp.WrapWriter[userv0.Key, *userv0.User](legacyDB).Set(ctx, &u)).
		To(Succeed())
	Expect(gorp.WrapWriter[string, *authv0.SecureCredentials](legacyDB).Set(
		ctx,
		&authv0.SecureCredentials{Username: username, Password: hash},
	)).To(Succeed())
	return u
}

var _ = Describe("Layer", func() {
	It("Should report the expiry of the Core's CA and listener certificates",
		func(ctx SpecContext) {
			certFS := xfs.NewMem()
			sectestutil.GenerateCerts(certFS)
			certsDir := MustSucceed(certFS.Sub(cert.DefaultLoaderConfig.CertsDir))
			n := testutil.NewNode(ctx)
			layer := MustOpenContext(svclayer.Open(ctx, n, service.LayerConfig{
				CA: MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: certFS})),
				Listeners: []certificate.Listener{{
					Address: "localhost:9090",
					Source: MustSucceed(
						file.NewSource(
							alamos.Instrumentation{},
							certsDir,
							"node.crt",
							"node.key",
						),
					),
				}},
			}))
			StartRun(layer.Run)
			prefix := svcnode.ResourceID(n.Identity.HostKey).String() + ":certificate:"
			Eventually(func(g Gomega) {
				var found []status.Status[any]
				g.Expect(layer.Status.NewRetrieve[any]().
					WherePrefix(prefix).
					Entries(&found).
					Exec(ctx, n.DB)).To(Succeed())
				g.Expect(lo.Map(found, func(s status.Status[any], _ int) string {
					return s.Name
				})).To(ConsistOf(
					HavePrefix("CA certificate "),
					Equal("Certificate of localhost:9090"),
				))
			}).Should(Succeed())
		})

	It("Should cap external channels at the license's limit", func(ctx SpecContext) {
		signer := svctestutil.NewSigner()
		lic := svctestutil.NewLicense()
		lic.Channels = 50
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(
			svclayer.Open(ctx, node, service.LayerConfig{
				License: license.ServiceConfig{
					Key:     signer.Sign(lic),
					Anchors: signer.Anchors,
				},
			}),
		)
		var existing []channel.Channel
		Expect(layer.Channel.NewRetrieve().Entries(&existing).Exec(ctx, node.DB)).
			To(Succeed())
		external := lo.CountBy(existing, func(ch channel.Channel) bool {
			return !layer.Channel.IsBuiltin(ch.Key()) && !ch.Virtual
		})
		newIndices := func(n int) []channel.Channel {
			return lo.Times(n, func(int) channel.Channel {
				return channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
				}
			})
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).
				CreateMany(ctx, new(newIndices(50-external)))
		})).To(Succeed())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).CreateMany(ctx, new(newIndices(1)))
		})).To(And(
			MatchError(license.ErrTooMany),
			MatchError(ContainSubstring("limit is 50 channels")),
		))
	})

	Describe("Over the license's channel limit", func() {
		var (
			node    testutil.Node
			layer   *service.Layer
			created []channel.Channel
			signer  svctestutil.Signer
			limit   uint32
		)
		BeforeEach(func(ctx SpecContext) {
			node = testutil.NewNode(ctx)
			unlimited := MustSucceed(svclayer.Open(ctx, node))
			created = lo.Times(5, func(int) channel.Channel {
				return channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
				}
			})
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return unlimited.Channel.NewWriter(tx).CreateMany(ctx, &created)
			})).To(Succeed())
			// The limit fits all but four of the created channels.
			limit = unlimited.Channel.CountLimited() - 4
			Expect(unlimited.Close(ctx)).To(Succeed())
			signer = svctestutil.NewSigner()
			lic := svctestutil.NewLicense()
			lic.Channels = limit
			layer = svclayer.Start(ctx, node, service.LayerConfig{
				License: license.ServiceConfig{
					Key:     signer.Sign(lic),
					Anchors: signer.Anchors,
				},
			})
		})

		limitStatus := func(ctx context.Context) []status.Status[any] {
			GinkgoHelper()
			var found []status.Status[any]
			Expect(layer.Status.NewRetrieve[any]().
				Where(status.Match(func(
					_ gorp.Context,
					_ status.Retrieve[any],
					s *status.Status[any],
				) (bool, error) {
					return s.Message == "Channels exceed the license limit", nil
				})).
				Entries(&found).
				Exec(ctx, node.DB)).To(Succeed())
			return found
		}

		It("Should raise a warning status at start", func(ctx SpecContext) {
			Expect(limitStatus(ctx)).To(ConsistOf(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Channels exceed the license limit"),
				HaveField(
					"Description",
					ContainSubstring(fmt.Sprintf("Limit is %d channels", limit)),
				),
			)))
		})

		It("Should delete the status when a license allows every channel",
			func(ctx SpecContext) {
				larger := svctestutil.NewLicense()
				larger.Iat++
				MustSucceed(layer.License.Activate(ctx, signer.Sign(larger)))
				Eventually(limitStatus).WithContext(ctx).Should(BeEmpty())
			})

		It("Should start and read every stored channel", func(ctx SpecContext) {
			var stored []channel.Channel
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchKeys(channel.KeysFromChannels(created)...)).
				Entries(&stored).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(channel.KeysFromChannels(stored)).
				To(ConsistOf(channel.KeysFromChannels(created)))
		})

		It("Should delete channels until the Core is under the limit",
			func(ctx SpecContext) {
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := layer.Impact.Apply(
						ctx,
						tx,
						channel.ResourceIDsFromKeys(channel.KeysFromChannels(created)),
						impact.ApplyOptions{},
					)
					return err
				})).To(Succeed())
				Expect(limitStatus(ctx)).To(BeEmpty())
				next := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Create(ctx, &next)
				})).To(Succeed())
			})

		It("Should refuse a new channel", func(ctx SpecContext) {
			next := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &next)
			})).To(MatchError(license.ErrTooMany))
		})
	})

	DescribeTable(
		"Should publish device resource changes on signal channels",
		func(
			ctx SpecContext,
			name string,
			create func(context.Context, gorp.Tx, *service.Layer) uuid.UUID,
			remove func(context.Context, gorp.Tx, *service.Layer, uuid.UUID) error,
		) {
			node := testutil.NewNode(ctx)
			layer := MustOpenContext(svclayer.Open(ctx, node))
			StartRun(layer.Run)
			openStreamer := func(
				name string,
			) confluence.Outlet[framer.StreamerResponse] {
				GinkgoHelper()
				var ch channel.Channel
				Expect(layer.Channel.NewRetrieve().
					Where(channel.MatchNames(name)).
					Entry(&ch).
					Exec(ctx, node.DB)).To(Succeed())
				Expect(ch.Virtual).To(BeTrue())
				Expect(layer.Channel.IsBuiltin(ch.Key())).To(BeTrue())
				streamer := MustSucceed(layer.Framer.NewStreamer(
					ctx,
					framer.StreamerConfig{
						Keys:        channel.Keys{ch.Key()},
						SendOpenAck: true,
					},
				))
				requests, responses := confluencetestutil.Attach(streamer, 2)
				sCtx, cancel := signal.WithCancel(ctx)
				shutdown := signal.NewHardShutdown(sCtx, cancel)
				streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				DeferCleanup(func() {
					requests.Close()
					confluence.Drain(responses)
					Expect(shutdown.Close()).To(Succeed())
				})
				Eventually(responses.Outlet(), 5*time.Second).Should(Receive())
				return responses
			}
			sets := openStreamer("sy_" + name + "_set")
			deletes := openStreamer("sy_" + name + "_delete")

			var key uuid.UUID
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				key = create(ctx, tx, layer)
				return nil
			})).To(Succeed())
			var res framer.StreamerResponse
			Eventually(sets.Outlet(), 5*time.Second).Should(Receive(&res))
			var written struct {
				Key uuid.UUID `json:"key"`
			}
			for sample := range SeriesAt(res.Frame, 0).Samples() {
				Expect(json.Unmarshal(sample, &written)).To(Succeed())
			}
			Expect(written.Key).To(Equal(key))

			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return remove(ctx, tx, layer, key)
			})).To(Succeed())
			Eventually(deletes.Outlet(), 5*time.Second).Should(Receive(&res))
			var removed []uuid.UUID
			for sample := range SeriesAt(res.Frame, 0).Samples() {
				removed = append(removed, uuid.UUID(sample))
			}
			Expect(removed).To(ContainElement(key))
		},
		Entry(
			"NI chassis",
			"ni_chassis",
			func(ctx context.Context, tx gorp.Tx, layer *service.Layer) uuid.UUID {
				GinkgoHelper()
				c := chassis.Chassis{
					Rack:         layer.Rack.EmbeddedKey,
					Name:         "PXIe-1071",
					ResourceName: "Mod1",
					Model:        "PXIe-1071",
				}
				Expect(layer.NI.Chassis.NewWriter(tx).Create(ctx, &c)).To(Succeed())
				return c.Key
			},
			func(
				ctx context.Context,
				tx gorp.Tx,
				layer *service.Layer,
				key uuid.UUID,
			) error {
				return layer.NI.Chassis.NewWriter(tx).Delete(ctx, key)
			},
		),
		Entry(
			"NI device",
			"ni_device",
			func(ctx context.Context, tx gorp.Tx, layer *service.Layer) uuid.UUID {
				GinkgoHelper()
				d := device.Device{
					Rack:         layer.Rack.EmbeddedKey,
					Name:         "PXI-6255",
					ResourceName: "Mod1",
					Model:        "PXI-6255",
				}
				Expect(layer.NI.Devices.NewWriter(tx).Create(ctx, &d)).To(Succeed())
				return d.Key
			},
			func(
				ctx context.Context,
				tx gorp.Tx,
				layer *service.Layer,
				key uuid.UUID,
			) error {
				return layer.NI.Devices.NewWriter(tx).Delete(ctx, key)
			},
		),
		Entry(
			"LabJack device",
			"labjack_device",
			func(ctx context.Context, tx gorp.Tx, layer *service.Layer) uuid.UUID {
				GinkgoHelper()
				d := labjackdevice.Device{
					Key:        uuid.New(),
					Rack:       layer.Rack.EmbeddedKey,
					Name:       "T7-0001",
					Serial:     470010001,
					Connection: labjackdevice.ConnectionUSB,
					Model:      labjackdevice.ModelT7,
				}
				Expect(gorp.NewCreate[labjackdevice.Key, *labjackdevice.Device]().
					Entry(&d).
					Exec(ctx, tx)).To(Succeed())
				return d.Key
			},
			func(
				ctx context.Context,
				tx gorp.Tx,
				layer *service.Layer,
				key uuid.UUID,
			) error {
				return gorp.NewDelete[labjackdevice.Key, *labjackdevice.Device]().
					Where(gorp.MatchKeys[labjackdevice.Key, *labjackdevice.Device](key)).
					Exec(ctx, tx)
			},
		),
		Entry(
			"EtherCAT master",
			"ethercat_master",
			func(ctx context.Context, tx gorp.Tx, layer *service.Layer) uuid.UUID {
				GinkgoHelper()
				m := ethercatmaster.Master{
					Key:       uuid.New(),
					Rack:      layer.Rack.EmbeddedKey,
					Name:      "EtherCAT eth0",
					Interface: "eth0",
				}
				Expect(gorp.NewCreate[ethercatmaster.Key, *ethercatmaster.Master]().
					Entry(&m).
					Exec(ctx, tx)).To(Succeed())
				return m.Key
			},
			func(
				ctx context.Context,
				tx gorp.Tx,
				layer *service.Layer,
				key uuid.UUID,
			) error {
				return gorp.NewDelete[ethercatmaster.Key, *ethercatmaster.Master]().
					Where(gorp.MatchKeys[ethercatmaster.Key, *ethercatmaster.Master](key)).
					Exec(ctx, tx)
			},
		),
		Entry(
			"EtherCAT slave",
			"ethercat_slave",
			func(ctx context.Context, tx gorp.Tx, layer *service.Layer) uuid.UUID {
				GinkgoHelper()
				m := ethercatmaster.Master{
					Key:       uuid.New(),
					Rack:      layer.Rack.EmbeddedKey,
					Name:      "EtherCAT eth1",
					Interface: "eth1",
				}
				Expect(gorp.NewCreate[ethercatmaster.Key, *ethercatmaster.Master]().
					Entry(&m).
					Exec(ctx, tx)).To(Succeed())
				s := ethercatslave.Slave{
					Key:         uuid.New(),
					Rack:        layer.Rack.EmbeddedKey,
					Name:        "EL3102",
					VendorID:    2,
					ProductCode: 0x0C1E3052,
					Master:      m.Key,
				}
				Expect(gorp.NewCreate[ethercatslave.Key, *ethercatslave.Slave]().
					Entry(&s).
					Exec(ctx, tx)).To(Succeed())
				return s.Key
			},
			func(
				ctx context.Context,
				tx gorp.Tx,
				layer *service.Layer,
				key uuid.UUID,
			) error {
				return gorp.NewDelete[ethercatslave.Key, *ethercatslave.Slave]().
					Where(gorp.MatchKeys[ethercatslave.Key, *ethercatslave.Slave](key)).
					Exec(ctx, tx)
			},
		),
	)

	Describe("Start", func() {
		It("Should stop the Driver and its tasks, then close the Layer", func(
			ctx SpecContext,
		) {
			layer := MustSucceed(svclayer.Open(ctx, testutil.NewNode(ctx)))
			lifetimes := lifetime.NewStack()
			serviceLife := layer.Start(ctx, lifetimes)
			Expect(layer.AwaitReady(ctx, lifetimes)).To(BeTrue())
			Expect(serviceLife.Err()).To(Succeed())
			Expect(lifetimes.Stop(ctx)).To(Succeed())
			Expect(lifetimes.Closed("driver")).To(BeTrue())
			Expect(lifetimes.Closed("service")).To(BeTrue())
			Expect(serviceLife.Err()).To(MatchError(context.Canceled))
		})

		It("Should report a Driver that fails", func(ctx SpecContext) {
			layer := MustSucceed(svclayer.Open(ctx, testutil.NewNode(ctx)))
			// A second run of the Driver fails.
			StartRun(layer.Driver.Run)()
			lifetimes := lifetime.NewStack()
			layer.Start(ctx, lifetimes)
			Eventually(lifetimes.Failed()).Should(BeClosed())
			Expect(lifetimes.Stop(ctx)).
				To(MatchError(ContainSubstring("driver: run called twice")))
		})
	})

	Describe("AwaitReady", func() {
		It("Should not report a Layer that never starts as ready", func(
			ctx SpecContext,
		) {
			layer := MustOpenContext(svclayer.Open(ctx, testutil.NewNode(ctx)))
			ended, cancel := context.WithCancel(ctx)
			cancel()
			Expect(layer.AwaitReady(ended, lifetime.NewStack())).To(BeFalse())
		})
	})

	Describe("Run", func() {
		It("Should run until its context ends", func(ctx SpecContext) {
			layer := MustOpenContext(svclayer.Open(ctx, testutil.NewNode(ctx)))
			StartRun(layer.Run)
		})
		It("Should return an error when called twice", func(ctx SpecContext) {
			layer := MustOpenContext(svclayer.Open(ctx, testutil.NewNode(ctx)))
			StartRun(layer.Run)
			Expect(layer.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})
		It("Should not close while Run runs", func(ctx SpecContext) {
			layer := MustOpenContext(svclayer.Open(ctx, testutil.NewNode(ctx)))
			stop := StartRun(layer.Run)
			Expect(layer.Close(ctx)).
				To(MatchError(ContainSubstring("close called while Run runs")))
			stop()
			Expect(layer.Close(ctx)).To(Succeed())
		})
		It("Should return an error when called after Close", func(ctx SpecContext) {
			layer := MustSucceed(svclayer.Open(ctx, testutil.NewNode(ctx)))
			Expect(layer.Close(ctx)).To(Succeed())
			Expect(layer.Run(ctx)).
				To(MatchError(ContainSubstring("run called after close")))
		})
		It("Should run the storage delete of a deleted channel", func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			layer := MustOpenContext(svclayer.Open(ctx, node))
			StartRun(layer.Run)
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			key := uint32(ch.Key())
			w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Types:    map[cesium.ChannelKey]telem.DataType{key: telem.TimestampT},
				Clock:    key,
				Start:    telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(
				key,
				telem.NewSeriesSecondsTSV(1, 2, 3),
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			live := SatisfyAll(HaveField("Key", key), HaveField("Deleted", BeFalse()))
			Expect(node.Storage.TS.Keys()).To(ContainElement(live))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(Succeed())
			Eventually(func(g Gomega) {
				g.Expect(node.Storage.TS.Keys()).ToNot(ContainElement(live))
				var pending []channel.PendingDrop
				g.Expect(gorp.BindValues(
					gorp.NewRetrieve[uuid.UUID, *channel.PendingDrop](),
					&pending,
				).
					Exec(ctx, node.DB)).To(Succeed())
				g.Expect(pending).To(BeEmpty())
			}).Should(Succeed())
		})
	})

	DescribeTable("Should refuse a framer writer on a channel that the Core publishes",
		func(ctx SpecContext, name string) {
			node := testutil.NewNode(ctx)
			layer := MustOpenContext(svclayer.Open(ctx, node))
			var ch channel.Channel
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchNames(name)).
				Entry(&ch).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(layer.Framer.NewStreamWriter(ctx, framer.WriterConfig{
				Keys:           channel.Keys{ch.Key()},
				Start:          telem.SecondTS,
				ControlSubject: testSubject,
			})).Error().To(MatchError(fmt.Sprintf(
				"channel %d holds changes that only the Core writes: validation error",
				ch.Key(),
			)))
		},
		Entry("of a table", "sy_range_set"),
		Entry("of an observable", "sy_control"),
	)

	It("Should delete a stored snapshot task", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		legacyDB := gorp.Wrap(node.DB.KV(), gorp.WithCodec(msgpack.Codec))
		stored := []taskv0.Task{
			{
				Key:      taskv0.Key(uint64(65537)<<32 | 1),
				Name:     "Snapshot",
				Type:     pagerduty.AlertTaskType,
				Config:   msgpack.EncodedJSON{"routing_key": "rk"},
				Snapshot: true,
			},
			{
				Key:    taskv0.Key(uint64(65537)<<32 | 2),
				Name:   "Live",
				Type:   pagerduty.AlertTaskType,
				Config: msgpack.EncodedJSON{"routing_key": "rk"},
			},
		}
		for _, t := range stored {
			Expect(gorp.WrapWriter[taskv0.Key, *taskv0.Task](legacyDB).Set(ctx, &t)).
				To(Succeed())
		}
		layer := MustOpenContext(svclayer.Open(ctx, node))
		Expect(layer.Task.NewRetrieve().
			Where(task.MatchNames("Snapshot")).
			Exists(ctx, node.DB)).To(BeFalse())
		Expect(layer.Task.NewRetrieve().
			Where(task.MatchNames("Live")).
			Exists(ctx, node.DB)).To(BeTrue())
	})

	// The snapshot gets no secret, because the task chain deletes it before the secret
	// step runs.
	DescribeTable(
		"Should move a stored PagerDuty routing key into a secret after the task chain",
		func(
			ctx SpecContext,
			lastApplied string,
			storeTask func(context.Context, *gorp.DB, uuid.UUID, string, bool) error,
		) {
			node := testutil.NewNode(ctx)
			db := node.DB
			markTaskChain(ctx, db, lastApplied)
			store := func(name string, snapshot bool) uuid.UUID {
				GinkgoHelper()
				key := uuid.New()
				Expect(storeTask(ctx, db, key, name, snapshot)).To(Succeed())
				Expect(gorp.WrapWriter[uuid.UUID, *pagerdutyv1.TaskConfig](db).Set(
					ctx,
					&pagerdutyv1.TaskConfig{Key: key, RoutingKey: "rk"},
				)).To(Succeed())
				return key
			}
			live := store("Live", false)
			snapshot := store("Snapshot", true)
			layer := MustOpenContext(svclayer.Open(ctx, node))
			var secrets []secret.Secret
			Expect(layer.Secret.NewRetrieve().Entries(&secrets).Exec(ctx, db)).
				To(Succeed())
			Expect(secrets).To(HaveLen(1))
			Expect(secrets[0].Base().Name).To(Equal("Live routing key"))
			key := secrets[0].Base().Key
			Expect(layer.Secret.Reveal(ctx, db, key)).
				To(Equal(map[secret.Key][]byte{key: []byte("rk")}))
			data := MustSucceed(layer.PagerDuty.Alert.Read(ctx, db, live))
			Expect(data).To(HaveKeyWithValue("routing_key", key.String()))
			var upgraded task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(live)).
				Entry(&upgraded).
				Exec(ctx, db)).To(Succeed())
			Expect(upgraded.ConfigHash).
				To(Equal(MustSucceed(layer.PagerDuty.Alert.Hash(ctx, db, live))))
			for _, k := range []uuid.UUID{live, snapshot} {
				Expect(db.Get(pagerdutyv2.PlainRoutingKeyKVKey(k))).Error().
					To(MatchError(query.ErrNotFound))
			}
		},
		Entry(
			"from Core v0.60, which stored task v2",
			"v60_require_name",
			func(
				ctx context.Context,
				db *gorp.DB,
				key uuid.UUID,
				name string,
				snapshot bool,
			) error {
				return gorp.WrapWriter[taskv2.Key, *taskv2.Task](
					db,
				).Set(ctx, &taskv2.Task{
					Key:      key,
					Name:     name,
					Type:     pagerduty.AlertTaskType,
					Snapshot: snapshot,
				})
			},
		),
		Entry(
			"from Core v0.61, which stored task v3",
			"v61_task_range",
			func(
				ctx context.Context,
				db *gorp.DB,
				key uuid.UUID,
				name string,
				snapshot bool,
			) error {
				t := taskv3.Task{
					Key:      key,
					Name:     name,
					Type:     pagerduty.AlertTaskType,
					Snapshot: snapshot,
				}
				if snapshot {
					t.Range = new(uuid.New())
				}
				return gorp.WrapWriter[taskv3.Key, *taskv3.Task](db).Set(ctx, &t)
			},
		),
	)

	// The snapshot gets no ICD, because the task chain deletes it and its config before
	// the ICD step runs.
	DescribeTable(
		"Should move the records of a stored Kafka read config into an ICD",
		func(
			ctx SpecContext,
			lastApplied string,
			storeTask func(context.Context, *gorp.DB, uuid.UUID, string, bool) error,
			snapshotStored bool,
		) {
			node := testutil.NewNode(ctx)
			db := node.DB
			markTaskChain(ctx, db, lastApplied)
			store := func(name string, snapshot bool) uuid.UUID {
				GinkgoHelper()
				key := uuid.New()
				Expect(storeTask(ctx, db, key, name, snapshot)).To(Succeed())
				Expect(gorp.WrapWriter[uuid.UUID, *kafkav0.ReadConfig](db).Set(
					ctx,
					&kafkav0.ReadConfig{
						Key:   key,
						Topic: "plant",
						Records: []kafkav0.ReadRecord{{
							Key:       "r1",
							RecordKey: "pump",
							Fields: []kafkav0.ReadField{{
								Key:      "level",
								Name:     "level",
								Pointer:  "/level",
								DataType: telem.Float64T,
							}},
						}},
					},
				)).To(Succeed())
				return key
			}
			live := store("Live", false)
			var snapshot uuid.UUID
			if snapshotStored {
				snapshot = store("Snapshot", true)
			}
			layer := MustOpenContext(svclayer.Open(ctx, node))
			var icds []icd.ICD
			Expect(layer.ICD.NewRetrieve().Entries(&icds).Exec(ctx, db)).To(Succeed())
			Expect(icds).To(HaveLen(1))
			Expect(icds[0].Name).To(Equal("Live"))
			var cfg kafka.ReadConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *kafka.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *kafka.ReadConfig](live)), &cfg).
				Exec(ctx, db)).To(Succeed())
			Expect(cfg.Inline).To(BeNil())
			Expect(cfg.Topics).To(HaveLen(1))
			Expect(cfg.Topics[0].Name).To(Equal("plant"))
			Expect(cfg.Topics[0].Records).To(HaveLen(1))
			Expect(cfg.Topics[0].Records[0].ICD).To(Equal(icds[0].Key))
			var upgraded task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(live)).
				Entry(&upgraded).
				Exec(ctx, db)).To(Succeed())
			Expect(upgraded.ConfigHash).
				To(Equal(MustSucceed(layer.Kafka.Read.Hash(ctx, db, live))))
			if snapshotStored {
				Expect(gorp.NewRetrieve[uuid.UUID, *kafka.ReadConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *kafka.ReadConfig](snapshot)).
					Exists(ctx, db)).To(BeFalse())
			}
			for _, k := range []uuid.UUID{live, snapshot} {
				Expect(db.Get(kafkav1.StagedRecordsKVKey(k))).Error().
					To(MatchError(query.ErrNotFound))
			}
		},
		Entry(
			"from Core v0.61, which stored task v3 and snapshots",
			"v61_task_range",
			func(
				ctx context.Context,
				db *gorp.DB,
				key uuid.UUID,
				name string,
				snapshot bool,
			) error {
				t := taskv3.Task{
					Key:      key,
					Name:     name,
					Type:     kafka.ReadTaskType,
					Snapshot: snapshot,
				}
				if snapshot {
					t.Range = new(uuid.New())
				}
				return gorp.WrapWriter[taskv3.Key, *taskv3.Task](db).Set(ctx, &t)
			},
			true,
		),
		Entry(
			"from Core v0.62, which stored task v4",
			"v62_task_drop_snapshot",
			func(
				ctx context.Context,
				db *gorp.DB,
				key uuid.UUID,
				name string,
				_ bool,
			) error {
				return gorp.WrapWriter[taskv4.Key, *taskv4.Task](db).Set(
					ctx,
					&taskv4.Task{Key: key, Name: name, Type: kafka.ReadTaskType},
				)
			},
			false,
		),
	)

	DescribeTable(
		"Should move the fields of a stored or imported HTTP read config into an ICD",
		func(
			ctx SpecContext,
			lastApplied string,
			version imex.Version,
			config map[string]any,
			store func(context.Context, *gorp.DB, uuid.UUID, map[string]any) error,
		) {
			node := testutil.NewNode(ctx)
			db := node.DB
			markTaskChain(ctx, db, lastApplied)
			key := uuid.New()
			Expect(store(ctx, db, key, config)).To(Succeed())
			layer := MustOpenContext(svclayer.Open(ctx, node))
			Expect(db.Get(taskv3.QuarantineKVKey(key))).Error().
				To(MatchError(query.ErrNotFound))
			Expect(db.Get(httpv5.StagedFieldsKVKey(key))).Error().
				To(MatchError(query.ErrNotFound))
			read := func(key uuid.UUID) http.ReadEndpoint {
				GinkgoHelper()
				var cfg http.ReadConfig
				Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *http.ReadConfig]().
					Where(gorp.MatchKeys[uuid.UUID, *http.ReadConfig](key)), &cfg).
					Exec(ctx, db)).To(Succeed())
				Expect(cfg.Endpoints).To(HaveLen(1))
				ep := cfg.Endpoints[0]
				Expect(ep.Messages).To(HaveLen(1))
				Expect(ep.Request).ToNot(BeNil())
				return ep
			}
			ep := read(key)
			var ic icd.ICD
			Expect(layer.ICD.NewRetrieve().
				Where(icd.MatchKeys(*ep.ICD)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			Expect(ic.Name).To(Equal("Tank farm"))
			Expect(ic.Messages).To(HaveLen(2))
			request, reply := ic.Messages[0], ic.Messages[1]
			Expect(request.Name).To(Equal("GET /level"))
			Expect(request.HTTP).ToNot(BeNil())
			Expect(string(request.HTTP.Method)).To(Equal("GET"))
			Expect(request.HTTP.Path).To(Equal("/level"))
			Expect(request.Replies).To(Equal([]icd.MessageKey{reply.Key}))
			Expect(reply.Name).To(Equal("GET /level response"))
			Expect(reply.HTTP).To(BeNil())
			Expect(ep.Request.Message).To(Equal(request.Key))
			Expect(ep.Messages[0].Message).To(Equal(reply.Key))
			var upgraded task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&upgraded).
				Exec(ctx, db)).To(Succeed())
			Expect(upgraded.ConfigHash).
				To(Equal(MustSucceed(layer.HTTP.Read.Hash(ctx, db, key))))
			By("Importing an export of the config")
			var env imex.Envelope
			Expect(json.Unmarshal(MustSucceed(json.Marshal(lo.Assign(
				map[string]any{
					"version": version,
					"type":    "http_read",
					"name":    "Tank farm",
				},
				config,
			))), &env)).To(Succeed())
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = layer.ImEx.Import(
					ctx, tx, env, imex.ImportOptions{RenameIfTaken: true},
				)
				return err
			})).To(Succeed())
			read(uuid.MustParse(id.Key))
		},
		Entry(
			"from Core v0.56, which stored the config in task v2",
			"v56_task_uuid_key",
			imex.Version(0),
			map[string]any{"endpoints": []any{map[string]any{
				"key":    "ep",
				"method": "GET",
				"path":   "/level",
				"fields": []any{map[string]any{
					"enabled":  true,
					"key":      "level",
					"pointer":  "/level",
					"dataType": "float64",
				}},
			}}},
			func(
				ctx context.Context,
				db *gorp.DB,
				key uuid.UUID,
				config map[string]any,
			) error {
				return gorp.WrapWriter[taskv2.Key, *taskv2.Task](
					db,
				).Set(ctx, &taskv2.Task{
					Key:    key,
					Name:   "Tank farm",
					Type:   "http_read",
					Config: config,
				})
			},
		),
		Entry(
			"from Core v0.61, which stored task v3 and HTTP read v4",
			"v61_task_range",
			imex.Version(4),
			readConfigV4(),
			func(
				ctx context.Context,
				db *gorp.DB,
				key uuid.UUID,
				config map[string]any,
			) error {
				GinkgoHelper()
				if err := gorp.WrapWriter[taskv3.Key, *taskv3.Task](db).Set(
					ctx,
					&taskv3.Task{Key: key, Name: "Tank farm", Type: "http_read"},
				); err != nil {
					return err
				}
				return storeReadConfigV4(ctx, db, key, config)
			},
		),
		Entry(
			"from Core v0.62, which stored task v4 and HTTP read v4",
			"v62_task_drop_snapshot",
			imex.Version(4),
			readConfigV4(),
			func(
				ctx context.Context,
				db *gorp.DB,
				key uuid.UUID,
				config map[string]any,
			) error {
				GinkgoHelper()
				if err := gorp.WrapWriter[taskv4.Key, *taskv4.Task](db).Set(
					ctx,
					&taskv4.Task{Key: key, Name: "Tank farm", Type: "http_read"},
				); err != nil {
					return err
				}
				return storeReadConfigV4(ctx, db, key, config)
			},
		),
	)

	It("Should quarantine a v0.56 HTTP read task whose endpoint uses TRACE",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			db := node.DB
			markTaskChain(ctx, db, "v56_task_uuid_key")
			key := uuid.New()
			config := map[string]any{"endpoints": []any{map[string]any{
				"key":    "ep",
				"method": "TRACE",
				"path":   "/level",
			}}}
			Expect(gorp.WrapWriter[taskv2.Key, *taskv2.Task](db).Set(ctx, &taskv2.Task{
				Key:    key,
				Name:   "Tank farm",
				Type:   "http_read",
				Config: config,
			})).To(Succeed())
			layer := MustOpenContext(svclayer.Open(ctx, node))
			_, closer := MustSucceed2(db.Get(taskv3.QuarantineKVKey(key)))
			Expect(closer.Close()).To(Succeed())
			By("Refusing an import of the config")
			var env imex.Envelope
			Expect(json.Unmarshal(MustSucceed(json.Marshal(lo.Assign(
				map[string]any{"version": 0, "type": "http_read", "name": "Tank farm"},
				config,
			))), &env)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.ImEx.Import(ctx, tx, env, imex.ImportOptions{})
				return err
			})).To(MatchError(validate.ErrValidation))
		},
	)

	It("Should quarantine a v0.62 HTTP read endpoint that uses TRACE",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			db := node.DB
			markTaskChain(ctx, db, "v62_task_drop_snapshot")
			key := uuid.New()
			config := map[string]any{"endpoints": []any{
				map[string]any{
					"key":    "ep",
					"method": "GET",
					"path":   "/level",
					"fields": []any{map[string]any{
						"key":       "level",
						"pointer":   "/level",
						"data_type": "float64",
					}},
				},
				map[string]any{"key": "echo", "method": "TRACE", "path": "/echo"},
			}}
			Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](db).Set(
				ctx,
				&taskv4.Task{Key: key, Name: "Tank farm", Type: "http_read"},
			)).To(Succeed())
			Expect(storeReadConfigV4(ctx, db, key, config)).To(Succeed())
			MustOpenContext(svclayer.Open(ctx, node))
			var cfg http.ReadConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *http.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *http.ReadConfig](key)), &cfg).
				Exec(ctx, db)).To(Succeed())
			Expect(cfg.Endpoints).To(HaveLen(1))
			Expect(cfg.Endpoints[0].Messages).To(HaveLen(1))
			b, closer := MustSucceed2(
				db.Get(httpv5.QuarantinedReadEndpointsKVKey(key)),
			)
			var staged []httpv4.ReadEndpoint
			Expect(json.Unmarshal(b, &staged)).To(Succeed())
			Expect(closer.Close()).To(Succeed())
			Expect(staged).To(HaveLen(1))
			Expect(staged[0].Key).To(Equal("echo"))
		},
	)

	DescribeTable(
		"Should move the channel and fields of a stored HTTP write config into an ICD",
		func(
			ctx SpecContext,
			lastApplied string,
			store func(context.Context, *gorp.DB, uuid.UUID) error,
			refusal string,
		) {
			node := testutil.NewNode(ctx)
			db := node.DB
			markTaskChain(ctx, db, lastApplied)
			key := uuid.New()
			Expect(store(ctx, db, key)).To(Succeed())
			layer := MustOpenContext(svclayer.Open(ctx, node))
			Expect(db.Get(httpv5.StagedWriteFieldsKVKey(key))).Error().
				To(MatchError(query.ErrNotFound))
			var cfg http.WriteConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *http.WriteConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *http.WriteConfig](key)), &cfg).
				Exec(ctx, db)).To(Succeed())
			Expect(cfg.Endpoints).To(HaveLen(1))
			ep := cfg.Endpoints[0]
			var ic icd.ICD
			Expect(layer.ICD.NewRetrieve().
				Where(icd.MatchKeys(*ep.ICD)).
				Entry(&ic).
				Exec(ctx, db)).To(Succeed())
			Expect(ic.Name).To(Equal("Valves"))
			Expect(ic.Messages).To(HaveLen(1))
			Expect(ic.Messages[0].Name).To(Equal("PUT /setpoint"))
			Expect(ep.Message.Message).To(Equal(ic.Messages[0].Key))
			var upgraded task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&upgraded).
				Exec(ctx, db)).To(Succeed())
			Expect(upgraded.ConfigHash).
				To(Equal(MustSucceed(layer.HTTP.Write.Hash(ctx, db, key))))
			By("Checking the migrated config on its next save")
			stored := MustSucceed(layer.HTTP.Write.Read(ctx, db, key))
			saved := Expect(layer.HTTP.Write.Prepare(ctx, db, key, "Valves", stored))
			if refusal == "" {
				saved.Error().ToNot(HaveOccurred())
			} else {
				saved.Error().To(MatchError(refusal))
			}
		},
		Entry(
			"from Core v0.61, which stored task v3 and HTTP write v2",
			"v61_task_range",
			func(ctx context.Context, db *gorp.DB, key uuid.UUID) error {
				if err := gorp.WrapWriter[taskv3.Key, *taskv3.Task](db).Set(
					ctx,
					&taskv3.Task{Key: key, Name: "Valves", Type: "http_write"},
				); err != nil {
					return err
				}
				return gorp.WrapWriter[uuid.UUID, *httpv2.WriteConfig](db).Set(
					ctx,
					&httpv2.WriteConfig{Key: key, Endpoints: []httpv2.WriteEndpoint{
						{
							Key:    "sp",
							Method: httpv2.MethodPut,
							Path:   "/setpoint",
							Channel: httpv2.ChannelField{
								Pointer:  "/value",
								JSONType: "number",
								DataType: "float64",
							},
						},
					}},
				)
			},
			"",
		),
		Entry(
			"from Core v0.62, which stored task v4 and HTTP write v4",
			"v62_task_drop_snapshot",
			func(ctx context.Context, db *gorp.DB, key uuid.UUID) error {
				if err := gorp.WrapWriter[taskv4.Key, *taskv4.Task](db).Set(
					ctx,
					&taskv4.Task{Key: key, Name: "Valves", Type: "http_write"},
				); err != nil {
					return err
				}
				return gorp.WrapWriter[uuid.UUID, *httpv4.WriteConfig](db).Set(
					ctx,
					&httpv4.WriteConfig{Key: key, Endpoints: []httpv4.WriteEndpoint{
						{
							Key:    "sp",
							Method: httpv4.MethodPut,
							Path:   "/setpoint",
							Channel: httpv4.ChannelField{
								Pointer:  "/value",
								JSONType: "number",
								DataType: "float64",
							},
						},
					}},
				)
			},
			"",
		),
		// The lifted message of these does not build: its empty channel pointer
		// overlaps the pointer of its field. A user save refuses it, but every stored
		// task migrates.
		Entry(
			"from Core v0.62, with a channel pointer that overlaps a field",
			"v62_task_drop_snapshot",
			func(ctx context.Context, db *gorp.DB, key uuid.UUID) error {
				if err := gorp.WrapWriter[taskv4.Key, *taskv4.Task](db).Set(
					ctx,
					&taskv4.Task{Key: key, Name: "Valves", Type: "http_write"},
				); err != nil {
					return err
				}
				return gorp.WrapWriter[uuid.UUID, *httpv4.WriteConfig](db).Set(
					ctx,
					&httpv4.WriteConfig{Key: key, Endpoints: []httpv4.WriteEndpoint{
						{
							Key:    "sp",
							Method: httpv4.MethodPut,
							Path:   "/setpoint",
							Channel: httpv4.ChannelField{
								Pointer:  "",
								JSONType: "number",
								DataType: "float64",
							},
							Fields: []httpv4.WriteField{{
								Variant: httpv4.StaticWriteField{
									BaseWriteField: httpv4.BaseWriteField{
										Key:     "u",
										Pointer: "/unit",
									},
									JSONType: "string",
									Value:    "psi",
								},
							}},
						},
					}},
				)
			},
			`endpoints.0.message.message: message PUT /setpoint: field value "" and `+
				`field unit "/unit" overlap: validation error`,
		),
		Entry(
			"from Core v0.56, which stored the config in the task, with a channel "+
				"pointer that overlaps a field",
			"v56_task_uuid_key",
			func(ctx context.Context, db *gorp.DB, key uuid.UUID) error {
				return gorp.WrapWriter[taskv2.Key, *taskv2.Task](db).Set(
					ctx,
					&taskv2.Task{
						Key:  key,
						Name: "Valves",
						Type: "http_write",
						Config: msgpack.EncodedJSON{"endpoints": []any{map[string]any{
							"enabled": true,
							"key":     "sp",
							"method":  "PUT",
							"path":    "/setpoint",
							"channel": map[string]any{
								"pointer":  "",
								"jsonType": "number",
								"dataType": "float64",
							},
							"fields": []any{map[string]any{
								"type":     "static",
								"key":      "u",
								"pointer":  "/unit",
								"jsonType": "string",
								"value":    "psi",
							}},
						}}},
					},
				)
			},
			`endpoints.0.message.message: message PUT /setpoint: field value "" and `+
				`field unit "/unit" overlap: validation error`,
		),
	)

	It("Should refuse the login of a disabled user", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		l := MustOpenContext(svclayer.Open(ctx, node))
		creds := auth.Credentials{Username: "alice", Password: "synnax-password"}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			u, err := l.User.NewWriter(tx).Create(ctx, user.User{
				Name:     "alice",
				Role:     l.RBAC.Builtin.ViewerKey,
				Disabled: true,
			})
			if err != nil {
				return err
			}
			hash, err := l.Password.Hash(ctx, creds.Password)
			if err != nil {
				return err
			}
			return l.Password.NewWriter(tx).
				Set(ctx, u.ResourceID(), creds.Username, hash)
		})).To(Succeed())
		Expect(l.Auth.LogIn(ctx, auth.Proof{
			Variant: auth.PasswordProof{Credentials: creds},
		})).Error().To(HaveWireType("sy.auth.user_disabled"))
	})
	Describe("Generated root password", func() {
		var (
			node testutil.Node
			file string
		)
		BeforeEach(func(ctx SpecContext) {
			node = testutil.NewNode(ctx)
			file = filepath.Join(GinkgoT().TempDir(), "data", "root-password")
		})
		open := func(ctx SpecContext) *service.Layer {
			GinkgoHelper()
			return MustSucceed(svclayer.Open(ctx, node, service.LayerConfig{
				RootCredentials:  auth.Credentials{Username: "root"},
				RootPasswordFile: file,
			}))
		}
		logIn := func(ctx SpecContext, l *service.Layer, pwd string) error {
			GinkgoHelper()
			_, _, err := l.Auth.LogIn(ctx, auth.Proof{
				Variant: auth.PasswordProof{
					Credentials: auth.Credentials{Username: "root", Password: pwd},
				},
			})
			return err
		}
		It("Should write a new password that logs in", func(ctx SpecContext) {
			l := open(ctx)
			pwd := string(MustSucceed(os.ReadFile(filepath.Clean(file))))
			Expect(len(pwd)).To(BeNumerically(">=", 26))
			Expect(logIn(ctx, l, pwd)).To(Succeed())
			Expect(l.RootPasswordGenerated).To(BeTrue())
			Expect(l.Close(ctx)).To(Succeed())
		})
		It("Should keep the password on a later start and not rewrite the file", func(
			ctx SpecContext,
		) {
			Expect(open(ctx).Close(ctx)).To(Succeed())
			pwd := MustSucceed(os.ReadFile(filepath.Clean(file)))
			Expect(os.Remove(file)).To(Succeed())
			l := open(ctx)
			Expect(l.RootPasswordGenerated).To(BeFalse())
			Expect(file).ToNot(BeAnExistingFile())
			Expect(logIn(ctx, l, string(pwd))).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
		})
		It("Should keep the password when the username changes case", func(
			ctx SpecContext,
		) {
			Expect(open(ctx).Close(ctx)).To(Succeed())
			pwd := MustSucceed(os.ReadFile(filepath.Clean(file)))
			Expect(os.Remove(file)).To(Succeed())
			l := MustSucceed(svclayer.Open(ctx, node, service.LayerConfig{
				RootCredentials:  auth.Credentials{Username: "ROOT"},
				RootPasswordFile: file,
			}))
			Expect(file).ToNot(BeAnExistingFile())
			Expect(logIn(ctx, l, string(pwd))).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
		})
		It("Should generate a password for a new root username", func(
			ctx SpecContext,
		) {
			Expect(open(ctx).Close(ctx)).To(Succeed())
			first := MustSucceed(os.ReadFile(filepath.Clean(file)))
			l := MustSucceed(svclayer.Open(ctx, node, service.LayerConfig{
				RootCredentials:  auth.Credentials{Username: "admin"},
				RootPasswordFile: file,
			}))
			second := string(MustSucceed(os.ReadFile(filepath.Clean(file))))
			Expect(second).ToNot(Equal(string(first)))
			MustSucceed2(l.Auth.LogIn(ctx, auth.Proof{
				Variant: auth.PasswordProof{
					Credentials: auth.Credentials{Username: "admin", Password: second},
				},
			}))
			Expect(l.Close(ctx)).To(Succeed())
		})
		It("Should report the password when there is no file", func(
			ctx SpecContext,
		) {
			var reported []string
			l := MustSucceed(svclayer.Open(ctx, node, service.LayerConfig{
				RootCredentials: auth.Credentials{Username: "root"},
				ReportRootPassword: func(pwd string) error {
					reported = append(reported, pwd)
					return nil
				},
			}))
			Expect(reported).To(HaveLen(1))
			Expect(reported[0]).To(MatchRegexp(`^[A-Z2-7]{26}$`))
			Expect(logIn(ctx, l, reported[0])).To(Succeed())
			Expect(l.Close(ctx)).To(Succeed())
		})
		It("Should fail to open when the report fails", func(ctx SpecContext) {
			errReport := errors.New("stderr closed")
			Expect(svclayer.Open(ctx, node, service.LayerConfig{
				RootCredentials:    auth.Credentials{Username: "root"},
				ReportRootPassword: func(string) error { return errReport },
			})).Error().To(MatchError(errReport))
		})
		It("Should not store the root user when the start stops at the report", func(
			ctx SpecContext,
		) {
			startCtx, stop := context.WithCancel(ctx)
			defer stop()
			Expect(svclayer.Open(startCtx, node, service.LayerConfig{
				RootCredentials: auth.Credentials{Username: "root"},
				ReportRootPassword: func(string) error {
					stop()
					return nil
				},
			})).Error().To(MatchError("context canceled"))
			l := open(ctx)
			Expect(l.RootPasswordGenerated).To(BeTrue())
			Expect(l.Close(ctx)).To(Succeed())
		})
		It("Should require the file when no password is given", func(
			ctx SpecContext,
		) {
			Expect(svclayer.Open(ctx, node, service.LayerConfig{
				RootCredentials: auth.Credentials{Username: "root"},
			})).Error().To(MatchError(ContainSubstring("root_password_file")))
		})
	})

	Describe("First setup", func() {
		var (
			node testutil.Node
			cfg  service.LayerConfig
		)
		BeforeEach(func(ctx SpecContext) {
			node = testutil.NewNode(ctx)
			cfg = service.LayerConfig{
				RootCredentials:  auth.Credentials{Username: "root"},
				RootPasswordFile: filepath.Join(GinkgoT().TempDir(), "root-password"),
			}
		})
		// report opens a layer, and returns the first report of its setup, or nil when
		// nothing is left.
		report := func(ctx SpecContext) *installation.Setup {
			GinkgoHelper()
			l := MustOpenContext(svclayer.Open(ctx, node, cfg))
			watched, stop := context.WithCancel(ctx)
			defer stop()
			var left *installation.Setup
			Expect(l.Setup.Watch(watched, func(s *installation.Setup) {
				left = s
				stop()
			})).To(Succeed())
			return left
		}
		It("Should be left while the generated password logs in", func(
			ctx SpecContext,
		) {
			Expect(report(ctx)).To(Equal(&installation.Setup{Username: "root"}))
		})
		It("Should not be left with a password in the start settings", func(
			ctx SpecContext,
		) {
			const plaintext = "synnax-password"
			cfg.RootCredentials.Password = plaintext
			Expect(os.WriteFile(cfg.RootPasswordFile, []byte(plaintext), 0o600)).
				To(Succeed())
			Expect(report(ctx)).To(BeNil())
		})
		It("Should not be left when no person can log in with a password", func(
			ctx SpecContext,
		) {
			cfg.AuthMethods = []auth.Method{auth.MethodAPIKey}
			Expect(report(ctx)).To(BeNil())
			Expect(cfg.RootPasswordFile).To(BeAnExistingFile())
		})
	})

	Describe("Root password rotation log", func() {
		var (
			node testutil.Node
			ins  alamos.Instrumentation
			logs *observer.ObservedLogs
		)
		BeforeEach(func(ctx SpecContext) {
			node = testutil.NewNode(ctx)
			var core zapcore.Core
			core, logs = observer.New(zapcore.InfoLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			ins = alamos.New("service", alamos.WithLogger(logger))
		})
		open := func(ctx SpecContext, pwd string) {
			GinkgoHelper()
			l := MustSucceed(svclayer.Open(ctx, node, service.LayerConfig{
				Instrumentation:  ins,
				RootCredentials:  auth.Credentials{Username: "root", Password: pwd},
				RootPasswordFile: filepath.Join(GinkgoT().TempDir(), "root-password"),
			}))
			Expect(l.Close(ctx)).To(Succeed())
		}
		rotations := func() int {
			return logs.FilterMessageSnippet("rotated root user password").Len()
		}
		It("Should not log a rotation for a generated password", func(ctx SpecContext) {
			open(ctx, "")
			Expect(rotations()).To(BeZero())
		})
		It("Should not log a rotation for the first configured password", func(
			ctx SpecContext,
		) {
			open(ctx, "first-password-1")
			Expect(rotations()).To(BeZero())
		})
		It("Should log a rotation when the configured password changes", func(
			ctx SpecContext,
		) {
			open(ctx, "first-password-1")
			open(ctx, "second-password-2")
			Expect(rotations()).To(Equal(1))
		})
	})

	Describe("Root password limits", func() {
		open := func(ctx context.Context, node testutil.Node, pwd string) error {
			l, err := svclayer.Open(ctx, node, service.LayerConfig{
				RootCredentials: auth.Credentials{Username: "root", Password: pwd},
			})
			if err != nil {
				return err
			}
			return l.Close(ctx)
		}
		It("Should not open a new Core with a short password", func(ctx SpecContext) {
			Expect(open(ctx, testutil.NewNode(ctx), "short")).To(MatchError(
				ContainSubstring("set the password of the root user: " +
					"password: must be at least 15 characters"),
			))
		})
		It("Should open with a short password that is already stored", func(
			ctx SpecContext,
		) {
			node := testutil.NewNode(ctx)
			createLegacyUser(ctx, node, "root", "short")
			// the first open stores the password again with the current hash
			Expect(open(ctx, node, "short")).To(Succeed())
			Expect(open(ctx, node, "short")).To(Succeed())
		})
		It("Should open with a common password that is already stored", func(
			ctx SpecContext,
		) {
			node := testutil.NewNode(ctx)
			createLegacyUser(ctx, node, "root", "manchesterunited")
			Expect(open(ctx, node, "manchesterunited")).To(Succeed())
			Expect(open(ctx, node, "passwordpassword")).
				To(MatchError(ContainSubstring("password: is too common")))
		})
		It("Should not open when a short password replaces the stored one", func(
			ctx SpecContext,
		) {
			node := testutil.NewNode(ctx)
			createLegacyUser(ctx, node, "root", "short")
			Expect(open(ctx, node, "brief")).
				To(MatchError(ContainSubstring("must be at least 15 characters")))
			Expect(open(ctx, node, "short")).To(Succeed())
		})
	})

	Describe("Shared root password warning", func() {
		var (
			node testutil.Node
			logs *observer.ObservedLogs
		)
		BeforeEach(func(ctx SpecContext) { node = testutil.NewNode(ctx) })
		open := func(ctx SpecContext, pwd string) {
			GinkgoHelper()
			var core zapcore.Core
			core, logs = observer.New(zapcore.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			l := MustSucceed(svclayer.Open(ctx, node, service.LayerConfig{
				Instrumentation:  alamos.New("service", alamos.WithLogger(logger)),
				RootCredentials:  auth.Credentials{Username: "root", Password: pwd},
				RootPasswordFile: filepath.Join(GinkgoT().TempDir(), "root-password"),
			}))
			Expect(l.Close(ctx)).To(Succeed())
		}
		warned := func(msg string) bool {
			return logs.FilterMessageSnippet(msg).Len() == 1
		}
		It("Should warn when the start settings give seldon", func(ctx SpecContext) {
			createLegacyUser(ctx, node, "root", "seldon")
			open(ctx, "seldon")
			Expect(warned("in the start settings is the old shared default")).
				To(BeTrue())
		})
		It("Should warn when the stored password is seldon", func(ctx SpecContext) {
			createLegacyUser(ctx, node, "root", "seldon")
			open(ctx, "")
			Expect(warned("root password is the old shared default")).To(BeTrue())
		})
		It("Should not warn for another password", func(ctx SpecContext) {
			open(ctx, "first-password-1")
			open(ctx, "")
			Expect(logs.FilterMessageSnippet("shared default").Len()).To(BeZero())
		})
		It("Should not warn for a generated password", func(ctx SpecContext) {
			open(ctx, "")
			Expect(logs.FilterMessageSnippet("shared default").Len()).To(BeZero())
		})
	})

	It(
		"Should end root sessions only when the root password changes",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			open := func(pwd string) *service.Layer {
				GinkgoHelper()
				return MustSucceed(svclayer.Open(ctx, node, service.LayerConfig{
					RootCredentials: auth.Credentials{Username: "root", Password: pwd},
				}))
			}
			first := open("first-password-1")
			_, token := MustSucceed2(first.Auth.LogIn(ctx, auth.Proof{
				Variant: auth.PasswordProof{
					Credentials: auth.Credentials{
						Username: "root",
						Password: "first-password-1",
					},
				},
			}))
			Expect(first.Close(ctx)).To(Succeed())
			second := open("first-password-1")
			MustSucceed(second.Auth.Authenticate(ctx, token))
			Expect(second.Close(ctx)).To(Succeed())
			third := open("second-password-2")
			Expect(third.Auth.Authenticate(ctx, token)).Error().
				To(HaveWireType("sy.auth.invalid_token.password_changed"))
			Expect(third.Close(ctx)).To(Succeed())
		},
	)

	It(
		"Should log in a user whose password a Core before 0.59 stored",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			alice := createLegacyUser(ctx, node, "alice", "p")
			layer := MustOpenContext(svclayer.Open(ctx, node))
			session, _ := MustSucceed2(layer.Auth.LogIn(ctx, auth.Proof{
				Variant: auth.PasswordProof{
					Credentials: auth.Credentials{Username: "alice", Password: "p"},
				},
			}))
			Expect(session.Subject).To(Equal(alice.ResourceID()))
		},
	)

	It(
		"Should store nothing under a wrong secrets key on the first start after upgrade",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			alice := createLegacyUser(ctx, node, "alice", "p")
			// the secrets of the Core before the upgrade, under the right key
			Expect(secret.CheckEncryptionKey(ctx, node.DB, secret.EncryptionKey{1})).
				To(Succeed())
			Expect(svclayer.Open(ctx, node, service.LayerConfig{
				SecretsKey: secret.EncryptionKey{2},
			})).Error().To(MatchError(ContainSubstring(
				"the secrets key does not match the key that encrypted",
			)))
			Expect(node.DB.Get([]byte("sy_password_data_key"))).
				Error().To(MatchError(query.ErrNotFound))
			layer := MustOpenContext(svclayer.Open(ctx, node))
			session, _ := MustSucceed2(layer.Auth.LogIn(ctx, auth.Proof{
				Variant: auth.PasswordProof{
					Credentials: auth.Credentials{Username: "alice", Password: "p"},
				},
			}))
			Expect(session.Subject).To(Equal(alice.ResourceID()))
		},
	)

	// Regression: the composition pass converts data staged by services that open
	// after the panel table (project layouts, task re-key mapping). Running the
	// conversion inside the panel table's own chain silently produced zero panels,
	// because the chain ran before the producers staged anything.
	It(
		"Should adopt a legacy workspace layout as a panel after all tables open",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			db := node.DB
			plot := defaults.Fill(lineplot.LinePlot{Key: uuid.New(), Name: "Pressures"})
			lpKey := plot.Key.String()
			lpID := resource.ID{Type: resource.TypeLineplot, Key: lpKey}
			Expect(gorp.WrapWriter[string, *ontology.Resource](db).
				Set(ctx, &ontology.Resource{ID: lpID})).To(Succeed())
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  "LinePlot",
				Migrations: lineplotversions.Migrations,
			})).To(Succeed())
			Expect(gorp.NewCreate[lineplot.Key, *lineplot.LinePlot]().
				Entry(&plot).
				Exec(ctx, db)).To(Succeed())
			ws := projectv0.Workspace{
				Key:  uuid.New(),
				Name: "TPC",
				Layout: msgpack.EncodedJSON{
					"mosaics": map[string]any{
						"main": map[string]any{
							"root": map[string]any{
								"key": 1,
								"tabs": []any{
									map[string]any{"tabKey": lpKey},
								},
							},
						},
					},
					"layouts": map[string]any{
						lpKey: map[string]any{
							"key":      lpKey,
							"type":     "lineplot",
							"name":     "Pressures",
							"location": "mosaic",
						},
						"main": map[string]any{
							"key":      "main",
							"type":     "main",
							"name":     "Main",
							"location": "window",
						},
					},
				},
			}
			Expect(gorp.WrapWriter[projectv0.Key, *projectv0.Workspace](db).
				Set(ctx, &ws)).To(Succeed())
			wsID := resource.ID{Type: "workspace", Key: ws.Key.String()}
			Expect(gorp.WrapWriter[string, *ontology.Resource](db).
				Set(ctx, &ontology.Resource{ID: wsID})).To(Succeed())

			MustOpenContext(svclayer.Open(ctx, node))

			seq, closer := MustSucceed2(gorp.
				WrapReader[panelversions.Key, *panelversions.Panel](db).
				OpenNexter(ctx))
			DeferClose(closer)
			var panels []panelversions.Panel
			for p := range seq {
				panels = append(panels, *p)
			}
			Expect(panels).To(HaveLen(1))
			Expect(panels[0].Name).To(Equal("Main"))
			lf, ok := panels[0].Root.Variant.(panelversions.LeafNode)
			Expect(ok).To(BeTrue())
			Expect(lf.Tabs).To(HaveLen(1))
			rt, ok := lf.Tabs[0].Variant.(panelversions.ResourceTab)
			Expect(ok).To(BeTrue())
			Expect(rt.Resource).To(Equal(lpID))

			By("Giving the panel to the migrated project")
			Expect(panels[0].Project).To(HaveValue(Equal(ws.Key)))
			rel := ontology.Relationship{
				From: resource.ID{Type: resource.TypeProject, Key: ws.Key.String()},
				Type: ontology.RelationshipTypeParentOf,
				To:   panels[0].ResourceID(),
			}
			Expect(MustSucceed(gorp.NewRetrieve[string, *ontology.Relationship]().
				Where(gorp.MatchKeys[string, *ontology.Relationship](rel.GorpKey())).
				Exists(ctx, db))).To(BeFalse())
		},
	)

	It(
		"Should delete a group on a v0.58 Core that stores panels",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			tab := func(t resource.Type) panelv0.Tab {
				return panelv0.Tab{Variant: panelv0.ResourceTab{
					Key:      uuid.New(),
					Resource: resource.ID{Type: t, Key: uuid.New().String()},
				}}
			}
			Expect(gorp.WrapWriter[panelv0.Key, *panelv0.Panel](node.DB).Set(
				ctx,
				&panelv0.Panel{
					Key:  uuid.New(),
					Name: "Main",
					Root: panelv0.Node{Variant: panelv0.SplitNode{
						Direction: spatial.DirectionX,
						Size:      0.5,
						First: panelv0.Node{
							Variant: panelv0.LeafNode{Tabs: []panelv0.Tab{
								{Variant: panelv0.ViewTab{
									Key:  uuid.New(),
									Type: "docs",
									Args: msgpack.EncodedJSON{"page": "intro"},
								}},
								tab(resource.TypeLog),
							}},
						},
						Last: panelv0.Node{Variant: panelv0.LeafNode{
							Tabs: []panelv0.Tab{tab(resource.TypeTable)},
						}},
					}},
				},
			)).To(Succeed())
			layer := MustOpenContext(svclayer.Open(ctx, node))
			g := group.Group{Name: "Valves", Scope: resource.TypeChannel}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Group.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Group.NewWriter(tx).Delete(ctx, g.Key)
			})).To(Succeed())
		},
	)
})

var _ = Describe("Workspace-era upgrade", func() {
	It(
		"Should keep every visualization in the project its workspace becomes",
		func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			legacyDB := gorp.Wrap(node.DB.KV(), gorp.WithCodec(msgpack.Codec))
			ws := projectv0.Workspace{Key: uuid.New(), Name: "Workspace"}
			Expect(gorp.WrapWriter[projectv0.Key, *projectv0.Workspace](legacyDB).
				Set(ctx, &ws)).To(Succeed())
			g := groupv0.Group{Key: uuid.New(), Name: "Group"}
			Expect(gorp.WrapWriter[groupv0.Key, *groupv0.Group](legacyDB).Set(ctx, &g)).
				To(Succeed())
			loose := schematicv0.Schematic{Key: uuid.New(), Name: "Loose"}
			grouped := schematicv0.Schematic{Key: uuid.New(), Name: "Grouped"}
			Expect(gorp.WrapWriter[schematicv0.Key, *schematicv0.Schematic](legacyDB).
				Set(ctx, &loose, &grouped)).To(Succeed())
			lp := lineplotv0.LinePlot{Key: uuid.New(), Name: "Line Plot"}
			Expect(gorp.WrapWriter[lineplotv0.Key, *lineplotv0.LinePlot](legacyDB).
				Set(ctx, &lp)).To(Succeed())
			lg := logv0.Log{Key: uuid.New(), Name: "Log"}
			Expect(gorp.WrapWriter[logv0.Key, *logv0.Log](legacyDB).Set(ctx, &lg)).
				To(Succeed())
			tbl := tablev0.Table{Key: uuid.New(), Name: "Table"}
			Expect(
				gorp.WrapWriter[tablev0.Key, *tablev0.Table](legacyDB).Set(ctx, &tbl),
			).
				To(Succeed())
			var (
				wsID      = resource.ID{Type: "workspace", Key: ws.Key.String()}
				groupID   = resource.ID{Type: resource.TypeGroup, Key: g.Key.String()}
				groupedID = schematic.ResourceID(grouped.Key)
				owned     = []resource.ID{
					groupID,
					schematic.ResourceID(loose.Key),
					lineplot.ResourceID(lp.Key),
					log.ResourceID(lg.Key),
					table.ResourceID(tbl.Key),
				}
				resources = append(
					make([]ontology.Resource, 0, 2+len(owned)),
					ontology.Resource{ID: wsID},
					ontology.Resource{ID: groupedID},
				)
				edges = append(
					make([]ontology.Relationship, 0, 1+len(owned)),
					ontology.Relationship{
						From: groupID,
						Type: ontology.RelationshipTypeParentOf,
						To:   groupedID,
					},
				)
			)
			for _, id := range owned {
				resources = append(resources, ontology.Resource{ID: id})
				edges = append(edges, ontology.Relationship{
					From: wsID,
					Type: ontology.RelationshipTypeParentOf,
					To:   id,
				})
			}
			Expect(gorp.WrapWriter[string, *ontology.Resource](node.DB).
				Set(ctx, lo.ToSlicePtr(resources)...)).To(Succeed())
			Expect(gorp.WrapWriter[string, *ontology.Relationship](node.DB).
				Set(ctx, lo.ToSlicePtr(edges)...)).To(Succeed())

			layer := MustOpenContext(svclayer.Open(ctx, node))

			var schematics []schematic.Schematic
			Expect(layer.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(loose.Key, grouped.Key)).
				Entries(&schematics).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(schematics).To(HaveLen(2))
			for _, s := range schematics {
				Expect(s.Project).To(HaveValue(Equal(ws.Key)))
			}
			var plot lineplot.LinePlot
			Expect(layer.LinePlot.NewRetrieve().
				Where(lineplot.MatchKeys(lp.Key)).
				Entry(&plot).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(plot.Project).To(HaveValue(Equal(ws.Key)))
			var l log.Log
			Expect(layer.Log.NewRetrieve().
				Where(log.MatchKeys(lg.Key)).
				Entry(&l).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(l.Project).To(HaveValue(Equal(ws.Key)))
			var t table.Table
			Expect(layer.Table.NewRetrieve().
				Where(table.MatchKeys(tbl.Key)).
				Entry(&t).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(t.Project).To(HaveValue(Equal(ws.Key)))
		},
	)
})

var _ = Describe("Resource search", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
	})

	DescribeTable(
		"Should search every type that names records",
		func(ctx SpecContext, t resource.Type) {
			MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
				Term:  "pump",
				Types: []resource.Type{t},
			}))
		},
		Entry("Arc", resource.TypeArc),
		Entry("Calculation", resource.TypeCalculation),
		Entry("Channel", resource.TypeChannel),
		Entry("RetentionRule", resource.TypeRetentionRule),
		Entry("Color", resource.TypeColor),
		Entry("Commit", resource.TypeCommit),
		Entry("Enumeration", resource.TypeEnumeration),
		Entry("EtherCATMaster", resource.TypeEtherCATMaster),
		Entry("EtherCATSlave", resource.TypeEtherCATSlave),
		Entry("GitRemote", resource.TypeGitRemote),
		Entry("Group", resource.TypeGroup),
		Entry("HTTPServer", resource.TypeHTTPServer),
		Entry("KafkaCluster", resource.TypeKafkaCluster),
		Entry("Label", resource.TypeLabel),
		Entry("LabjackDevice", resource.TypeLabjackDevice),
		Entry("Lineplot", resource.TypeLineplot),
		Entry("Log", resource.TypeLog),
		Entry("LogixController", resource.TypeLogixController),
		Entry("MqttBroker", resource.TypeMqttBroker),
		Entry("ModbusServer", resource.TypeModbusServer),
		Entry("NiChassis", resource.TypeNIChassis),
		Entry("NiDevice", resource.TypeNIDevice),
		Entry("Node", resource.TypeNode),
		Entry("OpcuaServer", resource.TypeOPCUAServer),
		Entry("Panel", resource.TypePanel),
		Entry("Policy", resource.TypePolicy),
		Entry("Project", resource.TypeProject),
		Entry("Rack", resource.TypeRack),
		Entry("Range", resource.TypeRange),
		Entry("Role", resource.TypeRole),
		Entry("RTSPCamera", resource.TypeRTSPCamera),
		Entry("Scale", resource.TypeScale),
		Entry("TextStyle", resource.TypeTextStyle),
		Entry("Schematic", resource.TypeSchematic),
		Entry("SchematicSymbol", resource.TypeSchematicSymbol),
		Entry("SerialPort", resource.TypeSerialPort),
		Entry("CANBus", resource.TypeCANBus),
		Entry("WebsocketServer", resource.TypeWebsocketServer),
		Entry("SiftEnvironment", resource.TypeSiftEnvironment),
		Entry("Status", resource.TypeStatus),
		Entry("Table", resource.TypeTable),
		Entry("Task", resource.TypeTask),
		Entry("TCPServer", resource.TypeTCPServer),
		Entry("UDPSocket", resource.TypeUDPSocket),
		Entry("User", resource.TypeUser),
		Entry("Video", resource.TypeVideo),
		Entry("View", resource.TypeView),
	)

	It("Should find NI chassis and devices by name", func(ctx SpecContext) {
		c := chassis.Chassis{
			Rack:         layer.Rack.EmbeddedKey,
			Name:         "Pump Chassis",
			ResourceName: "PXI1",
			Model:        "PXIe-1071",
		}
		d := device.Device{
			Rack:         layer.Rack.EmbeddedKey,
			Name:         "Pump Module",
			ResourceName: "Mod1",
			Model:        "NI 9205",
			Chassis:      &c.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.NI.Chassis.NewWriter(tx).Create(ctx, &c); err != nil {
				return err
			}
			return layer.NI.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		res := MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
			Term:  "pump",
			Types: []resource.Type{resource.TypeNIChassis, resource.TypeNIDevice},
		}))
		Expect(lo.Map(res, func(r resource.Resource, _ int) resource.ID {
			return r.ID
		})).To(ConsistOf(c.ResourceID(), d.ResourceID()))
	})

	It("Should find OPC UA servers by name", func(ctx SpecContext) {
		var conn server.Connection
		conn.SetDefaults()
		conn.Endpoint = "opc.tcp://pump:4840"
		s := server.Server{
			Key:        uuid.New(),
			Rack:       layer.Rack.EmbeddedKey,
			Name:       "Pump PLC",
			Connection: conn,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[server.Key, *server.Server]().
				Entry(&s).
				Exec(ctx, tx)
		})).To(Succeed())
		res := MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
			Term:  "pump",
			Types: []resource.Type{resource.TypeOPCUAServer},
		}))
		Expect(lo.Map(res, func(r resource.Resource, _ int) resource.ID {
			return r.ID
		})).To(ConsistOf(s.ResourceID()))
	})

	It("Should find LabJack devices by name", func(ctx SpecContext) {
		d := labjackdevice.Device{
			Key:        uuid.New(),
			Rack:       layer.Rack.EmbeddedKey,
			Name:       "Pump LabJack",
			Serial:     440010001,
			Connection: labjackdevice.ConnectionEthernet,
			Model:      labjackdevice.ModelT4,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[labjackdevice.Key, *labjackdevice.Device]().
				Entry(&d).
				Exec(ctx, tx)
		})).To(Succeed())
		res := MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
			Term:  "pump",
			Types: []resource.Type{resource.TypeLabjackDevice},
		}))
		Expect(lo.Map(res, func(r resource.Resource, _ int) resource.ID {
			return r.ID
		})).To(ConsistOf(d.ResourceID()))
	})

	It("Should find HTTP servers by name", func(ctx SpecContext) {
		s := httpserver.Server{
			Key:  uuid.New(),
			Rack: layer.Rack.EmbeddedKey,
			Name: "Pump Gateway",
			Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			}}},
			Address: net.Address{Host: "pump.example.com"},
			Auth:    httpauth.Auth{Variant: httpauth.NoneAuth{}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[httpserver.Key, *httpserver.Server]().
				Entry(&s).
				Exec(ctx, tx)
		})).To(Succeed())
		res := MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
			Term:  "gateway",
			Types: []resource.Type{resource.TypeHTTPServer},
		}))
		Expect(lo.Map(res, func(r resource.Resource, _ int) resource.ID {
			return r.ID
		})).To(ConsistOf(s.ResourceID()))
	})

	It("Should find MQTT brokers by name", func(ctx SpecContext) {
		b := broker.Broker{
			Key:       uuid.New(),
			Rack:      layer.Rack.EmbeddedKey,
			Name:      "Pump Broker",
			Address:   net.Address{Host: "pump.example.com"},
			Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
			Auth:      broker.Auth{Variant: broker.NoneAuth{}},
			Sparkplug: broker.Sparkplug{
				Mode: broker.SparkplugMode{Variant: broker.PassiveSparkplugMode{}},
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[broker.Key, *broker.Broker]().
				Entry(&b).
				Exec(ctx, tx)
		})).To(Succeed())
		res := MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
			Term:  "pump broker",
			Types: []resource.Type{resource.TypeMqttBroker},
		}))
		Expect(lo.Map(res, func(r resource.Resource, _ int) resource.ID {
			return r.ID
		})).To(ConsistOf(b.ResourceID()))
	})

	It("Should find RTSP cameras by name", func(ctx SpecContext) {
		var c camera.Camera
		c.SetDefaults()
		c.Key = uuid.New()
		c.Rack = layer.Rack.EmbeddedKey
		c.Name = "Flame Trench Camera"
		c.Address.Host = "camera.example.com"
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[camera.Key, *camera.Camera]().
				Entry(&c).
				Exec(ctx, tx)
		})).To(Succeed())
		res := MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
			Term:  "flame trench",
			Types: []resource.Type{resource.TypeRTSPCamera},
		}))
		Expect(lo.Map(res, func(r resource.Resource, _ int) resource.ID {
			return r.ID
		})).To(ConsistOf(c.ResourceID()))
	})

	It("Should find Sift environments by name", func(ctx SpecContext) {
		apiKey := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Sift API key"},
		}}
		e := environment.Environment{
			Key:       uuid.New(),
			Rack:      layer.Rack.EmbeddedKey,
			Name:      "Pump Sift",
			Address:   net.Address{Host: "pump.example.com"},
			Transport: environment.Transport{Variant: environment.PlaintextTransport{}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Secret.NewWriter(tx).Create(
				ctx,
				&apiKey,
				[]byte("key"),
			); err != nil {
				return err
			}
			e.APIKey = new(apiKey.Base().Key)
			return gorp.NewCreate[environment.Key, *environment.Environment]().
				Entry(&e).
				Exec(ctx, tx)
		})).To(Succeed())
		res := MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
			Term:  "pump",
			Types: []resource.Type{resource.TypeSiftEnvironment},
		}))
		Expect(lo.Map(res, func(r resource.Resource, _ int) resource.ID {
			return r.ID
		})).To(ConsistOf(e.ResourceID()))
	})

	It("Should find Kafka clusters by name", func(ctx SpecContext) {
		c := cluster.Cluster{
			Key:       uuid.New(),
			Rack:      layer.Rack.EmbeddedKey,
			Name:      "Pump Cluster",
			Brokers:   []net.Address{{Host: "pump.example.com"}},
			Transport: cluster.Transport{Variant: cluster.PlaintextTransport{}},
			Auth:      cluster.Auth{Variant: cluster.NoneAuth{}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[cluster.Key, *cluster.Cluster]().
				Entry(&c).
				Exec(ctx, tx)
		})).To(Succeed())
		res := MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
			Term:  "pump cluster",
			Types: []resource.Type{resource.TypeKafkaCluster},
		}))
		Expect(lo.Map(res, func(r resource.Resource, _ int) resource.ID {
			return r.ID
		})).To(ConsistOf(c.ResourceID()))
	})

	It("Should find Logix controllers by name", func(ctx SpecContext) {
		c := logixcontroller.Controller{
			Key:     uuid.New(),
			Rack:    layer.Rack.EmbeddedKey,
			Name:    "Turbine PLC",
			Address: net.Address{Host: "turbine"},
			Path:    "1,0",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[logixcontroller.Key, *logixcontroller.Controller]().
				Entry(&c).
				Exec(ctx, tx)
		})).To(Succeed())
		res := MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
			Term:  "turbine",
			Types: []resource.Type{resource.TypeLogixController},
		}))
		Expect(lo.Map(res, func(r resource.Resource, _ int) resource.ID {
			return r.ID
		})).To(ConsistOf(c.ResourceID()))
	})

	It("Should find Modbus servers by name", func(ctx SpecContext) {
		s := modbusserver.Server{
			Key:  uuid.New(),
			Rack: layer.Rack.EmbeddedKey,
			Name: "Pump Gateway",
			Connection: modbusserver.Connection{Variant: modbusserver.TCPConnection{
				Address: net.Address{Host: "pump"},
			}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[modbusserver.Key, *modbusserver.Server]().
				Entry(&s).
				Exec(ctx, tx)
		})).To(Succeed())
		res := MustSucceed(layer.Resource.Search(ctx, db, resource.SearchQuery{
			Term:  "gateway",
			Types: []resource.Type{resource.TypeModbusServer},
		}))
		Expect(lo.Map(res, func(r resource.Resource, _ int) resource.ID {
			return r.ID
		})).To(ConsistOf(s.ResourceID()))
	})
})

var _ = Describe("Group moves", Ordered, func() {
	var (
		l      *service.Layer
		db     *gorp.DB
		src    project.Project
		dest   project.Project
		g      group.Group
		owners func(ctx SpecContext) []*project.Key
	)

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		l = MustOpenContext(svclayer.Open(ctx, node))
		src = project.Project{Name: "Source"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Project.NewWriter(tx).Create(ctx, &src)
		})).To(Succeed())
		dest = project.Project{Name: "Destination"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Project.NewWriter(tx).Create(ctx, &dest)
		})).To(Succeed())
		g = group.Group{Name: "Moved", Parent: new(project.ResourceID(src.Key))}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		sch := schematic.Schematic{Name: "Schematic", Group: &g.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Schematic.NewWriter(tx).Create(ctx, &sch)
		})).To(Succeed())
		lp := defaults.Fill(lineplot.LinePlot{Name: "Plot", Group: &g.Key})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.LinePlot.NewWriter(tx).Create(ctx, &lp)
		})).To(Succeed())
		lg := defaults.Fill(log.Log{Name: "Log", Group: &g.Key})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Log.NewWriter(tx).Create(ctx, &lg)
		})).To(Succeed())
		tb := defaults.Fill(table.Table{Name: "Table", Group: &g.Key})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Table.NewWriter(tx).Create(ctx, &tb)
		})).To(Succeed())
		vid := defaults.Fill(video.Video{Name: "Video", Group: &g.Key})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Video.NewWriter(tx).Create(ctx, &vid)
		})).To(Succeed())
		owners = func(ctx SpecContext) []*project.Key {
			GinkgoHelper()
			Expect(l.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(sch.Key)).Entry(&sch).Exec(ctx, db)).
				To(Succeed())
			Expect(l.LinePlot.NewRetrieve().
				Where(lineplot.MatchKeys(lp.Key)).Entry(&lp).Exec(ctx, db)).
				To(Succeed())
			Expect(l.Log.NewRetrieve().
				Where(log.MatchKeys(lg.Key)).Entry(&lg).Exec(ctx, db)).
				To(Succeed())
			Expect(l.Table.NewRetrieve().
				Where(table.MatchKeys(tb.Key)).Entry(&tb).Exec(ctx, db)).
				To(Succeed())
			Expect(l.Video.NewRetrieve().
				Where(video.MatchKeys(vid.Key)).Entry(&vid).Exec(ctx, db)).
				To(Succeed())
			return []*project.Key{
				sch.Project, lp.Project, lg.Project, tb.Project, vid.Project,
			}
		}
	})

	It(
		"Should create each visualization in the project of its group",
		func(ctx SpecContext) { Expect(owners(ctx)).To(HaveEach(Equal(&src.Key))) },
	)

	It(
		"Should move the visualizations of a group into the project it moves under",
		func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Group.NewWriter(tx).
					SetParent(ctx, new(project.ResourceID(dest.Key)), g.Key)
			})).To(Succeed())
			Expect(owners(ctx)).To(HaveEach(Equal(&dest.Key)))
		},
	)

	It(
		"Should make the visualizations of a group global when it leaves its project",
		func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Group.NewWriter(tx).SetParent(ctx, nil, g.Key)
			})).To(Succeed())
			Expect(owners(ctx)).To(HaveEach(BeNil()))
		},
	)
})

var _ = Describe("LayerConfig", func() {
	It("Should read a file secret of the Core's rack from its secrets folder", func(
		ctx SpecContext,
	) {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "token"), []byte("t"), 0o600)).
			To(Succeed())
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(svclayer.Open(
			ctx,
			node,
			service.LayerConfig{SecretsDir: dir},
		))
		// The Core's rack runs the integrations of the Core, such as Sift.
		var coreRack rack.Rack
		Expect(layer.Rack.NewRetrieve().
			Where(rack.MatchIntegration(sift.Make)).
			Entry(&coreRack).
			Exec(ctx, node.DB)).To(Succeed())
		s := secret.Secret{Variant: secret.FileSecret{
			Base:     secret.Base{Name: "Token"},
			Filename: "token",
			Rack:     coreRack.Key,
		}}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Secret.NewWriter(tx).Create(ctx, &s, nil)
		})).To(Succeed())
		key := s.Base().Key
		Expect(layer.Secret.Reveal(ctx, node.DB, key)).
			To(Equal(map[secret.Key][]byte{key: []byte("t")}))
	})

	It("Should give the Core's rack a file browser task", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(svclayer.Open(ctx, node))
		var coreRack rack.Rack
		Expect(layer.Rack.NewRetrieve().
			Where(rack.MatchIntegration("file")).
			Entry(&coreRack).
			Exec(ctx, node.DB)).To(Succeed())
		var browser task.Task
		Expect(layer.Task.NewRetrieve().
			Where(task.And(
				task.MatchRacks(coreRack.Key),
				task.MatchTypes("file_browser"),
			)).
			Entry(&browser).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(browser.Name).To(Equal("File Browser"))
		Expect(browser.Internal).To(BeTrue())
	})

	It("Should refuse a secrets folder that does not exist", func(ctx SpecContext) {
		dir := filepath.Join(GinkgoT().TempDir(), "missing")
		Expect(svclayer.Open(
			ctx,
			testutil.NewNode(ctx),
			service.LayerConfig{SecretsDir: dir},
		)).Error().To(SatisfyAll(
			MatchError(os.ErrNotExist),
			MatchError(HavePrefix("secrets folder: ")),
			MatchError(ContainSubstring(dir)),
		))
	})

	It(
		"Should keep SecretsKeyResetAllowed when a later config leaves it unset",
		func() {
			cfg := service.LayerConfig{SecretsKeyResetAllowed: true}.
				Override(service.LayerConfig{})
			Expect(cfg.SecretsKeyResetAllowed).To(BeTrue())
			cfg = service.LayerConfig{}.
				Override(service.LayerConfig{SecretsKeyResetAllowed: true})
			Expect(cfg.SecretsKeyResetAllowed).To(BeTrue())
		},
	)

	Describe("Wrong secrets key", func() {
		storedKeys := func(node testutil.Node) []string {
			GinkgoHelper()
			iter := MustSucceed(node.DB.KV().OpenIterator(kv.IterPrefix(nil)))
			var keys []string
			for ok := iter.First(); ok; ok = iter.Next() {
				keys = append(keys, string(iter.Key()))
			}
			Expect(iter.Close()).To(Succeed())
			return keys
		}
		openWithWrongKey := func(ctx SpecContext, node testutil.Node) {
			GinkgoHelper()
			before := storedKeys(node)
			Expect(svclayer.Open(ctx, node, service.LayerConfig{
				SecretsKey: secret.EncryptionKey{2},
			})).Error().To(MatchError(ContainSubstring(
				"the secrets key does not match the key that encrypted",
			)))
			Expect(storedKeys(node)).To(Equal(before))
		}
		It("Should fail the start of a Core that opened under another key", func(
			ctx SpecContext,
		) {
			node := testutil.NewNode(ctx)
			Expect(MustSucceed(svclayer.Open(ctx, node)).Close(ctx)).To(Succeed())
			openWithWrongKey(ctx, node)
		})
		It("Should fail before any service stores data", func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			Expect(secret.CheckEncryptionKey(ctx, node.DB, secret.EncryptionKey{1})).
				To(Succeed())
			openWithWrongKey(ctx, node)
		})
	})

	It("Should require a secrets key", func() {
		cfg := service.LayerConfig{
			Distribution: &distribution.Layer{},
			Security: MustSucceed(security.NewProvider(security.ProviderConfig{
				Insecure: new(true),
			})),
		}
		Expect(cfg.Validate()).To(MatchError(ContainSubstring("secrets_key: required")))
	})

	It("Should not open with no storage layer", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		Expect(service.OpenLayer(ctx, service.LayerConfig{
			Distribution: node.Layer,
			Security: MustSucceed(security.NewProvider(security.ProviderConfig{
				Insecure: new(true),
			})),
			SecretsKey: secret.EncryptionKey{1},
		})).Error().To(MatchError(ContainSubstring("storage: must be non-nil")))
	})

	It("Should close what it opened when its ctx ends late", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		openCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		// Open creates the folder of the metrics channels after the tasks and devices.
		DeferCleanup(node.DB.Observe().OnChange(
			func(c gorp.Commit) {
				if slices.ContainsFunc(c.Changes, func(ch gorp.Change) bool {
					return ch.Record.Table == "group" &&
						bytes.Contains(ch.Value, []byte("Metrics"))
				}) {
					cancel()
				}
			},
		))
		Expect(svclayer.Open(openCtx, node)).Error().To(MatchError(context.Canceled))
		MustOpenContext(svclayer.Open(ctx, node))
	})

	It("Should save the late data of Sift under the ctx of Close", func(
		ctx SpecContext,
	) {
		node, _ := newHookedNode(ctx)
		first := MustOpenContext(svclayer.Open(ctx, node))
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float64T}
		stream := task.Task{Name: "Stream", Type: sift.StreamTaskType}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := first.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			stream.Config = msgpack.EncodedJSON{
				"asset": "rig", "channels": []any{float64(ch.Key())},
			}
			if err := first.Task.NewWriter(tx).Create(ctx, &stream); err != nil {
				return err
			}
			return first.Status.NewWriter(tx).Set(ctx, &sift.ProgressStatus{
				Key:     sift.ProgressKey(stream.Key),
				Name:    stream.Name,
				Variant: status.VariantInfo,
				Time:    telem.Now(),
				Details: sift.StreamDetails{
					Start: telem.SecondTS, RunsThrough: telem.SecondTS,
				},
			})
		})).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())

		// Nothing runs this layer, so only its Close saves.
		second := MustOpenContext(svclayer.Open(ctx, node))
		store := func(seconds ...telem.TimeStamp) {
			GinkgoHelper()
			w := MustSucceed(second.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:             channel.Keys{ch.Key()},
				Start:            seconds[0] * telem.SecondTS,
				Mode:             framer.WriterModePersistOnly,
				ControlSubject:   testSubject,
				EnableAutoCommit: new(true),
			}))
			Expect(MustSucceed(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(seconds...),
					telem.NewSeries(make([]float64, len(seconds))),
				},
			)))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
		}
		store(10)
		store(5, 6)
		// A commit calls its readers after its hook, on the same goroutine.
		var (
			hooked atomic.Bool
			saves  []bool
		)
		defer node.DB.Observe().OnChange(func(c gorp.Commit) {
			underClose := hooked.Swap(false)
			for _, change := range c.Changes {
				if change.Record.Key == sift.ProgressKey(stream.Key) {
					saves = append(saves, underClose)
				}
			}
		})()
		Expect(second.Close(hookkv.WithHook(ctx, func(commit func() error) error {
			hooked.Store(true)
			return commit()
		}))).To(Succeed())
		Expect(saves).To(HaveExactElements(BeTrue()))

		third := MustOpenContext(svclayer.Open(ctx, node))
		var progress sift.ProgressStatus
		Expect(third.Status.NewRetrieve[sift.StreamDetails]().
			Where(status.MatchKeys[sift.StreamDetails](
				sift.ProgressKey(stream.Key),
			)).
			Entry(&progress).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(progress.Details.Fills).To(ContainElement(sift.Fill{
			Channel:   ch.Key(),
			TimeRange: (5 * telem.SecondTS).Range(6*telem.SecondTS + 1),
		}))
	})

	It("Should reject an unknown auth method", func() {
		cfg := service.LayerConfig{
			AuthMethods: []auth.Method{auth.MethodPassword, "carrier_pigeon"},
		}
		Expect(cfg.Validate()).To(MatchError(And(
			ContainSubstring("auth_methods"),
			ContainSubstring("carrier_pigeon"),
		)))
	})
})

var _ = Describe("Idempotency TTL", func() {
	It("Should pass the TTL to the sweeper", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		Expect(svclayer.Open(ctx, node, service.LayerConfig{
			IdempotencyTTL: -time.Hour,
		})).Error().To(MatchError(ContainSubstring("ttl")))
	})
})

var _ = Describe("Idempotency secret", func() {
	open := func(ctx SpecContext, key secret.EncryptionKey) []byte {
		GinkgoHelper()
		node := testutil.NewNode(ctx)
		return MustOpenContext(svclayer.Open(
			ctx,
			node,
			service.LayerConfig{SecretsKey: key},
		)).IdempotencySecret
	}

	It("Should derive the same secret from the same secrets key", func(
		ctx SpecContext,
	) {
		first := open(ctx, secret.EncryptionKey{7})
		Expect(first).To(HaveLen(32))
		Expect(open(ctx, secret.EncryptionKey{7})).To(Equal(first))
		key := secret.EncryptionKey{7}
		Expect(first).ToNot(Equal(key[:]))
	})

	It("Should derive the secret with HKDF, so stored hashes stay valid", func(
		ctx SpecContext,
	) {
		key := secret.NewEncryptionKey()
		Expect(open(ctx, key)).To(Equal(MustSucceed(hkdf.Key(
			sha256.New,
			key[:],
			nil,
			"synnax idempotency",
			32,
		))))
	})

	It("Should derive another secret from another secrets key", func(
		ctx SpecContext,
	) {
		Expect(open(ctx, secret.EncryptionKey{7})).
			ToNot(Equal(open(ctx, secret.EncryptionKey{8})))
	})
})

var _ = Describe("Idempotency seal", func() {
	// seal returns the seal of a layer on node that closes before seal returns.
	seal := func(
		ctx SpecContext,
		node testutil.Node,
		key secret.EncryptionKey,
	) cipher.AEAD {
		GinkgoHelper()
		l := MustSucceed(svclayer.Open(ctx, node, service.LayerConfig{SecretsKey: key}))
		Expect(l.Close(ctx)).To(Succeed())
		return l.IdempotencySeal
	}

	It("Should open after a restart what it sealed before", func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		key := secret.NewEncryptionKey()
		sealed := seal(ctx, node, key).Seal(nil, nil, []byte("token"), []byte("key"))
		Expect(seal(ctx, node, key).Open(nil, nil, sealed, []byte("key"))).
			To(Equal([]byte("token")))
	})

	It("Should derive the seal with HKDF, so stored tokens stay readable", func(
		ctx SpecContext,
	) {
		key := secret.NewEncryptionKey()
		block := MustSucceed(aes.NewCipher(MustSucceed(hkdf.Key(
			sha256.New,
			key[:],
			nil,
			"synnax idempotency seal",
			32,
		))))
		sealed := MustSucceed(cipher.NewGCMWithRandomNonce(block)).
			Seal(nil, nil, []byte("token"), nil)
		Expect(seal(ctx, testutil.NewNode(ctx), key).Open(nil, nil, sealed, nil)).
			To(Equal([]byte("token")))
	})

	It("Should not open what another secrets key sealed", func(ctx SpecContext) {
		sealed := seal(ctx, testutil.NewNode(ctx), secret.NewEncryptionKey()).
			Seal(nil, nil, []byte("token"), nil)
		other := seal(ctx, testutil.NewNode(ctx), secret.NewEncryptionKey())
		Expect(other.Open(nil, nil, sealed, nil)).Error().
			To(MatchError(ContainSubstring("message authentication failed")))
	})
})

var _ = Describe("Auth methods", func() {
	DescribeTable(
		"Should accept only the listed methods",
		func(ctx SpecContext, listed, accepted []auth.Method) {
			node := testutil.NewNode(ctx)
			layer := MustOpenContext(
				svclayer.Open(ctx, node, service.LayerConfig{
					AuthMethods: listed,
				}),
			)
			Expect(layer.Auth.Methods()).To(Equal(accepted))
		},
		Entry(
			"password only",
			[]auth.Method{auth.MethodPassword},
			[]auth.Method{auth.MethodPassword},
		),
		Entry(
			"API key only",
			[]auth.Method{auth.MethodAPIKey},
			[]auth.Method{auth.MethodAPIKey},
		),
		Entry(
			"every method for an empty list",
			[]auth.Method{},
			[]auth.Method{auth.MethodAPIKey, auth.MethodPassword},
		),
		Entry(
			"no OIDC without a provider",
			[]auth.Method{auth.MethodPassword, auth.MethodOIDC},
			[]auth.Method{auth.MethodPassword},
		),
	)
	It("Should accept OIDC with a provider", func(ctx SpecContext) {
		// a local provider, as a DNS lookup outlives the layer's close
		idp := oidctestutil.NewProvider()
		DeferCleanup(idp.Close)
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(svclayer.Open(ctx, node, service.LayerConfig{
			OIDCProviders: []oidc.Provider{{
				Name:     "idp",
				Issuer:   idp.Issuer(),
				ClientID: oidctestutil.ClientID,
			}},
		}))
		Expect(layer.Auth.Methods()).To(Equal([]auth.Method{
			auth.MethodAPIKey,
			auth.MethodOIDC,
			auth.MethodPassword,
		}))
	})
	It("Should copy the picture of an OIDC login", func(ctx SpecContext) {
		const redirect = "http://127.0.0.1:4242/callback"
		idp := oidctestutil.NewProvider()
		DeferCleanup(idp.Close)
		node := testutil.NewNode(ctx)
		layer := MustOpenContext(svclayer.Open(
			ctx,
			node,
			service.LayerConfig{OIDCProviders: []oidc.Provider{{
				Name:                "idp",
				Issuer:              idp.Issuer(),
				ClientID:            oidctestutil.ClientID,
				UserCreationEnabled: true,
			}}},
		))
		StartRun(layer.Run)
		picture := idp.Serve("/ada.png", func(
			w nethttp.ResponseWriter,
			_ *nethttp.Request,
		) {
			Expect(png.Encode(w, image.NewGray(image.Rect(0, 0, 8, 8)))).To(Succeed())
		})
		idp.Grant("code", oidctestutil.Grant{
			Subject: "ada", Verifier: "v", RedirectURI: redirect, Picture: picture,
		})
		identity := MustSucceed(layer.OIDC.Authenticate(ctx, auth.Proof{
			Variant: auth.OIDCProof{OIDCCredentials: auth.OIDCCredentials{
				Provider: "idp", Code: "code", Verifier: "v", RedirectURI: redirect,
			}},
		}))
		Eventually(func(g Gomega) {
			var a avatar.Avatar
			g.Expect(layer.Avatar.NewRetrieve().
				Where(avatar.MatchSubjects(identity.Subject)).
				Entry(&a).
				Exec(ctx, node.DB)).To(Succeed())
			g.Expect(a.Variant).To(BeAssignableToTypeOf(avatar.ProviderAvatar{}))
		}).Should(Succeed())
	})
	DescribeTable(
		"Should warn at start only when no person can log in without an API key",
		func(ctx SpecContext, listed []auth.Method, providers, warnings int) {
			idp := oidctestutil.NewProvider()
			DeferCleanup(idp.Close)
			core, logs := observer.New(zapcore.WarnLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			node := testutil.NewNode(ctx)
			MustOpenContext(svclayer.Open(ctx, node, service.LayerConfig{
				Instrumentation: alamos.New("service", alamos.WithLogger(logger)),
				AuthMethods:     listed,
				OIDCProviders: []oidc.Provider{{
					Name:     "idp",
					Issuer:   idp.Issuer(),
					ClientID: oidctestutil.ClientID,
				}}[:providers],
			}))
			Expect(logs.FilterMessageSnippet("add password to auth-methods").Len()).
				To(Equal(warnings))
		},
		Entry("API key only", []auth.Method{auth.MethodAPIKey}, 0, 1),
		Entry(
			"OIDC without a provider",
			[]auth.Method{auth.MethodAPIKey, auth.MethodOIDC},
			0,
			1,
		),
		Entry(
			"a provider with OIDC off",
			[]auth.Method{auth.MethodAPIKey},
			1,
			1,
		),
		Entry(
			"OIDC with a provider",
			[]auth.Method{auth.MethodAPIKey, auth.MethodOIDC},
			1,
			0,
		),
		Entry("password only", []auth.Method{auth.MethodPassword}, 0, 0),
		Entry("every method", []auth.Method{}, 0, 0),
	)
	It("Should reject OIDC as the only method without a provider", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		Expect(svclayer.Open(ctx, node, service.LayerConfig{
			AuthMethods: []auth.Method{auth.MethodOIDC},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("oidc needs at least one provider")),
		))
	})
})

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"context"
	"sync/atomic"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestAPIFramer(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Framer Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

const rootUsername = "api-framer-suite-root"

var (
	apiSvc     *apiframer.Service
	namer      *apichannel.Namer
	framerSvc  *svcframer.Service
	channelSvc *channel.Service
	creator    calctestutil.Creator
	rbacSvc    *rbac.Service
	userSvc    *user.Service
	svc        *service.Layer
	db         *gorp.DB
	root       user.User
	dist       *distribution.Layer
	// faultyFS holds the Core's time-series data and fails the operations a spec sets.
	faultyFS *FaultyFS
	// relayBuffer is how many frames the relay holds for each streamer.
	relayBuffer int
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	faultyFS = WrapFaultyFS(xfs.NewMem())
	kv := DeferClose(memkv.New())
	clocks := MustSucceed(distchannel.NewClockLease(distchannel.ClockLeaseConfig{
		ErrorHandler: func(err error) { panic(err) },
	}))
	clockKeys := func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
		keys, err := clocks.Take(ctx, n)
		return keys.Uint32(), err
	}
	store := &storage.Layer{
		KV:   kv,
		Gorp: gorp.Wrap(kv),
		TS: DeferCloseContext(MustSucceed(cesium.Open(
			ctx, "", cesium.WithFS(faultyFS), cesium.WithClockKeys(clockKeys),
		))),
	}
	StartRun(store.Run)
	node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
	clocks.Bind(node.Channel)
	dist = node.Layer
	db = node.DB
	relayBuffer = node.Framer.StreamerBufferSize()
	svc = layer.Start(ctx, node, service.LayerConfig{
		Storage: store,
		RootCredentials: auth.Credentials{
			Username: rootUsername,
			Password: "p",
		},
		SecretsKey: secret.NewEncryptionKey(),
	})
	framerSvc = svc.Framer
	channelSvc = svc.Channel
	creator = calctestutil.Creator{
		DB:          db,
		Channel:     channelSvc,
		Calculation: svc.Calculation,
	}
	rbacSvc = svc.RBAC
	userSvc = svc.User
	namer = MustSucceed(apichannel.NewNamer(apichannel.NamerConfig{
		DB:      db,
		Channel: svc.Channel,
		RBAC:    svc.RBAC,
	}))
	apiSvc = MustSucceed(apiframer.NewService(apiframer.ServiceConfig{
		Namer:       namer,
		DB:          db,
		Framer:      svc.Framer,
		Channel:     svc.Channel,
		Calculation: svc.Calculation,
		RBAC:        svc.RBAC,
		Records:     svc.Signals.Records(),
		Errors:      errors.NewCodec(),
		User:        svc.User,
		APIKey:      svc.APIKey,
		Password:    svc.Password,
		Rack:        svc.Rack,
		Task:        svc.Task,
		Activity:    svc.Activity,
		Ranger:      svc.Ranger,
	}))
	Expect(svc.User.NewRetrieve().
		Where(user.MatchRootUser(true)).
		Entry(&root).
		Exec(ctx, db)).To(Succeed())
})

// rootCtx returns a context with the suite's root user installed as the request
// subject. The root user holds the Owner role, so every access check passes.
func rootCtx(ctx SpecContext) freighter.Context {
	return subjectCtx(ctx, root.ResourceID())
}

// subjectCtx returns a context with the given subject installed, so auth.GetSubject
// resolves it.
func subjectCtx(ctx SpecContext, subject resource.ID) freighter.Context {
	return sessionCtx(ctx, auth.Session{Subject: subject, Credential: uuid.New()})
}

// sessionCtx returns a context with the given session and its subject installed.
func sessionCtx(ctx SpecContext, session auth.Session) freighter.Context {
	fCtx := freighter.Context{Context: ctx, Params: freighter.Params{}}
	fCtx.Set("Subject", session.Subject)
	fCtx.Set("Session", session)
	return fCtx
}

// createUserGranted creates a user that may retrieve the objects.
func createUserGranted(ctx SpecContext, objects ...resource.ID) user.User {
	GinkgoHelper()
	u := MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
		Name: "api-framer-" + uuid.New().String(),
	}))
	actions := []access.Action{access.ActionRetrieve}
	MustSucceed(
		rbactestutil.Grant(ctx, db, rbacSvc, userSvc, u.Key, actions, objects...),
	)
	return u
}

var testSubject = control.Subject{Name: "test_writer"}

// testWriter is what a client writer tells about its subject.
var testWriter = control.WriterSubject{Name: "test_writer"}

// firstClock is the first key that countingClockKeys gives, which names no channel.
const firstClock = cesium.ChannelKey(1<<20 | 1<<19)

// countingClockKeys returns a source of clock keys that counts up from firstClock, for
// a storage layer whose Core has no lease of clock keys.
func countingClockKeys() func(context.Context, int) ([]cesium.ChannelKey, error) {
	var next atomic.Uint32
	next.Store(firstClock)
	return func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
		keys := make([]cesium.ChannelKey, n)
		for i := range keys {
			keys[i] = next.Add(1) - 1
		}
		return keys, nil
	}
}

// createStored creates a channel of dataType that stores its samples.
func createStored(
	ctx SpecContext,
	dataType telem.DataType,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Name: UniqueChannelName(), DataType: dataType}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// writeStored writes series to ch, one sample each second from start on, and
// returns the clock of the samples.
func writeStored(
	ctx SpecContext,
	ch channel.Channel,
	start telem.TimeStamp,
	series telem.Series,
) channel.Key {
	GinkgoHelper()
	w := MustSucceed(framerSvc.OpenWriter(ctx, svcframer.WriterConfig{
		Start:          start,
		Keys:           channel.Keys{ch.Key()},
		ControlSubject: testSubject,
	}))
	stamps := make([]telem.TimeStamp, series.Len())
	for i := range stamps {
		stamps[i] = start + telem.TimeStamp(i)*telem.SecondTS
	}
	clock := w.Clocks()[ch.Key()]
	Expect(w.Write(frame.NewMulti(
		channel.Keys{clock, ch.Key()},
		[]telem.Series{telem.NewSeries(stamps), series},
	))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
	return clock
}

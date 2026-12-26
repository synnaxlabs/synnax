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
	"fmt"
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
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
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
	apiSvc = openService(svc, db, apiframer.ServiceConfig{
		Records: svc.Signals.Records(),
	})
	Expect(svc.User.NewRetrieve().
		Where(user.MatchRootUser(true)).
		Entry(&root).
		Exec(ctx, db)).To(Succeed())
})

// openService returns the frame API on l, whose records db holds. Each of overrides
// replaces the fields that it sets.
func openService(
	l *service.Layer,
	db *gorp.DB,
	overrides ...apiframer.ServiceConfig,
) *apiframer.Service {
	GinkgoHelper()
	base := apiframer.ServiceConfig{
		Namer: MustSucceed(apichannel.NewNamer(apichannel.NamerConfig{
			DB:      db,
			Channel: l.Channel,
			RBAC:    l.RBAC,
		})),
		DB:          db,
		Framer:      l.Framer,
		Channel:     l.Channel,
		Calculation: l.Calculation,
		RBAC:        l.RBAC,
		Errors:      errors.NewCodec(),
		User:        l.User,
		APIKey:      l.APIKey,
		Password:    l.Password,
		Rack:        l.Rack,
		Task:        l.Task,
		Activity:    l.Activity,
		Ranger:      l.Ranger,
	}
	return MustSucceed(apiframer.NewService(
		append([]apiframer.ServiceConfig{base}, overrides...)...,
	))
}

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

// createChannel creates a channel of data type dt with a unique name.
func createChannel(
	ctx SpecContext,
	dt telem.DataType,
	virtual bool,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Name: UniqueChannelName(), DataType: dt, Virtual: virtual}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// createStored creates a channel of data type dt whose samples the Core stores.
func createStored(ctx SpecContext, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	return createChannel(ctx, dt, false)
}

// createVirtual creates a virtual channel of data type dt.
func createVirtual(ctx SpecContext, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	return createChannel(ctx, dt, true)
}

// calculate creates a calculated channel and returns its calculation.
func calculate(ctx SpecContext, expression string) calculation.Calculation {
	GinkgoHelper()
	output := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
		Name:       UniqueChannelName(),
		Expression: expression,
	}))
	return MustSucceed(creator.CalculationOf(ctx, output.Key()))
}

// setExpression returns the action that sets the expression of a calculation.
func setExpression(expression string) calculation.Action {
	return calculation.NewSetExpressionAction(
		calculation.SetExpressionPayload{Expression: expression},
	)
}

// edit sets the expression of c through an action.
func edit(ctx SpecContext, c calculation.Calculation, expression string) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := svc.Calculation.NewWriter(tx).
			Apply(ctx, c.Key, setExpression(expression))
		return err
	})).To(Succeed())
}

// times returns an expression that multiplies ch by n.
func times(ch channel.Channel, n int) string {
	return fmt.Sprintf("return %s * %d", ch.Name, n)
}

// createUserWith creates a user that may do actions on the objects.
func createUserWith(
	ctx SpecContext,
	actions []access.Action,
	objects ...resource.ID,
) user.User {
	GinkgoHelper()
	u := MustSucceed(rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{
		Name: "api-framer-" + uuid.New().String(),
	}))
	MustSucceed(
		rbactestutil.Grant(ctx, db, rbacSvc, userSvc, u.Key, actions, objects...),
	)
	return u
}

// createUserGranted creates a user that may retrieve the objects.
func createUserGranted(ctx SpecContext, objects ...resource.ID) user.User {
	GinkgoHelper()
	return createUserWith(ctx, []access.Action{access.ActionRetrieve}, objects...)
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

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pagerduty_test

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"uuid"

	"github.com/PagerDuty/go-pagerduty"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	pd "github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestPagerDuty(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service PagerDuty Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// otherRack is a rack other than the Core's, and fileRoutingKey is the routing key in
// the file "routing.key" of the Core's secrets folder.
const otherRack rack.Key = 2

var fileRoutingKey = strings.Repeat("d", 32)

var (
	db        *gorp.DB
	statusSvc *status.Service
	tasks     *gorp.Table[task.Key, task.Task]
	secretSvc *secret.Service
	alertSvc  *pd.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	// Task statuses and configs reference their task, so the task table must be open.
	tasks = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[task.Key, task.Task]{
		DB:   db,
		Name: string(resource.TypeTask),
	}))
	// File secrets reference their rack, so the rack table must be open.
	racks := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[rack.Key, rack.Rack]{
		DB:   db,
		Name: "rack",
	}))
	for _, k := range []rack.Key{secrettestutil.CoreRack, otherRack} {
		Expect(racks.NewCreate().Entry(&rack.Rack{Key: k, Name: "Rack"}).Exec(ctx, db)).
			To(Succeed())
	}
	secretSvc = secrettestutil.OpenService(ctx, db, secret.ServiceConfig{
		Folder: fstest.MapFS{"routing.key": {Data: []byte(fileRoutingKey)}},
	})
	alertSvc = MustOpen(pd.OpenService(ctx, pd.ServiceConfig{
		DB:     db,
		Secret: secretSvc,
		Rack:   secrettestutil.CoreRack,
	}))
})

func createTask(ctx context.Context, t task.Task) task.Task {
	GinkgoHelper()
	Expect(tasks.NewCreate().Entry(&t).Exec(ctx, db)).To(Succeed())
	return t
}

// createRoutingKey creates a stored secret that holds value and returns its key.
func createRoutingKey(ctx context.Context, value string) secret.Key {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: "Routing key"},
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return secretSvc.NewWriter(tx).Create(ctx, &s, []byte(value))
	})).To(Succeed())
	return s.Base().Key
}

// createFileRoutingKey creates a secret that names the file "routing.key" on the rack
// with key r, and returns its key.
func createFileRoutingKey(ctx context.Context, r rack.Key) secret.Key {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.FileSecret{
		Base:     secret.Base{Name: "Routing key file"},
		FileName: "routing.key",
		Rack:     r,
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return secretSvc.NewWriter(tx).Create(ctx, &s, nil)
	})).To(Succeed())
	return s.Base().Key
}

// replaceRoutingKey replaces the value of the secret with the given key.
func replaceRoutingKey(ctx context.Context, key secret.Key, value string) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := secretSvc.NewWriter(tx).Apply(
			ctx,
			key,
			secret.NewReplaceValueAction(secret.ReplaceValuePayload{Value: value}),
		)
		return err
	})).To(Succeed())
}

// storeTask stores the row and the config of an alert task named name, as the task
// service does, and returns the task as the Driver receives it. It creates each status
// that an alert watches and that does not exist yet.
func storeTask(ctx context.Context, name string, cfg pd.TaskConfig) task.Task {
	GinkgoHelper()
	for _, a := range cfg.Alerts {
		err := statusSvc.NewRetrieve[any]().
			Where(status.MatchKeys[any](a.Status)).
			Exec(ctx, db)
		if errors.Is(err, query.ErrNotFound) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(ctx, &status.Status[any]{
					Key:     a.Status,
					Name:    a.Status,
					Variant: status.VariantLoading,
					Time:    telem.Now(),
				})
			})).To(Succeed())
		} else {
			Expect(err).ToNot(HaveOccurred())
		}
	}
	t := createTask(ctx, task.Task{Key: uuid.New(), Name: name, Type: pd.AlertTaskType})
	rec := MustSucceed(
		alertSvc.Alert.Prepare(ctx, db, t.Key, t.Name, encodeConfig(cfg)),
	)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return rec.Write(ctx, tx)
	})).To(Succeed())
	t.Config = MustSucceed(rec.Data())
	return t
}

// encodeConfig converts a config into the msgpack.EncodedJSON shape the Driver
// receives as task.Task.Config.
func encodeConfig(cfg pd.TaskConfig) msgpack.EncodedJSON {
	GinkgoHelper()
	b := MustSucceed(json.Marshal(cfg))
	var m msgpack.EncodedJSON
	Expect(json.Unmarshal(b, &m)).To(Succeed())
	return m
}

// eventsAPI is an HTTP server that takes the place of the PagerDuty Events API v2 and
// records the events it accepts.
type eventsAPI struct {
	*httptest.Server
	mu     sync.Mutex
	events []pagerduty.V2Event
	// failure, when not empty, is the error message of every response.
	failure string
	// held makes each request wait until it closes.
	held chan struct{}
	// waiting counts the requests that wait on held.
	waiting int
}

// newEventsAPI starts an eventsAPI that closes when the spec ends.
func newEventsAPI() *eventsAPI {
	GinkgoHelper()
	a := &eventsAPI{}
	a.Server = httptest.NewServer(http.HandlerFunc(a.serve))
	DeferCleanup(a.Close)
	return a
}

func (a *eventsAPI) serve(w http.ResponseWriter, r *http.Request) {
	defer GinkgoRecover()
	a.mu.Lock()
	held := a.held
	if held != nil {
		a.waiting++
	}
	a.mu.Unlock()
	if held != nil {
		select {
		case <-held:
		case <-r.Context().Done():
			return
		}
	}
	Expect(r.URL.Path).To(Equal("/v2/enqueue"))
	var event pagerduty.V2Event
	Expect(json.UnmarshalRead(r.Body, &event)).To(Succeed())
	a.mu.Lock()
	failure := a.failure
	if failure == "" {
		a.events = append(a.events, event)
	}
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if failure != "" {
		w.WriteHeader(http.StatusInternalServerError)
		Expect(json.MarshalWrite(w, map[string]any{
			"error": map[string]any{"message": failure},
		})).To(Succeed())
		return
	}
	w.WriteHeader(http.StatusAccepted)
	Expect(json.MarshalWrite(w, pagerduty.V2EventResponse{
		Status:   "success",
		DedupKey: event.DedupKey,
		Message:  "Event processed",
	})).To(Succeed())
}

func (a *eventsAPI) getEvents() []pagerduty.V2Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.events)
}

// hold makes requests wait until release runs.
func (a *eventsAPI) hold() (release func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.held = make(chan struct{})
	return func() { close(a.held) }
}

// getWaiting returns the number of requests that waited on a hold.
func (a *eventsAPI) getWaiting() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.waiting
}

// setFailure makes every response fail with message. An empty message stops the
// failures.
func (a *eventsAPI) setFailure(message string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failure = message
}

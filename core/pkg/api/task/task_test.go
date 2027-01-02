// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	apiimex "github.com/synnaxlabs/synnax/pkg/api/imex"
	apiproject "github.com/synnaxlabs/synnax/pkg/api/project"
	apitask "github.com/synnaxlabs/synnax/pkg/api/task"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	ljdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// denied matches an error that denies u the action on object.
func denied(u user.User, action access.Action, object resource.ID) types.GomegaMatcher {
	return SatisfyAll(
		MatchError(access.ErrDenied),
		MatchError(ContainSubstring(
			"%s cannot %s %s",
			u.ResourceID(),
			action,
			object,
		)),
	)
}

// need is an action on an object.
type need struct {
	action access.Action
	object resource.ID
}

// grantAll grants each need to u.
func grantAll(ctx SpecContext, u user.User, needs ...need) {
	GinkgoHelper()
	for _, n := range needs {
		grant(ctx, n.action, u.ResourceID(), n.object)
	}
}

// statusOf returns the status that t holds.
func statusOf(ctx SpecContext, t task.Task) resource.ID {
	GinkgoHelper()
	var st task.Status
	Expect(svc.Status.NewRetrieve[task.StatusDetails]().
		Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
		Entry(&st).
		Exec(ctx, node.DB)).To(Succeed())
	return st.ResourceID()
}

func createTask(ctx SpecContext) task.Task {
	GinkgoHelper()
	t := task.Task{
		Type: pagerduty.AlertTaskType,
		Rack: new(svc.Rack.EmbeddedKey),
		Name: "Before " + uuid.New().String(),
	}
	Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Task.NewWriter(tx).Create(ctx, &t)
	})).To(Succeed())
	return t
}

// createSecret creates a stored secret that an alert config can name as its routing
// key.
func createSecret(ctx SpecContext) secret.Key {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.StoredSecret{Base: secret.Base{
		Name: "Key " + uuid.New().String(),
	}}}
	Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Secret.NewWriter(tx).Create(ctx, &s, []byte("rk"))
	})).To(Succeed())
	return s.Base().Key
}

// alertsNaming returns an alert task whose config names routingKey.
func alertsNaming(routingKey secret.Key) task.Task {
	return task.Task{
		Type:   pagerduty.AlertTaskType,
		Rack:   new(svc.Rack.EmbeddedKey),
		Name:   "Alerts " + uuid.New().String(),
		Config: msgpack.EncodedJSON{"routing_key": routingKey.String()},
	}
}

// createAlerts creates an alert task whose config names a new secret.
func createAlerts(ctx SpecContext) task.Task {
	GinkgoHelper()
	t := alertsNaming(createSecret(ctx))
	Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Task.NewWriter(tx).Create(ctx, &t)
	})).To(Succeed())
	return t
}

func retrieveTask(ctx SpecContext, key task.Key) task.Task {
	GinkgoHelper()
	var t task.Task
	Expect(svc.Task.NewRetrieve().
		Where(task.MatchKeys(key)).
		Entry(&t).
		Exec(ctx, node.DB)).To(Succeed())
	return t
}

var _ = Describe("Dispatch rename", func() {
	renameTo := func(key task.Key, name string) apitask.DispatchRequest {
		return apitask.DispatchRequest{
			Key: key,
			Actions: []task.Action{task.NewSetAction(task.SetPayload{
				Path:  []string{"name"},
				Value: name,
			})},
		}
	}
	It("Should rename the task and its status with update on both", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		t := createTask(ctx)
		grant(
			ctx,
			access.ActionUpdate,
			u.ResourceID(),
			t.ResourceID(),
			statusOf(ctx, t),
		)
		name := "After " + uuid.New().String()
		MustSucceed(dispatch(AuthedCtx(ctx, u), renameTo(t.Key, name)))
		renamed := retrieveTask(ctx, t.Key)
		Expect(renamed.Name).To(Equal(name))
		Expect(renamed.Config).To(Equal(t.Config))
	})
	taskID := func(_ SpecContext, t task.Task) resource.ID { return t.ResourceID() }
	DescribeTable(
		"Should refuse the rename and keep the name",
		func(
			ctx SpecContext,
			granted func(SpecContext, task.Task) resource.ID,
			refused func(SpecContext, task.Task) resource.ID,
		) {
			u := createUser(ctx)
			t := createTask(ctx)
			grant(ctx, access.ActionUpdate, u.ResourceID(), granted(ctx, t))
			Expect(dispatch(AuthedCtx(ctx, u), renameTo(t.Key, "After"))).
				Error().To(denied(u, access.ActionUpdate, refused(ctx, t)))
			Expect(retrieveTask(ctx, t.Key).Name).To(Equal(t.Name))
		},
		Entry("without update on the task", statusOf, taskID),
		Entry("without update on its status", taskID, statusOf),
	)
})

var _ = Describe("Tare", func() {
	var (
		u  user.User
		t  task.Task
		ch channel.Channel
	)
	tareRequest := func() apitask.TareRequest {
		return apitask.TareRequest{Key: t.Key, Tares: []task.Tare{{
			Channel: ch.Key(),
			Offset:  2.5,
			Input:   "input",
			Time:    telem.TimeStamp(telem.Second),
		}}}
	}
	BeforeEach(func(ctx SpecContext) {
		u, t = createUser(ctx), createTask(ctx)
		ch = channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Create(ctx, node.DB, svc.Channel, &ch)
	})
	It("Should store the tares, then clear them", func(ctx SpecContext) {
		grant(ctx, access.ActionUpdate, u.ResourceID(), t.ResourceID())
		grant(ctx, access.ActionRetrieve, u.ResourceID(), ch.ResourceID())
		req := tareRequest()
		MustSucceed(tare(AuthedCtx(ctx, u), req))
		Expect(retrieveTask(ctx, t.Key).Tares).To(Equal(req.Tares))
		MustSucceed(tare(AuthedCtx(ctx, u), apitask.TareRequest{
			Key:   t.Key,
			Clear: channel.Keys{ch.Key()},
		}))
		Expect(retrieveTask(ctx, t.Key).Tares).To(BeEmpty())
	})
	It("Should refuse a subject that cannot update the task", func(ctx SpecContext) {
		grant(ctx, access.ActionRetrieve, u.ResourceID(), ch.ResourceID())
		Expect(tare(AuthedCtx(ctx, u), tareRequest())).
			Error().To(denied(u, access.ActionUpdate, t.ResourceID()))
		Expect(retrieveTask(ctx, t.Key).Tares).To(BeEmpty())
	})
	It("Should let the Driver of a rack store a tare", func(ctx SpecContext) {
		req := tareRequest()
		MustSucceed(tare(SubjectCtx(ctx, svc.Rack.EmbeddedKey.ResourceID()), req))
		Expect(retrieveTask(ctx, t.Key).Tares).To(Equal(req.Tares))
	})
	It("Should not count a tare as a use of its channel", func(ctx SpecContext) {
		grant(ctx, access.ActionUpdate, u.ResourceID(), t.ResourceID())
		grant(ctx, access.ActionRetrieve, u.ResourceID(), ch.ResourceID())
		MustSucceed(tare(AuthedCtx(ctx, u), tareRequest()))
		Expect(node.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			uses, err := svc.Channel.Uses(ctx, snap, channel.Keys{ch.Key()})
			Expect(uses).To(HaveExactElements(BeEmpty()))
			return err
		})).To(Succeed())
	})
})

var _ = Describe("Provision", func() {
	var (
		u   user.User
		dev ljdevice.Device
	)
	BeforeEach(func(ctx SpecContext) {
		u = createUser(ctx)
		dev = ljdevice.Device{
			Rack:       svc.Rack.EmbeddedKey,
			Name:       "T7 " + uuid.New().String(),
			Serial:     rand.Uint32(),
			Connection: ljdevice.ConnectionUSB,
			Model:      ljdevice.ModelT7,
			Identifier: "p" + uuid.New().String()[:8],
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.LabJack.Devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
	})
	newTask := func() *task.Task {
		return &task.Task{
			Name: uuid.New().String(),
			Type: "labjack_read",
			Config: msgpack.EncodedJSON{
				"device": dev.Key.String(),
				"channels": []any{map[string]any{
					"key": "a", "type": "analog", "port": "AIN0",
				}},
			},
		}
	}
	// readInto asks for a task that reads into a new channel at path.
	readInto := func(path string) apitask.ProvisionRequest {
		t := newTask()
		t.Config["channels"] = []any{map[string]any{
			"key": "a", "type": "analog", "port": "AIN0", "name": path,
		}}
		return apitask.ProvisionRequest{Task: t}
	}
	named := func(ctx SpecContext, name string) int {
		GinkgoHelper()
		return MustSucceed(svc.Channel.NewRetrieve().
			Where(channel.MatchNames(name)).
			Count(ctx, node.DB))
	}
	allow := func(ctx SpecContext, types ...resource.Type) {
		GinkgoHelper()
		for _, t := range types {
			id := resource.ID{Type: t}
			grant(ctx, access.ActionCreate, u.ResourceID(), id)
			grant(ctx, access.ActionUpdate, u.ResourceID(), id)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), id)
		}
	}

	It("Should create a task with its channels, then edit it", func(
		ctx SpecContext,
	) {
		allow(
			ctx,
			resource.TypeTask, resource.TypeChannel, resource.TypeStatus,
			resource.TypeRack, resource.TypeLabjackDevice,
		)
		res := MustSucceed(provision(AuthedCtx(ctx, u), apitask.ProvisionRequest{
			Task: newTask(),
		}))
		Expect(named(ctx, dev.Identifier+"_AIN0")).To(Equal(1))
		edited := MustSucceed(provision(AuthedCtx(ctx, u), apitask.ProvisionRequest{
			Key: res.Task.Key,
			Actions: []task.Action{task.NewSetAction(task.SetPayload{
				Path: []string{"config", "channels", "a", "port"}, Value: "AIN2",
			})},
		}))
		Expect(edited.Task.Key).To(Equal(res.Task.Key))
		Expect(edited.Task.ConfigHash).ToNot(Equal(res.Task.ConfigHash))
		Expect(named(ctx, dev.Identifier+"_AIN2")).To(BeZero())
	})

	It("Should return no unchanged task to a subject that cannot read it", func(
		ctx SpecContext,
	) {
		t := newTask()
		t.Config["channels"] = []any{}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Create(ctx, t)
		})).To(Succeed())
		deploy := apitask.ProvisionRequest{Key: t.Key}
		Expect(provision(AuthedCtx(ctx, u), deploy)).
			Error().To(denied(u, access.ActionRetrieve, t.ResourceID()))
		grant(ctx, access.ActionRetrieve, u.ResourceID(), t.ResourceID())
		res := MustSucceed(provision(AuthedCtx(ctx, u), deploy))
		Expect(res.Task.Key).To(Equal(t.Key))
	})

	It("Should store nothing for a subject that cannot create channels", func(
		ctx SpecContext,
	) {
		allow(
			ctx,
			resource.TypeTask, resource.TypeStatus, resource.TypeRack,
			resource.TypeLabjackDevice,
		)
		Expect(provision(AuthedCtx(ctx, u), apitask.ProvisionRequest{
			Task: newTask(),
		})).Error().To(MatchError(access.ErrDenied))
		Expect(named(ctx, dev.Identifier+"_AIN0")).To(BeZero())
	})

	It("Should make a folder only in a folder that the subject can update", func(
		ctx SpecContext,
	) {
		allow(
			ctx,
			resource.TypeTask, resource.TypeChannel, resource.TypeStatus,
			resource.TypeRack, resource.TypeLabjackDevice,
		)
		above := group.Group{Name: uuid.New().String(), Scope: resource.TypeChannel}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Group.NewWriter(tx).Create(ctx, &above)
		})).To(Succeed())
		folders := resource.ID{Type: resource.TypeGroup}
		grant(ctx, access.ActionCreate, u.ResourceID(), folders)
		grant(ctx, access.ActionRetrieve, u.ResourceID(), folders)
		name := "c" + uuid.New().String()[:8]
		path := above.Name + ".fuel." + name
		Expect(provision(AuthedCtx(ctx, u), readInto(path))).Error().
			To(denied(u, access.ActionUpdate, above.ResourceID()))
		Expect(named(ctx, name)).To(BeZero())
		grant(ctx, access.ActionUpdate, u.ResourceID(), folders)
		MustSucceed(provision(AuthedCtx(ctx, u), readInto(path)))
		Expect(named(ctx, name)).To(Equal(1))
	})

	It("Should make a folder only for a subject that can create folders", func(
		ctx SpecContext,
	) {
		allow(
			ctx,
			resource.TypeTask, resource.TypeChannel, resource.TypeStatus,
			resource.TypeRack, resource.TypeLabjackDevice,
		)
		name := "c" + uuid.New().String()[:8]
		path := "f" + uuid.New().String()[:8] + "." + name
		Expect(provision(AuthedCtx(ctx, u), readInto(path))).Error().
			To(MatchError(access.ErrDenied))
		Expect(named(ctx, name)).To(BeZero())
		allow(ctx, resource.TypeGroup)
		MustSucceed(provision(AuthedCtx(ctx, u), readInto(path)))
		Expect(named(ctx, name)).To(Equal(1))
	})

	Describe("TakeFrom", func() {
		var (
			ch        channel.Channel
			old, into task.Task
		)
		BeforeEach(func(ctx SpecContext) {
			ch = channel.Channel{
				Name: "c" + uuid.New().String()[:8], DataType: telem.Float32T,
			}
			old, into = *newTask(), *newTask()
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
					return err
				}
				for _, t := range []*task.Task{&old, &into} {
					t.Config["channels"] = []any{map[string]any{
						"key": "a", "type": "digital", "port": "DIO8",
						"channel": ch.Key(),
					}}
				}
				return svc.Task.NewWriter(tx).Create(ctx, &old)
			})).To(Succeed())
			allow(
				ctx,
				resource.TypeTask, resource.TypeChannel, resource.TypeStatus,
				resource.TypeRack, resource.TypeLabjackDevice,
			)
		})
		entriesOf := func(ctx SpecContext, key task.Key) []any {
			GinkgoHelper()
			var t task.Task
			Expect(svc.Task.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&t).
				Exec(ctx, node.DB)).To(Succeed())
			entries, ok := t.Config["channels"].([]any)
			Expect(ok).To(BeTrue())
			return entries
		}

		It("Should give a new task the channel of an old one", func(ctx SpecContext) {
			res := MustSucceed(provision(AuthedCtx(ctx, u), apitask.ProvisionRequest{
				Task: &into, TakeFrom: []task.Key{old.Key},
			}))
			Expect(res.Task.Name).To(Equal(into.Name))
			Expect(res.Task.Status).ToNot(BeNil())
			Expect(res.Stop).To(BeEmpty())
			Expect(res.Deploy).To(BeEmpty())
			Expect(entriesOf(ctx, old.Key)).To(BeEmpty())
			Expect(entriesOf(ctx, res.Task.Key)).To(HaveLen(1))
		})

		It("Should take the channel and its unit while the old task runs", func(
			ctx SpecContext,
		) {
			into.Config["channels"] = []any{}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Task.NewWriter(tx).Create(ctx, &into); err != nil {
					return err
				}
				return svc.Status.NewWriter(tx).Set(ctx, &task.Status{
					Owner:   new(old.ResourceID()),
					Variant: status.VariantSuccess,
					Message: "Running",
					Time:    telem.Now(),
					Details: task.StatusDetails{Running: true},
				})
			})).To(Succeed())
			add := task.NewInsertAction(task.InsertPayload{
				Path: []string{"config", "channels"},
				Value: map[string]any{
					"key": "a", "type": "thermocouple", "port": "AIN1",
					"channel": ch.Key(), "units": "C",
				},
			})
			req := apitask.ProvisionRequest{Key: into.Key, Actions: []task.Action{add}}
			Expect(provision(AuthedCtx(ctx, u), req)).Error().
				To(MatchError(ContainSubstring("Stop each running task")))
			req.TakeFrom = []task.Key{old.Key}
			res := MustSucceed(provision(AuthedCtx(ctx, u), req))
			Expect(res.Stop).To(Equal([]task.Key{old.Key}))
			Expect(res.Deploy).To(BeEmpty())
			var unit channel.Channel
			Expect(svc.Channel.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Entry(&unit).
				Exec(ctx, node.DB)).To(Succeed())
			Expect(unit.UnitText()).ToNot(BeEmpty())
		})

		It("Should change no task when the config does not fit", func(ctx SpecContext) {
			entries, ok := into.Config["channels"].([]any)
			Expect(ok).To(BeTrue())
			into.Config["channels"] = append(entries, map[string]any{
				"key": "b", "type": "digital", "port": "DIO9", "channel": ch.Key(),
			})
			Expect(provision(AuthedCtx(ctx, u), apitask.ProvisionRequest{
				Task: &into, TakeFrom: []task.Key{old.Key},
			})).Error().To(MatchError(validate.ErrValidation))
			Expect(entriesOf(ctx, old.Key)).To(HaveLen(1))
		})

		It("Should take nothing for a subject that cannot see the old task", func(
			ctx SpecContext,
		) {
			other := createUser(ctx)
			Expect(provision(AuthedCtx(ctx, other), apitask.ProvisionRequest{
				Task: &into, TakeFrom: []task.Key{old.Key},
			})).Error().
				To(denied(other, access.ActionRetrieve, old.ResourceID()))
			Expect(entriesOf(ctx, old.Key)).To(HaveLen(1))
		})

		It("Should take nothing for a subject that cannot update the old task", func(
			ctx SpecContext,
		) {
			other := createUser(ctx)
			for _, t := range []resource.Type{
				resource.TypeTask, resource.TypeChannel, resource.TypeStatus,
				resource.TypeRack, resource.TypeLabjackDevice,
			} {
				grant(
					ctx,
					access.ActionRetrieve,
					other.ResourceID(),
					resource.ID{Type: t},
				)
				grant(
					ctx, access.ActionCreate, other.ResourceID(), resource.ID{Type: t},
				)
			}
			grant(
				ctx, access.ActionUpdate, other.ResourceID(),
				resource.ID{Type: resource.TypeRack},
			)
			Expect(provision(AuthedCtx(ctx, other), apitask.ProvisionRequest{
				Task: &into, TakeFrom: []task.Key{old.Key},
			})).Error().To(denied(other, access.ActionUpdate, old.ResourceID()))
			Expect(entriesOf(ctx, old.Key)).To(HaveLen(1))
		})
	})

	DescribeTable(
		"Should refuse a request with",
		func(
			ctx SpecContext, req apitask.ProvisionRequest, msg string,
		) {
			Expect(provision(AuthedCtx(ctx, u), req)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation), MatchError(ContainSubstring(msg)),
			))
		},
		Entry(
			"no task and no key",
			apitask.ProvisionRequest{},
			"either a task or a key",
		),
		Entry("both a task and a key", apitask.ProvisionRequest{
			Task: &task.Task{}, Key: uuid.New(),
		}, "either a task or a key"),
		Entry("actions for a new task", apitask.ProvisionRequest{
			Task: &task.Task{}, Actions: []task.Action{{}},
		}, "actions"),
	)

	It("Should give the slots of a task to a retrieve that asks for them", func(
		ctx SpecContext,
	) {
		allow(ctx, resource.TypeTask)
		ready, draft := newTask(), newTask()
		delete(draft.Config, "device")
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).
				CreateMany(ctx, &[]task.Task{*ready, *draft})
		})).To(Succeed())
		slotsOf := func(name string, include bool) []task.ChannelSlot {
			GinkgoHelper()
			res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitask.RetrieveRequest{
				Where:               &task.Where{Name: &filter.String{Eq: &name}},
				IncludeChannelSlots: include,
			}))
			Expect(res.Tasks).To(HaveLen(1))
			return res.Tasks[0].ChannelSlots
		}
		Expect(slotsOf(ready.Name, true)).To(HaveExactElements(
			HaveField("Name", dev.Identifier+"_AIN0"),
		))
		Expect(slotsOf(ready.Name, false)).To(BeEmpty())
		Expect(slotsOf(draft.Name, true)).To(BeEmpty())
	})
})

var _ = Describe("Dispatch", func() {
	var (
		// routingKey is the key of the secret that holds the routing key of an alert
		// config.
		routingKey    string
		routingKeyID  resource.ID
		setRoutingKey []task.Action
	)
	BeforeEach(func(ctx SpecContext) {
		key := createSecret(ctx)
		routingKey = key.String()
		routingKeyID = secret.ResourceID(key)
		setRoutingKey = []task.Action{task.NewSetAction(task.SetPayload{
			Path:  []string{"config", "routing_key"},
			Value: routingKey,
		})}
	})
	createDraft := func(ctx SpecContext) task.Task {
		GinkgoHelper()
		t := task.Task{
			Type: pagerduty.AlertTaskType,
			Rack: new(svc.Rack.EmbeddedKey),
			Name: "Alerts " + uuid.New().String(),
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t
	}
	It("Should apply the actions and return the ones the Core added", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		t := createDraft(ctx)
		grant(ctx, access.ActionUpdate, u.ResourceID(), t.ResourceID())
		grant(ctx, access.ActionRetrieve, u.ResourceID(), t.ResourceID(), routingKeyID)
		res := MustSucceed(dispatch(
			AuthedCtx(ctx, u),
			apitask.DispatchRequest{
				Key:         t.Key,
				DispatchKey: "dk",
				Actions:     setRoutingKey,
			},
		))
		stored := retrieveTask(ctx, t.Key)
		Expect(stored.Config["routing_key"]).To(Equal(routingKey))
		Expect(stored.ConfigHash).ToNot(Equal(t.ConfigHash))
		Expect(res.Actions).To(Equal([]task.Action{task.NewSetAction(task.SetPayload{
			Path:  []string{"config_hash"},
			Value: stored.ConfigHash,
		})}))
	})
	It("Should return no actions to a subject that cannot read the task", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		t := createDraft(ctx)
		grant(ctx, access.ActionUpdate, u.ResourceID(), t.ResourceID())
		grant(ctx, access.ActionRetrieve, u.ResourceID(), routingKeyID)
		res := MustSucceed(dispatch(
			AuthedCtx(ctx, u),
			apitask.DispatchRequest{
				Key:         t.Key,
				DispatchKey: "dk",
				Actions:     setRoutingKey,
			},
		))
		Expect(res.Actions).To(BeEmpty())
		Expect(retrieveTask(ctx, t.Key).Config["routing_key"]).To(Equal(routingKey))
	})
	It("Should reject the request when update is not granted", func(ctx SpecContext) {
		u := createUser(ctx)
		t := createDraft(ctx)
		grant(ctx, access.ActionRetrieve, u.ResourceID(), routingKeyID)
		Expect(dispatch(
			AuthedCtx(ctx, u),
			apitask.DispatchRequest{
				Key:         t.Key,
				DispatchKey: "dk",
				Actions:     setRoutingKey,
			},
		)).Error().To(denied(u, access.ActionUpdate, t.ResourceID()))
		Expect(retrieveTask(ctx, t.Key).ConfigHash).To(Equal(t.ConfigHash))
	})
	It(
		"Should refuse a config that names a secret the subject cannot retrieve",
		func(ctx SpecContext) {
			u := createUser(ctx)
			t := createDraft(ctx)
			grant(ctx, access.ActionUpdate, u.ResourceID(), t.ResourceID())
			Expect(dispatch(
				AuthedCtx(ctx, u),
				apitask.DispatchRequest{
					Key:         t.Key,
					DispatchKey: "dk",
					Actions:     setRoutingKey,
				},
			)).Error().To(denied(u, access.ActionRetrieve, routingKeyID))
			Expect(retrieveTask(ctx, t.Key).ConfigHash).To(Equal(t.ConfigHash))
		},
	)
	It(
		"Should apply an edit that keeps a secret the subject cannot retrieve",
		func(ctx SpecContext) {
			u := createUser(ctx)
			t := createAlerts(ctx)
			grant(ctx, access.ActionUpdate, u.ResourceID(), t.ResourceID())
			MustSucceed(dispatch(
				AuthedCtx(ctx, u),
				apitask.DispatchRequest{
					Key:         t.Key,
					DispatchKey: "dk",
					Actions: []task.Action{task.NewSetAction(task.SetPayload{
						Path:  []string{"config", "auto_start"},
						Value: true,
					})},
				},
			))
			Expect(retrieveTask(ctx, t.Key).Config["auto_start"]).To(BeTrue())
		},
	)
	Describe("A move between a project and the Core-wide tasks", func() {
		var (
			u    user.User
			t    task.Task
			proj project.Project
		)
		BeforeEach(func(ctx SpecContext) {
			u, t = createUser(ctx), createDraft(ctx)
			proj = project.Project{Name: uuid.New().String()}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Project.NewWriter(tx).Create(ctx, &proj)
			})).To(Succeed())
		})
		setProject := func() task.Action {
			return task.NewSetAction(task.SetPayload{
				Path:  []string{"project"},
				Value: proj.Key,
			})
		}
		clearProject := func() task.Action {
			return task.NewRemoveAction(task.RemovePayload{Key: "project"})
		}
		move := func(ctx SpecContext, a task.Action) error {
			_, err := dispatch(AuthedCtx(ctx, u), apitask.DispatchRequest{
				Key:     t.Key,
				Actions: []task.Action{a},
			})
			return err
		}
		// place moves the task into the project as the Core, with no access check.
		place := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Task.NewWriter(tx).Apply(ctx, t.Key, setProject())
				return err
			})).To(Succeed())
		}
		It("Should move the task with update on it and on the project", func(
			ctx SpecContext,
		) {
			grant(
				ctx,
				access.ActionUpdate,
				u.ResourceID(),
				t.ResourceID(),
				proj.ResourceID(),
			)
			Expect(move(ctx, setProject())).To(Succeed())
			Expect(retrieveTask(ctx, t.Key).Project).To(Equal(&proj.Key))
			Expect(move(ctx, clearProject())).To(Succeed())
			Expect(retrieveTask(ctx, t.Key).Project).To(BeNil())
		})
		It("Should refuse a move into a project without update on it", func(
			ctx SpecContext,
		) {
			grant(ctx, access.ActionUpdate, u.ResourceID(), t.ResourceID())
			Expect(move(ctx, setProject())).
				To(denied(u, access.ActionUpdate, proj.ResourceID()))
			Expect(retrieveTask(ctx, t.Key).Project).To(BeNil())
		})
		It("Should refuse a move out of a project without update on it", func(
			ctx SpecContext,
		) {
			place(ctx)
			grant(ctx, access.ActionUpdate, u.ResourceID(), t.ResourceID())
			Expect(move(ctx, clearProject())).
				To(denied(u, access.ActionUpdate, proj.ResourceID()))
			Expect(retrieveTask(ctx, t.Key).Project).To(Equal(&proj.Key))
		})
	})
	It("Should return the dispatch error", func(ctx SpecContext) {
		u := createUser(ctx)
		key := uuid.New()
		grant(ctx, access.ActionUpdate, u.ResourceID(), task.ResourceID(key))
		Expect(dispatch(
			AuthedCtx(ctx, u),
			apitask.DispatchRequest{
				Key:         key,
				DispatchKey: "dk",
				Actions:     setRoutingKey,
			},
		)).Error().To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("Create", func() {
	newTask := func() task.Task {
		return task.Task{
			Key:  uuid.New(),
			Type: pagerduty.AlertTaskType,
			Rack: new(svc.Rack.EmbeddedKey),
			Name: "Created " + uuid.New().String(),
		}
	}
	// createNeeds returns what a create of t needs: create on t and its new status, and
	// update on the rack that t sits in.
	createNeeds := func(t task.Task) []need {
		return []need{
			{access.ActionCreate, t.ResourceID()},
			{access.ActionCreate, resource.ID{Type: resource.TypeStatus}},
			{access.ActionUpdate, t.Rack.ResourceID()},
		}
	}
	Describe("With an idempotency key", func() {
		var (
			u   user.User
			t   task.Task
			key string
		)
		BeforeEach(func(ctx SpecContext) {
			u = createUser(ctx)
			t = newTask()
			grantAll(ctx, u, createNeeds(t)...)
			grantAll(ctx, u, need{access.ActionRetrieve, t.ResourceID()})
			key = uuid.New().String()
		})
		send := func(ctx context.Context, name string) (apitask.CreateResponse, error) {
			sent := t
			sent.Name = name
			return create(
				KeyedCtx(AuthedCtx(ctx, u), key),
				apitask.CreateRequest{Tasks: []task.Task{sent}},
			)
		}

		It("Should return the same task for a retry", func(ctx SpecContext) {
			first := MustSucceed(send(ctx, t.Name))
			second := MustSucceed(send(ctx, t.Name))
			Expect(second.Tasks).To(HaveLen(1))
			Expect(second.Tasks[0].Key).To(Equal(t.Key))
			Expect(first.Tasks[0].Status).ToNot(BeNil())
			Expect(second.Tasks[0].Status).ToNot(BeNil())
			Expect(second.Tasks[0].Status.Key).To(Equal(first.Tasks[0].Status.Key))
			Expect(second.Tasks[0].Status.Variant).
				To(Equal(first.Tasks[0].Status.Variant))
			Expect(second.Tasks[0].Status.Message).
				To(Equal(first.Tasks[0].Status.Message))
		})

		It("Should send no broadcast for a retry", func(ctx SpecContext) {
			MustSucceed(send(ctx, t.Name))
			rec := &Recorder[task.Key, task.Action]{}
			DeferCleanup(svc.Task.OnAction(rec.Record))
			MustSucceed(send(ctx, t.Name))
			Expect(rec.Snapshot()).To(BeEmpty())
		})

		It("Should return a not found error for a deleted task", func(ctx SpecContext) {
			MustSucceed(send(ctx, t.Name))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Task.NewWriter(tx).Delete(ctx, t.Key, false)
			})).To(Succeed())
			Expect(send(ctx, t.Name)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should fail a retry whose stored status does not decode", func(
			ctx SpecContext,
		) {
			MustSucceed(send(ctx, t.Name))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &status.Status[string]{
					Owner:   new(t.ResourceID()),
					Name:    t.Name,
					Variant: status.VariantError,
					Time:    telem.Now(),
					Details: "not task details",
				})
			})).To(Succeed())
			Expect(send(ctx, t.Name)).Error().
				To(MatchError(ContainSubstring("msgpack")))
		})

		It("Should deny a retry without retrieve on the task", func(ctx SpecContext) {
			u = createUser(ctx)
			grantAll(ctx, u, createNeeds(t)...)
			MustSucceed(send(ctx, t.Name))
			Expect(send(ctx, t.Name)).Error().
				To(Denied(u, access.ActionRetrieve, t.ResourceID()))
		})

		It("Should return a mismatch for another request", func(ctx SpecContext) {
			MustSucceed(send(ctx, t.Name))
			Expect(send(ctx, "Other")).Error().To(MatchError(idempotency.ErrMismatch))
		})
	})

	It(
		"Should stamp the dispatch key onto the create broadcast",
		func(ctx SpecContext) {
			u := createUser(ctx)
			t := newTask()
			grantAll(ctx, u, createNeeds(t)...)
			var keys []string
			DeferCleanup(svc.Task.OnAction(func(
				_ context.Context,
				f actions.Scoped[task.Key, task.Action],
			) {
				keys = append(keys, f.DispatchKey)
			}))
			res := MustSucceed(create(AuthedCtx(ctx, u), apitask.CreateRequest{
				Tasks:       []task.Task{t},
				DispatchKey: "dk-create",
			}))
			Expect(res.Tasks).To(HaveLen(1))
			Expect(keys).To(Equal([]string{"dk-create"}))
		},
	)

	DescribeTable(
		"Should refuse the create and store nothing",
		func(ctx SpecContext, refused int) {
			u := createUser(ctx)
			t := newTask()
			needs := createNeeds(t)
			grantAll(ctx, u, slices.Delete(slices.Clone(needs), refused, refused+1)...)
			Expect(create(AuthedCtx(ctx, u), apitask.CreateRequest{
				Tasks: []task.Task{t},
			})).Error().To(denied(u, needs[refused].action, needs[refused].object))
			Expect(svc.Task.NewRetrieve().
				Where(task.MatchKeys(t.Key)).
				Exists(ctx, node.DB)).To(BeFalse())
		},
		Entry("without create on the task", 0),
		Entry("without update on its rack", 2),
	)

	It(
		"Should refuse a config that names a secret the subject cannot retrieve",
		func(ctx SpecContext) {
			u := createUser(ctx)
			routingKey := createSecret(ctx)
			t := alertsNaming(routingKey)
			t.Key = uuid.New()
			grantAll(ctx, u, createNeeds(t)...)
			Expect(create(AuthedCtx(ctx, u), apitask.CreateRequest{
				Tasks: []task.Task{t},
			})).Error().
				To(denied(u, access.ActionRetrieve, secret.ResourceID(routingKey)))
			Expect(svc.Task.NewRetrieve().
				Where(task.MatchKeys(t.Key)).
				Exists(ctx, node.DB)).To(BeFalse())
		},
	)

	It("Should store a config that names a channel only for a subject that can "+
		"retrieve the channel", func(ctx SpecContext) {
		u := createUser(ctx)
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		t := task.Task{
			Key:  uuid.New(),
			Type: "opc_read",
			Rack: new(svc.Rack.EmbeddedKey),
			Name: "Read " + uuid.New().String(),
			Config: msgpack.EncodedJSON{"channels": []any{
				map[string]any{"key": "a", "channel": ch.Key()},
			}},
		}
		grantAll(ctx, u, createNeeds(t)...)
		req := apitask.CreateRequest{Tasks: []task.Task{t}}
		id := channel.ResourceID(ch.Key())
		Expect(create(AuthedCtx(ctx, u), req)).Error().
			To(denied(u, access.ActionRetrieve, id))
		grant(ctx, access.ActionRetrieve, u.ResourceID(), id)
		MustSucceed(create(AuthedCtx(ctx, u), req))
	})

	It(
		"Should create a task whose config names a secret the subject can retrieve",
		func(ctx SpecContext) {
			u := createUser(ctx)
			routingKey := createSecret(ctx)
			t := alertsNaming(routingKey)
			t.Key = uuid.New()
			grantAll(ctx, u, createNeeds(t)...)
			grant(
				ctx,
				access.ActionRetrieve,
				u.ResourceID(),
				secret.ResourceID(routingKey),
			)
			MustSucceed(create(AuthedCtx(ctx, u), apitask.CreateRequest{
				Tasks: []task.Task{t},
			}))
			Expect(retrieveTask(ctx, t.Key).Config["routing_key"]).
				To(Equal(routingKey.String()))
		},
	)
})

var _ = Describe("Retrieve", func() {
	It("Should leave out the tasks that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		granted := createTask(ctx)
		createTask(ctx)
		grant(ctx, access.ActionRetrieve, u.ResourceID(), granted.ResourceID())
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitask.RetrieveRequest{}))
		Expect(res.Tasks).To(HaveExactElements(HaveField("Key", granted.Key)))
	})

	It("Should attach only each task's own status", func(ctx SpecContext) {
		u := createUser(ctx)
		withStatus := createTask(ctx)
		withoutStatus := createTask(ctx)
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Status.NewWriter(tx).DeleteOwned(ctx, withoutStatus.ResourceID())
		})).To(Succeed())
		grant(
			ctx, access.ActionRetrieve, u.ResourceID(),
			withStatus.ResourceID(), withoutStatus.ResourceID(),
		)
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitask.RetrieveRequest{
			Where: &task.Where{Key: &filter.Set[task.Key]{
				In: []task.Key{withoutStatus.Key, withStatus.Key},
			}},
			IncludeStatus: true,
		}))
		Expect(res.Tasks).To(HaveLen(2))
		Expect(res.Tasks[0].Key).To(Equal(withoutStatus.Key))
		Expect(res.Tasks[0].Status).To(BeNil())
		Expect(res.Tasks[1].Key).To(Equal(withStatus.Key))
		Expect(res.Tasks[1].Status.Owner).To(HaveValue(Equal(withStatus.ResourceID())))
	})

	It("Should keep only the tasks that run the given Arcs", func(ctx SpecContext) {
		u := createUser(ctx)
		grant(ctx, access.ActionRetrieve, u.ResourceID(), resource.ID{
			Type: resource.TypeTask,
		})
		deployed := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:   "Deployed",
			Source: arc.Source{Variant: arc.GraphSource{}},
		}}}
		other := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:   "Other",
			Source: arc.Source{Variant: arc.GraphSource{}},
		}}}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Arc.NewWriter(tx).Create(ctx, &deployed)
		})).To(Succeed())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Arc.NewWriter(tx).Create(ctx, &other)
		})).To(Succeed())
		update := arc.TaskUpdate{Rack: new(svc.Rack.EmbeddedKey)}
		var tsk *task.Task
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			tsk, err = svc.Arc.NewWriter(tx).
				UpdateTask(ctx, deployed.Base().Key, update)
			return err
		})).To(Succeed())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.Arc.NewWriter(tx).UpdateTask(ctx, other.Base().Key, update)
			return err
		})).To(Succeed())
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitask.RetrieveRequest{
			Where: &task.Where{Arcs: []uuid.UUID{deployed.Base().Key}},
		}))
		Expect(res.Tasks).To(HaveLen(1))
		Expect(res.Tasks[0].Key).To(Equal(tsk.Key))
	})

	It("Should keep only the tasks whose config uses the given ICDs", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grant(ctx, access.ActionRetrieve, u.ResourceID(), resource.ID{
			Type: resource.TypeTask,
		})
		createUsing := func(ic icd.ICD, r *rack.Key) task.Task {
			GinkgoHelper()
			t := task.Task{
				Type: kafka.WriteTaskType,
				Rack: r,
				Name: "Setpoints " + uuid.New().String(),
				Config: msgpack.EncodedJSON{"targets": []any{map[string]any{
					"key":     "plant",
					"topic":   "plant",
					"icd":     ic.Key.String(),
					"message": map[string]any{"message": ic.Messages[0].Key.String()},
				}}},
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			return t
		}
		createICD := func() icd.ICD {
			GinkgoHelper()
			ic := icd.ICD{Name: uuid.New().String(), Messages: []icd.Message{{
				Key:     uuid.New(),
				Name:    "Setpoint",
				Payload: icd.Payload{Variant: icd.JSONPayload{}},
			}}}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ICD.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
			return ic
		}
		used := createICD()
		saved := createUsing(used, new(svc.Rack.EmbeddedKey))
		draft := createUsing(used, nil)
		createUsing(createICD(), new(svc.Rack.EmbeddedKey))
		createTask(ctx)
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitask.RetrieveRequest{
			Where: &task.Where{ICDs: []uuid.UUID{used.Key}},
		}))
		Expect(res.Tasks).To(ConsistOf(
			HaveField("Key", saved.Key),
			HaveField("Key", draft.Key),
		))
	})

	It("Should keep only the tasks whose config uses the given devices", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grant(ctx, access.ActionRetrieve, u.ResourceID(), resource.ID{
			Type: resource.TypeTask,
		})
		createDevice := func(serial uint32) ljdevice.Key {
			GinkgoHelper()
			dev := ljdevice.Device{
				Rack:       svc.Rack.EmbeddedKey,
				Name:       uuid.New().String(),
				Serial:     serial,
				Connection: ljdevice.ConnectionUSB,
				Model:      ljdevice.ModelT7,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.LabJack.Devices.NewWriter(tx).Create(ctx, &dev)
			})).To(Succeed())
			return dev.Key
		}
		createUsing := func(device ljdevice.Key, r *rack.Key) task.Key {
			GinkgoHelper()
			t := task.Task{
				Type:   "labjack_read",
				Rack:   r,
				Name:   "Read " + uuid.New().String(),
				Config: msgpack.EncodedJSON{"device": device.String()},
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			return t.Key
		}
		used := createDevice(470020001)
		saved := createUsing(used, new(svc.Rack.EmbeddedKey))
		draft := createUsing(used, nil)
		createUsing(createDevice(470020002), new(svc.Rack.EmbeddedKey))
		createTask(ctx)
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitask.RetrieveRequest{
			Where: &task.Where{Devices: []resource.ID{ljdevice.ResourceID(used)}},
		}))
		Expect(res.Tasks).To(ConsistOf(
			HaveField("Key", saved),
			HaveField("Key", draft),
		))
	})

	It("Should treat a missing key as a non-match", func(ctx SpecContext) {
		u := createUser(ctx)
		t := createTask(ctx)
		missing := uuid.New()
		grant(
			ctx,
			access.ActionRetrieve,
			u.ResourceID(),
			t.ResourceID(),
			task.ResourceID(missing),
		)
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitask.RetrieveRequest{
			Where: &task.Where{Key: &filter.Set[task.Key]{
				In: []task.Key{t.Key, missing},
			}},
		}))
		Expect(res.Tasks).To(HaveLen(1))
		Expect(res.Tasks[0].Key).To(Equal(t.Key))
	})

	It("Should return the tasks whose name matches the search term", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		match := task.Task{
			Type: pagerduty.AlertTaskType,
			Rack: new(svc.Rack.EmbeddedKey),
			Name: "Cryostat pressure",
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Create(ctx, &match)
		})).To(Succeed())
		other := createTask(ctx)
		grant(
			ctx, access.ActionRetrieve, u.ResourceID(),
			match.ResourceID(), other.ResourceID(),
		)
		res := MustSucceed(retrieve(AuthedCtx(ctx, u), apitask.RetrieveRequest{
			SearchTerm: "cryostat",
		}))
		Expect(res.Tasks).To(HaveExactElements(HaveField("Key", match.Key)))
	})

	It("Should return a path error for an invalid regex", func(ctx SpecContext) {
		u := createUser(ctx)
		Expect(retrieve(AuthedCtx(ctx, u), apitask.RetrieveRequest{
			Where: &task.Where{Type: &filter.String{Regex: new("(a")}},
		})).Error().To(SatisfyAll(
			BeAssignableToTypeOf(validate.PathError{}),
			MatchError(
				"where.type.regex: error parsing regexp: missing closing ): `(a`: validation error",
			),
		))
	})
})

var _ = Describe("RetrieveRequest", func() {
	It("Should reject a request member that it does not declare", func() {
		var req apitask.RetrieveRequest
		Expect(json.Unmarshal([]byte(`{"names":["Task"]}`), &req)).To(SatisfyAll(
			BeAssignableToTypeOf(&json.SemanticError{}),
			MatchError(ContainSubstring(`unknown object member name "names"`)),
		))
	})
})

// createRunningTask creates a task on a new rack, because the rack monitor marks the
// tasks of a rack that is silent for a health check interval as not running.
func createRunningTask(ctx SpecContext, running bool) task.Task {
	GinkgoHelper()
	r := rack.Rack{Name: "Driver"}
	Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Rack.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	t := task.Task{
		Type: pagerduty.AlertTaskType,
		Rack: new(r.Key),
		Name: "Running " + uuid.New().String(),
		Status: &task.Status{
			Variant: status.VariantSuccess,
			Message: "Task is running",
			Time:    telem.Now(),
			Details: task.StatusDetails{Running: running},
		},
	}
	Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Task.NewWriter(tx).Create(ctx, &t)
	})).To(Succeed())
	return t
}

// reportStopped writes the status a task writes when it stops.
func reportStopped(ctx context.Context, t task.Task) {
	GinkgoHelper()
	stat := task.Status{
		Owner:   new(t.ResourceID()),
		Variant: status.VariantSuccess,
		Message: "Stopped task",
		Time:    telem.Now(),
	}
	Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.Status.NewWriter(tx).Set(ctx, &stat)
	})).To(Succeed())
}

// streamCommands sends each command for one of the tasks with keys that is written to
// the task command channel on the returned channel. It drops the commands for other
// tasks, such as a stop that an earlier spec cancelled but still wrote. It returns once
// the stream is live.
func streamCommands(ctx SpecContext, keys ...task.Key) <-chan task.Command {
	GinkgoHelper()
	streamer := MustSucceed(svc.Framer.NewStreamer(ctx, framer.StreamerConfig{
		Keys:        channel.Keys{svc.Task.CommandChannelKey()},
		SendOpenAck: true,
	}))
	requests, responses := confluencetestutil.Attach(streamer, 2)
	sCtx, cancel := signal.Isolated()
	shutdown := signal.NewHardShutdown(sCtx, cancel)
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	Eventually(responses.Outlet()).Should(Receive())
	commands := make(chan task.Command, 16)
	done := make(chan struct{})
	go func() {
		defer GinkgoRecover()
		defer close(done)
		for res := range responses.Outlet() {
			for series := range res.Frame.Series() {
				for sample := range series.Samples() {
					var cmd task.Command
					Expect(json.Unmarshal(sample, &cmd)).To(Succeed())
					if slices.Contains(keys, cmd.Task) {
						commands <- cmd
					}
				}
			}
		}
	}()
	DeferCleanup(func() {
		requests.Close()
		Eventually(done).Should(BeClosed())
		Expect(shutdown.Close()).To(Succeed())
	})
	return commands
}

var _ = Describe("Delete", func() {
	var u user.User
	BeforeEach(func(ctx SpecContext) { u = createUser(ctx) })
	// deleteOn returns the delete route, bound as the API layer binds it, with the
	// stop timeout on clock.
	deleteOn := func(
		clock xtime.Clock,
		timeout time.Duration,
	) freighter.UnaryHandler[apitask.DeleteRequest, struct{}] {
		GinkgoHelper()
		s := MustSucceed(apitask.NewService(apitask.ServiceConfig{
			DB:        node.DB,
			Task:      svc.Task,
			Status:    svc.Status,
			RBAC:      svc.RBAC,
			Provision: svc.TaskProvision,
			Move:      svc.TaskMove,
			Stopper: MustSucceed(task.NewStopper(task.StopperConfig{
				DB:      node.DB,
				Task:    svc.Task,
				Status:  svc.Status,
				Framer:  svc.Framer,
				Timeout: timeout,
				Clock:   clock,
			})),
		}))
		return bind.WritePrepared(binder, s.PrepareDelete, s.Delete)
	}
	// deleteNeeds returns what a delete of t needs: delete on t and its status, and
	// update on the rack that t leaves.
	deleteNeeds := func(t task.Task) []need {
		return []need{
			{access.ActionDelete, t.ResourceID()},
			{access.ActionDelete, resource.ID{Type: resource.TypeStatus}},
			{access.ActionUpdate, t.Rack.ResourceID()},
		}
	}
	expectGone := func(ctx SpecContext, key task.Key) {
		GinkgoHelper()
		var t task.Task
		Expect(svc.Task.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, node.DB)).To(MatchError(query.ErrNotFound))
	}
	It("Should release the channels of a running task", func(ctx SpecContext) {
		t := createRunningTask(ctx, true)
		grantAll(ctx, u, deleteNeeds(t)...)
		ch := channel.Channel{
			Name:     "task_" + strings.ReplaceAll(uuid.New().String(), "-", "_"),
			DataType: telem.TimestampT,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		w := MustSucceed(svc.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{ch.Key()},
			Start:          telem.Now(),
			ControlSubject: testSubject,
		}))
		commands := streamCommands(ctx, t.Key)
		driver := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(driver)
			var cmd task.Command
			Eventually(commands).Should(Receive(&cmd))
			Expect(cmd.Task).To(Equal(t.Key))
			Expect(cmd.Type).To(Equal("stop"))
			Expect(w.Close()).To(Succeed())
			reportStopped(ctx, t)
		}()
		Expect(deleteOn(&timetestutil.Clock{}, 10*time.Second)(
			AuthedCtx(ctx, u), apitask.DeleteRequest{Keys: []task.Key{t.Key}},
		)).Error().ToNot(HaveOccurred())
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		Eventually(driver).Should(BeClosed())
		expectGone(ctx, t.Key)
	})
	It(
		"Should return as soon as a running task reports its stop",
		func(ctx SpecContext) {
			t := createRunningTask(ctx, true)
			grantAll(ctx, u, deleteNeeds(t)...)
			commands := streamCommands(ctx, t.Key)
			driver := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(driver)
				Eventually(commands).Should(Receive())
				reportStopped(ctx, t)
			}()
			// The clock never moves, so the delete returns only on the report.
			Expect(deleteOn(&timetestutil.Clock{}, 5*time.Second)(
				AuthedCtx(ctx, u), apitask.DeleteRequest{Keys: []task.Key{t.Key}},
			)).Error().ToNot(HaveOccurred())
			Eventually(driver).Should(BeClosed())
			expectGone(ctx, t.Key)
		},
	)
	It("Should stop a batch that never acks within one timeout", func(ctx SpecContext) {
		const timeout = time.Second
		tasks := []task.Task{
			createRunningTask(ctx, true),
			createRunningTask(ctx, true),
			createRunningTask(ctx, true),
		}
		keys := make([]task.Key, len(tasks))
		for i, t := range tasks {
			keys[i] = t.Key
			grantAll(ctx, u, deleteNeeds(t)...)
		}
		commands := streamCommands(ctx, keys...)
		clock := &timetestutil.Clock{}
		done := make(chan error, 1)
		go func() {
			_, err := deleteOn(clock, timeout)(
				AuthedCtx(ctx, u), apitask.DeleteRequest{Keys: keys},
			)
			done <- err
		}()
		stopped := make([]task.Key, 0, len(tasks))
		for range tasks {
			var cmd task.Command
			Eventually(commands).Should(Receive(&cmd))
			Expect(cmd.Type).To(Equal("stop"))
			stopped = append(stopped, cmd.Task)
		}
		Expect(stopped).To(ConsistOf(keys))
		Expect(clock.Pending()).To(Equal(1))
		Expect(done).ToNot(Receive())
		clock.Advance(timeout)
		Eventually(done).Should(Receive(Succeed()))
		Consistently(commands, 100*time.Millisecond).ShouldNot(Receive())
		for _, key := range keys {
			expectGone(ctx, key)
		}
	})
	It("Should stop only the requested task", func(ctx SpecContext) {
		target := createRunningTask(ctx, true)
		other := createRunningTask(ctx, true)
		grantAll(ctx, u, deleteNeeds(target)...)
		commands := streamCommands(ctx, target.Key, other.Key)
		// The clock moves only once the command arrives, so the timeout cannot end the
		// stop before it sends the command.
		const timeout = time.Second
		clock := &timetestutil.Clock{}
		deleteTasks := deleteOn(clock, timeout)
		done := make(chan error, 1)
		go func() {
			_, err := deleteTasks(
				AuthedCtx(ctx, u), apitask.DeleteRequest{Keys: []task.Key{target.Key}},
			)
			done <- err
		}()
		var cmd task.Command
		Eventually(commands).Should(Receive(&cmd))
		Expect(cmd.Task).To(Equal(target.Key))
		clock.Advance(timeout)
		Eventually(done).Should(Receive(Succeed()))
		Consistently(commands, 100*time.Millisecond).ShouldNot(Receive())
		expectGone(ctx, target.Key)
	})
	DescribeTable(
		"Should keep the task when the caller cancels",
		func(ctx SpecContext, after time.Duration) {
			t := createRunningTask(ctx, true)
			grantAll(ctx, u, deleteNeeds(t)...)
			reqCtx, cancel := context.WithCancel(ctx)
			defer time.AfterFunc(after, cancel).Stop()
			if after == 0 {
				cancel()
			}
			Expect(deleteOn(&timetestutil.Clock{}, 10*time.Second)(
				AuthedCtx(reqCtx, u), apitask.DeleteRequest{Keys: []task.Key{t.Key}},
			)).Error().To(MatchError(context.Canceled))
			Expect(retrieveTask(ctx, t.Key).Key).To(Equal(t.Key))
		},
		Entry("before the stop", time.Duration(0)),
		Entry("during the wait", 50*time.Millisecond),
	)
	DescribeTable(
		"Should not wait for a task that is not running",
		func(ctx SpecContext, create func(SpecContext) task.Task) {
			t := create(ctx)
			grantAll(ctx, u, deleteNeeds(t)...)
			commands := streamCommands(ctx, t.Key)
			Expect(deleteOn(&timetestutil.Clock{}, 10*time.Second)(
				AuthedCtx(ctx, u), apitask.DeleteRequest{Keys: []task.Key{t.Key}},
			)).Error().ToNot(HaveOccurred())
			Consistently(commands, 100*time.Millisecond).ShouldNot(Receive())
			expectGone(ctx, t.Key)
		},
		Entry("never started", func(ctx SpecContext) task.Task {
			t := createTask(ctx)
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Delete(
					ctx, t.ResourceID().String(),
				)
			})).To(Succeed())
			return t
		}),
		Entry("stopped", func(ctx SpecContext) task.Task {
			return createRunningTask(ctx, false)
		}),
		// The rack monitor clears the running flag of a task on a silent rack.
		Entry("on an offline Driver", func(ctx SpecContext) task.Task {
			t := createRunningTask(ctx, true)
			reportStopped(ctx, t)
			return t
		}),
	)
	It("Should not stop a task the caller cannot delete", func(ctx SpecContext) {
		t := createRunningTask(ctx, true)
		grantAll(ctx, u, deleteNeeds(t)[1:]...)
		commands := streamCommands(ctx, t.Key)
		Expect(deleteOn(&timetestutil.Clock{}, time.Second)(
			AuthedCtx(ctx, u), apitask.DeleteRequest{Keys: []task.Key{t.Key}},
		)).Error().To(denied(u, access.ActionDelete, t.ResourceID()))
		Consistently(commands, 100*time.Millisecond).ShouldNot(Receive())
		Expect(retrieveTask(ctx, t.Key).Key).To(Equal(t.Key))
	})
	DescribeTable(
		"Should refuse the delete and keep the task",
		func(
			ctx SpecContext,
			refused int,
			object func(SpecContext, task.Task) resource.ID,
		) {
			t := createTask(ctx)
			needs := deleteNeeds(t)
			grantAll(ctx, u, slices.Delete(slices.Clone(needs), refused, refused+1)...)
			grantAll(ctx, u, need{access.ActionRetrieve, object(ctx, t)})
			Expect(deleteOn(&timetestutil.Clock{}, time.Second)(
				AuthedCtx(ctx, u), apitask.DeleteRequest{Keys: []task.Key{t.Key}},
			)).Error().To(denied(u, needs[refused].action, object(ctx, t)))
			Expect(retrieveTask(ctx, t.Key).Key).To(Equal(t.Key))
		},
		Entry("without delete on its status", 1, statusOf),
		Entry(
			"without update on its rack",
			2,
			func(_ SpecContext, t task.Task) resource.ID { return t.Rack.ResourceID() },
		),
	)
})

var _ = Describe("Import", func() {
	var (
		u    user.User
		name string
	)
	BeforeEach(func(ctx SpecContext) {
		u = createUser(ctx)
		name = "Imported " + uuid.New().String()
	})
	grantTypes := func(ctx SpecContext, types ...resource.Type) {
		GinkgoHelper()
		for _, t := range types {
			grant(ctx, access.ActionCreate, u.ResourceID(), resource.ID{Type: t})
		}
	}
	deniedOnType := func(action access.Action, t resource.Type) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring("%s cannot %s %s:", u.ResourceID(), action, t)),
		)
	}
	tasksNamed := func(ctx SpecContext, name string) int {
		GinkgoHelper()
		var tasks []task.Task
		Expect(svc.Task.NewRetrieve().Entries(&tasks).Exec(ctx, node.DB)).To(Succeed())
		return len(
			lo.Filter(tasks, func(t task.Task, _ int) bool { return t.Name == name }),
		)
	}
	secretsNamed := func(ctx SpecContext, name string) int {
		GinkgoHelper()
		var secrets []secret.Secret
		Expect(svc.Secret.NewRetrieve().Entries(&secrets).Exec(ctx, node.DB)).
			To(Succeed())
		return len(lo.Filter(secrets, func(s secret.Secret, _ int) bool {
			return s.Base().Name == name
		}))
	}

	Describe("File", func() {
		importLegacy := func(ctx SpecContext) (apiimex.ImportResponse, error) {
			GinkgoHelper()
			var env apiimex.ImportRequest
			Expect(json.Unmarshal(fmt.Appendf(nil,
				`{"type":%q,"name":%q,"routingKey":"rk-legacy","autoStart":false,`+
					`"alerts":[]}`,
				pagerduty.AlertTaskType,
				name,
			), &env)).To(Succeed())
			fctx := AuthedCtx(ctx, u)
			fctx.Set("params", `{"filename":"Legacy.json"}`)
			return importFile(fctx, env)
		}
		It("Should move the plain key of a legacy alert file into a new secret", func(
			ctx SpecContext,
		) {
			grantTypes(ctx, resource.TypeTask, resource.TypeStatus, resource.TypeSecret)
			MustSucceed(importLegacy(ctx))
			Expect(tasksNamed(ctx, name)).To(Equal(1))
			Expect(secretsNamed(ctx, name+" routing key")).To(Equal(1))
		})
		It("Should refuse a legacy alert file without create on secrets", func(
			ctx SpecContext,
		) {
			grantTypes(ctx, resource.TypeTask, resource.TypeStatus)
			Expect(importLegacy(ctx)).Error().
				To(deniedOnType(access.ActionCreate, resource.TypeSecret))
			Expect(tasksNamed(ctx, name)).To(BeZero())
			Expect(secretsNamed(ctx, name+" routing key")).To(BeZero())
		})
	})

	Describe("Project", func() {
		importProject := func(
			ctx SpecContext,
			routingKey secret.Key,
		) (apiproject.ImportResponse, error) {
			fctx := AuthedCtx(ctx, u)
			fctx.Set("params", `{"filename":"Alerts.zip"}`)
			return importBundle(fctx, zip.Files{
				"manifest.json": fmt.Appendf(nil,
					`{"version":1,"type":"project","name":%q}`, name,
				),
				"Alerts.json": fmt.Appendf(nil,
					`{"version":2,"type":%q,"name":%q,"routing_key":%q,`+
						`"auto_start":false,"alerts":[]}`,
					pagerduty.AlertTaskType,
					name,
					routingKey,
				),
			})
		}
		It("Should import a task that names a secret the subject can retrieve", func(
			ctx SpecContext,
		) {
			routingKey := createSecret(ctx)
			grantTypes(
				ctx,
				resource.TypeProject,
				resource.TypeTask,
				resource.TypeStatus,
			)
			grant(
				ctx,
				access.ActionRetrieve,
				u.ResourceID(),
				secret.ResourceID(routingKey),
			)
			MustSucceed(importProject(ctx, routingKey))
			Expect(tasksNamed(ctx, name)).To(Equal(1))
		})
		It("Should refuse a task that names a secret the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			routingKey := createSecret(ctx)
			grantTypes(
				ctx,
				resource.TypeProject,
				resource.TypeTask,
				resource.TypeStatus,
			)
			Expect(importProject(ctx, routingKey)).Error().
				To(denied(u, access.ActionRetrieve, secret.ResourceID(routingKey)))
			Expect(tasksNamed(ctx, name)).To(BeZero())
		})
	})
})

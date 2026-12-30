// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package move_test

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	labjack "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	ni "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type fields = map[string]any

var errUndo = errors.New("undo")

func unique(prefix string) string { return prefix + uuid.New().String()[:8] }

func createChannels(ctx SpecContext, n int) channel.Keys {
	GinkgoHelper()
	created := make([]channel.Channel, n)
	for i := range created {
		created[i] = channel.Channel{
			Name: unique("c"), DataType: telem.Float32T, Virtual: true,
		}
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channels.NewWriter(tx).CreateMany(ctx, &created)
	})).To(Succeed())
	keys := make(channel.Keys, n)
	for i, ch := range created {
		keys[i] = ch.Key()
	}
	return keys
}

func nameOf(ctx SpecContext, id resource.ID) string {
	GinkgoHelper()
	return MustSucceed(resources.Names(ctx, db, []resource.ID{id}))[0]
}

// createLabJack returns the ID and the name of a new T7.
func createLabJack(ctx SpecContext) (resource.ID, string) {
	GinkgoHelper()
	return createLabJackModel(ctx, labjack.ModelT7)
}

func createLabJackModel(ctx SpecContext, model labjack.Model) (resource.ID, string) {
	GinkgoHelper()
	d := labjack.Device{
		Rack: racks.EmbeddedKey, Name: unique("daq "), Serial: rand.Uint32(),
		Connection: labjack.ConnectionUSB, Model: model,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return labjackSvc.Devices.NewWriter(tx).Create(ctx, &d)
	})).To(Succeed())
	return labjack.ResourceID(d.Key), d.Name
}

// createModules returns the IDs of n new NI modules in one chassis.
func createModules(ctx SpecContext, n int) []resource.ID {
	GinkgoHelper()
	ids := make([]resource.ID, n)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		c := chassis.Chassis{
			Rack: racks.EmbeddedKey, Name: unique("cDAQ"), Model: "cDAQ-9178",
		}
		c.ResourceName = c.Name
		if err := niSvc.Chassis.NewWriter(tx).Create(ctx, &c); err != nil {
			return err
		}
		for i := range ids {
			d := ni.Device{
				Rack: racks.EmbeddedKey, Name: unique("Mod"), Model: "NI 9205",
				Chassis: &c.Key,
			}
			d.ResourceName = d.Name
			if err := niSvc.Devices.NewWriter(tx).Create(ctx, &d); err != nil {
				return err
			}
			ids[i] = ni.ResourceID(d.Key)
		}
		return nil
	})).To(Succeed())
	return ids
}

func create(ctx SpecContext, taskType string, cfg fields) task.Key {
	GinkgoHelper()
	t := task.Task{
		Name: unique("task "), Type: taskType, Config: msgpack.EncodedJSON(cfg),
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return tasks.NewWriter(tx).Create(ctx, &t)
	})).To(Succeed())
	return t.Key
}

func retrieve(ctx context.Context, key task.Key) (t task.Task) {
	GinkgoHelper()
	Expect(tasks.NewRetrieve().
		Where(task.MatchKeys(key)).
		Entry(&t).
		Exec(ctx, db)).To(Succeed())
	return t
}

// input returns the entry with key of a LabJack read task.
func input(key, port string, ch channel.Key, more ...fields) fields {
	e := fields{"key": key, "type": "analog", "port": port, "channel": ch}
	for _, m := range more {
		maps.Copy(e, m)
	}
	return e
}

// output returns the entry with key of a LabJack write task.
func output(key, port string, cmd, state channel.Key) fields {
	return fields{
		"key": key, "type": "analog", "port": port,
		"cmd_channel": cmd, "state_channel": state,
	}
}

func readOn(ctx SpecContext, dev resource.ID, entries ...fields) task.Key {
	GinkgoHelper()
	return create(ctx, "labjack_read", fields{"device": dev.Key, "channels": entries})
}

func writeOn(ctx SpecContext, dev resource.ID, entries ...fields) task.Key {
	GinkgoHelper()
	return create(ctx, "labjack_write", fields{"device": dev.Key, "channels": entries})
}

// at returns where the task with key uses ch.
func at(ctx SpecContext, key task.Key, ch channel.Key) []move.Spot {
	GinkgoHelper()
	t := retrieve(ctx, key)
	store := MustBeOK(configs.Store(t.Type))
	var spots []move.Spot
	for _, p := range MustSucceed(store.Points(ctx, db, key)) {
		if p.Channel == ch {
			spots = append(spots, move.Spot{Device: p.Device, Address: p.Address})
		}
	}
	return spots
}

func apply(
	ctx SpecContext,
	swap bool,
	changes ...move.Change,
) (res move.Result, err error) {
	err = db.WithTx(ctx, func(tx gorp.Tx) error {
		res, err = svc.NewWriter(tx, nil).Apply(ctx, changes, swap)
		return err
	})
	return res, err
}

func to(ch channel.Key, dev resource.ID, address string) move.Change {
	return move.Change{Channel: ch, To: address, Device: dev.Key}
}

func refusal(path, message string) OmegaMatcher {
	return SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring(path)),
		MatchError(ContainSubstring(message)),
	)
}

var _ = Describe("Writer", func() {
	Describe("Apply", func() {
		var (
			dev  resource.ID
			keys channel.Keys
		)
		BeforeEach(func(ctx SpecContext) {
			dev, _ = createLabJack(ctx)
			keys = createChannels(ctx, 5)
		})
		spot := func(address string) move.Spot {
			return move.Spot{Device: dev, Address: address}
		}

		It("Should move a channel to another port of its device", func(
			ctx SpecContext,
		) {
			key := readOn(ctx, dev,
				input("a", "AIN0", keys[0], fields{"range": 1, "name": "ox"}),
				input("b", "AIN1", keys[1]),
			)
			before := retrieve(ctx, key)
			res := MustSucceed(apply(ctx, false, to(keys[0], resource.ID{}, "AIN8")))
			place := func(address string) move.Place {
				return move.Place{
					Spot: spot(address), DeviceName: nameOf(ctx, dev),
					Task: key, TaskName: before.Name,
				}
			}
			Expect(res).To(Equal(move.Result{Moved: []move.Moved{{
				Channels: channel.Keys{keys[0]},
				From:     place("AIN0"),
				To:       place("AIN8"),
			}}}))
			after := retrieve(ctx, key)
			Expect(after.ConfigHash).ToNot(Equal(before.ConfigHash))
			Expect(after.Config["channels"]).To(HaveExactElements(
				SatisfyAll(
					HaveKeyWithValue("key", "a"),
					HaveKeyWithValue("name", "ox"),
					HaveKeyWithValue("port", "AIN8"),
					HaveKeyWithValue("range", BeNumerically("==", 1)),
				),
				HaveKeyWithValue("port", "AIN1"),
			))
		})

		It("Should return nothing for a channel that is there already", func(
			ctx SpecContext,
		) {
			key := readOn(ctx, dev, input("a", "AIN0", keys[0]))
			before := retrieve(ctx, key)
			Expect(apply(ctx, false, to(keys[0], dev, "AIN0"))).To(BeZero())
			Expect(retrieve(ctx, key)).To(Equal(before))
		})

		DescribeTable("Should move the state of an output with its command",
			func(ctx SpecContext, named int) {
				key := writeOn(ctx, dev, output("a", "DAC0", keys[0], keys[1]))
				res := MustSucceed(apply(ctx, false, to(keys[named], dev, "DAC1")))
				Expect(res.Moved).To(HaveLen(1))
				Expect(res.Moved[0].Channels).To(Equal(keys[:2]))
				Expect(at(ctx, key, keys[0])).To(Equal([]move.Spot{spot("DAC1")}))
				Expect(at(ctx, key, keys[1])).To(Equal([]move.Spot{spot("DAC1")}))
			},
			Entry("by the command", 0),
			Entry("by the state", 1),
		)

		It("Should keep a channel in its task when the key of its device is uppercase",
			func(ctx SpecContext) {
				key := readOn(ctx, dev,
					input("a", "AIN0", keys[0]), input("b", "AIN1", keys[1]),
				)
				upper := strings.ToUpper(dev.Key)
				res := MustSucceed(apply(ctx, false, move.Change{
					Channel: keys[0], To: "AIN5", Device: upper, FromDevice: upper,
				}))
				Expect(res.Created).To(BeEmpty())
				Expect(at(ctx, key, keys[0])).To(Equal([]move.Spot{spot("AIN5")}))
			},
		)

		It("Should make one move of two changes to one entry", func(ctx SpecContext) {
			writeOn(ctx, dev, output("a", "DAC0", keys[0], keys[1]))
			Expect(MustSucceed(apply(
				ctx, false, to(keys[0], dev, "DAC1"), to(keys[1], dev, "DAC1"),
			)).Moved).To(HaveLen(1))
		})

		It("Should refuse two targets for one entry", func(ctx SpecContext) {
			writeOn(ctx, dev, output("a", "DAC0", keys[0], keys[1]))
			Expect(apply(
				ctx, false, to(keys[0], dev, "DAC1"), to(keys[1], dev, "DAC0"),
			)).Error().To(refusal("changes.1.to", "which goes to DAC1"))
		})

		It("Should pass ports on in a chain of changes in any order", func(
			ctx SpecContext,
		) {
			key := readOn(ctx, dev,
				input("a", "AIN0", keys[0]),
				input("b", "AIN1", keys[1]),
				input("c", "AIN2", keys[2]),
			)
			Expect(MustSucceed(apply(ctx, false,
				to(keys[0], dev, "AIN1"),
				to(keys[1], dev, "AIN2"),
				to(keys[2], dev, "AIN0"),
			)).Moved).To(HaveLen(3))
			for i, address := range []string{"AIN1", "AIN2", "AIN0"} {
				Expect(at(ctx, key, keys[i])).To(Equal([]move.Spot{spot(address)}))
			}
		})

		Describe("A port that another entry holds", func() {
			It("Should refuse it and name the holder, and change nothing", func(
				ctx SpecContext,
			) {
				key := readOn(ctx, dev,
					input("a", "AIN0", keys[0]),
					input("b", "AIN1", keys[1]),
					input("c", "AIN2", keys[2]),
				)
				before := retrieve(ctx, key)
				Expect(apply(
					ctx, false, to(keys[2], dev, "AIN9"), to(keys[0], dev, "AIN1"),
				)).Error().To(refusal(
					"changes.1.to",
					"AIN1 is taken by "+nameOf(
						ctx,
						channel.ResourceID(keys[1]),
					)+" in "+before.Name,
				))
				Expect(retrieve(ctx, key)).To(Equal(before))
			})

			It("Should give the holder the port that the change leaves", func(
				ctx SpecContext,
			) {
				key := readOn(ctx, dev,
					input("a", "AIN0", keys[0]), input("b", "AIN1", keys[1]),
				)
				res := MustSucceed(apply(ctx, true, to(keys[0], dev, "AIN1")))
				Expect(res.Moved).To(HaveLen(2))
				Expect(res.Moved[1].Channels).To(Equal(channel.Keys{keys[1]}))
				Expect(res.Moved[1].From.Address).To(Equal("AIN1"))
				Expect(res.Moved[1].To.Address).To(Equal("AIN0"))
				Expect(at(ctx, key, keys[0])).To(Equal([]move.Spot{spot("AIN1")}))
				Expect(at(ctx, key, keys[1])).To(Equal([]move.Spot{spot("AIN0")}))
			})

			It("Should refuse a swap when the holder is itself a change", func(
				ctx SpecContext,
			) {
				readOn(ctx, dev,
					input("a", "AIN0", keys[0]), input("b", "AIN1", keys[1]),
				)
				Expect(apply(
					ctx, true, to(keys[0], dev, "AIN5"), to(keys[1], dev, "AIN5"),
				)).Error().To(refusal("changes.0.to", "AIN5 is taken by"))
			})

			It(
				"Should find the holder when the change writes the port another way",
				func(
					ctx SpecContext,
				) {
					readOn(ctx, dev,
						input("a", "AIN0", keys[0]), input("b", "AIN1", keys[1]),
					)
					for _, port := range []string{"1", "01", "AIN01"} {
						Expect(apply(ctx, false, to(keys[0], dev, port))).Error().
							To(refusal("changes.0.to", "AIN1 is taken by"))
					}
				},
			)

			DescribeTable(
				"Should refuse a port on the terminal of another, also with a swap",
				func(ctx SpecContext, swap bool) {
					t4, _ := createLabJackModel(ctx, labjack.ModelT4)
					key := readOn(ctx, t4,
						input("a", "AIN0", keys[0]),
						input("b", "DIO4", keys[1], fields{"type": "digital"}),
					)
					Expect(apply(ctx, swap, to(keys[0], t4, "AIN4"))).Error().
						To(refusal(
							"changes.0.to",
							"AIN4 is on the terminal of DIO4, which is taken by "+
								nameOf(ctx, channel.ResourceID(keys[1]))+
								" in "+retrieve(ctx, key).Name,
						))
				},
				Entry("without a swap", false),
				Entry("with a swap", true),
			)

			Describe("On a terminal of a T4 that another task uses", func() {
				var t4 resource.ID
				BeforeEach(func(ctx SpecContext) {
					t4, _ = createLabJackModel(ctx, labjack.ModelT4)
				})
				digital := func(port string, more fields) fields {
					e := output("a", port, keys[1], keys[2])
					e["type"] = "digital"
					maps.Copy(e, more)
					return e
				}
				takenBy := func(ctx SpecContext, ch channel.Key, holder task.Key) string {
					return " is taken by " + nameOf(ctx, channel.ResourceID(ch)) +
						" in " + retrieve(ctx, holder).Name
				}

				DescribeTable("Should refuse an input beside an output",
					func(ctx SpecContext, swap bool) {
						readOn(ctx, t4, input("a", "AIN0", keys[0]))
						holder := writeOn(ctx, t4, digital("DIO4", nil))
						Expect(apply(ctx, swap, to(keys[0], t4, "AIN4"))).Error().
							To(SatisfyAll(
								refusal(
									"changes.0.to",
									"AIN4 is on the terminal of DIO4, which",
								),
								MatchError(ContainSubstring(
									" in "+retrieve(ctx, holder).Name,
								)),
							))
					},
					Entry("without a swap", false),
					Entry("with a swap", true),
				)

				It("Should refuse an output beside an input", func(ctx SpecContext) {
					holder := readOn(ctx, t4, input("a", "AIN4", keys[0]))
					writeOn(ctx, t4, digital("DIO5", nil))
					Expect(apply(ctx, true, to(keys[1], t4, "DIO4"))).Error().
						To(refusal(
							"changes.0.to",
							"DIO4 is on the terminal of AIN4, which"+
								takenBy(ctx, keys[0], holder),
						))
				})

				It("Should let a disabled output keep it", func(ctx SpecContext) {
					key := readOn(ctx, t4, input("a", "AIN0", keys[0]))
					writeOn(ctx, t4, digital("DIO4", fields{"disabled": true}))
					MustSucceed(apply(ctx, false, to(keys[0], t4, "AIN4")))
					Expect(at(ctx, key, keys[0])).To(Equal([]move.Spot{
						{Device: t4, Address: "AIN4"},
					}))
				})

				It("Should let two read tasks read one analog input", func(
					ctx SpecContext,
				) {
					key := readOn(ctx, t4, input("a", "AIN0", keys[0]))
					readOn(ctx, t4, input("a", "AIN4", keys[1]))
					// The task has to be named, because two tasks use the device.
					change := to(keys[0], t4, "AIN4")
					change.Task = &key
					MustSucceed(apply(ctx, false, change))
					Expect(at(ctx, key, keys[0])[0].Address).To(Equal("AIN4"))
				})
			})

			It("Should let a disabled entry keep it", func(ctx SpecContext) {
				key := readOn(ctx, dev,
					input("a", "AIN0", keys[0]),
					input("b", "AIN1", keys[1], fields{"disabled": true}),
				)
				Expect(MustSucceed(apply(
					ctx, false, to(keys[0], dev, "AIN1"),
				)).Moved).To(HaveLen(1))
				Expect(at(ctx, key, keys[1])).To(Equal([]move.Spot{spot("AIN1")}))
			})

			It("Should let the input of another task keep it", func(ctx SpecContext) {
				readOn(ctx, dev, input("a", "AIN0", keys[0]))
				readOn(ctx, dev, input("a", "AIN1", keys[1]))
				Expect(MustSucceed(apply(
					ctx, false, to(keys[0], dev, "AIN1"),
				)).Moved).To(HaveLen(1))
			})

			It("Should refuse the output of another task, or swap with it", func(
				ctx SpecContext,
			) {
				one := writeOn(ctx, dev, output("a", "DAC0", keys[0], 0))
				two := writeOn(ctx, dev, output("a", "DAC1", keys[1], 0))
				change := to(keys[0], dev, "DAC1")
				Expect(apply(ctx, false, change)).Error().To(refusal(
					"changes.0.to",
					"DAC1 is taken by "+nameOf(ctx, channel.ResourceID(keys[1]))+" in "+
						retrieve(ctx, two).Name,
				))
				Expect(MustSucceed(apply(ctx, true, change)).Moved).To(HaveLen(2))
				Expect(at(ctx, one, keys[0])).To(Equal([]move.Spot{spot("DAC1")}))
				Expect(at(ctx, two, keys[1])).To(Equal([]move.Spot{spot("DAC0")}))
			})

			It("Should name no record that the subject cannot see", func(
				ctx SpecContext,
			) {
				readOn(ctx, dev,
					input("a", "AIN0", keys[0]), input("b", "AIN1", keys[1]),
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx, func(resource.ID) bool {
						return false
					}).Apply(ctx, []move.Change{to(keys[0], dev, "AIN1")}, false)
					return err
				})).To(refusal(
					"changes.0.to", "AIN1 is taken by another channel in another task",
				))
			})

			It("Should leave out the name of a device that is not visible", func(
				ctx SpecContext,
			) {
				readOn(ctx, dev, input("a", "AIN0", keys[0]))
				visible := func(id resource.ID) bool { return id != dev }
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					res, err := svc.NewWriter(tx, visible).Apply(
						ctx, []move.Change{to(keys[0], dev, "AIN1")}, false,
					)
					if err != nil {
						return err
					}
					Expect(res.Moved).To(HaveLen(1))
					Expect(res.Moved[0].From.DeviceName).To(BeEmpty())
					Expect(res.Moved[0].To.DeviceName).To(BeEmpty())
					return nil
				})).To(Succeed())
			})
		})

		Describe("A channel that tasks use at several addresses", func() {
			var (
				one, two task.Key
				second   resource.ID
			)
			BeforeEach(func(ctx SpecContext) {
				one = writeOn(ctx, dev, output("a", "DAC0", keys[0], keys[1]))
				second, _ = createLabJack(ctx)
				two = writeOn(ctx, second, output("a", "DAC1", keys[2], keys[1]))
			})

			It("Should ask which address it leaves", func(ctx SpecContext) {
				Expect(apply(ctx, false, to(keys[1], dev, "DAC1"))).Error().
					To(SatisfyAll(
						refusal(
							"changes.0.from",
							nameOf(ctx, channel.ResourceID(keys[1]))+" is at several",
						),
						MatchError(ContainSubstring(
							"DAC0 in "+retrieve(ctx, one).Name,
						)),
						MatchError(ContainSubstring(
							"DAC1 in "+retrieve(ctx, two).Name,
						)),
					))
			})

			It("Should move the entry at the address it leaves", func(ctx SpecContext) {
				change := to(keys[1], dev, "DAC1")
				change.From = "DAC0"
				MustSucceed(apply(ctx, false, change))
				Expect(at(ctx, one, keys[1])).To(Equal([]move.Spot{spot("DAC1")}))
			})

			DescribeTable("Should move the entry on the device it leaves",
				func(ctx SpecContext, text func(SpecContext) string) {
					change := to(keys[1], resource.ID{}, "DAC0")
					change.FromDevice = text(ctx)
					MustSucceed(apply(ctx, false, change))
					Expect(at(ctx, two, keys[1])[0].Address).To(Equal("DAC0"))
				},
				Entry("by its key", func(SpecContext) string { return second.Key }),
				Entry("by its name", func(ctx SpecContext) string {
					return nameOf(ctx, second)
				}),
			)

			It("Should refuse a port that the channel is not at", func(
				ctx SpecContext,
			) {
				change := to(keys[1], dev, "DAC1")
				change.From, change.FromDevice = "DAC1", nameOf(ctx, dev)
				Expect(apply(ctx, false, change)).Error().To(refusal(
					"changes.0.from",
					nameOf(ctx, channel.ResourceID(keys[1]))+
						" is not at "+nameOf(ctx, dev)+" DAC1",
				))
			})
		})

		It("Should return the error of each change that fails", func(ctx SpecContext) {
			readOn(ctx, dev, input("a", "AIN0", keys[0]))
			Expect(apply(
				ctx, false, to(keys[1], dev, "AIN1"), to(keys[2], dev, "AIN2"),
			)).Error().To(SatisfyAll(
				refusal(
					"changes.0.channel",
					"no task reads or writes "+nameOf(
						ctx,
						channel.ResourceID(keys[1]),
					)+" on a device",
				),
				refusal("changes.1.channel", nameOf(ctx, channel.ResourceID(keys[2]))),
			))
			Expect(apply(ctx, false, to(keys[0], dev, "DAC0"))).Error().
				To(refusal("changes.0.to", `"DAC0" is not one of the AIN ports`))
		})

		Describe("Another device", func() {
			var (
				other     resource.ID
				otherName string
			)
			BeforeEach(func(ctx SpecContext) { other, otherName = createLabJack(ctx) })
			there := func(address string) []move.Spot {
				return []move.Spot{{Device: other, Address: address}}
			}

			It("Should change the device of a task whose channels all move", func(
				ctx SpecContext,
			) {
				key := readOn(ctx, dev,
					input("a", "AIN0", keys[0]), input("b", "AIN1", keys[1]),
				)
				res := MustSucceed(apply(
					ctx, false, to(keys[0], other, "AIN0"), to(keys[1], other, "AIN4"),
				))
				Expect(res.Moved).To(HaveLen(2))
				Expect(res.Created).To(BeEmpty())
				Expect(res.Emptied).To(BeEmpty())
				Expect(at(ctx, key, keys[0])).To(Equal(there("AIN0")))
				Expect(at(ctx, key, keys[1])).To(Equal(there("AIN4")))
			})

			It("Should give the channels that move a task with the same settings", func(
				ctx SpecContext,
			) {
				key := create(ctx, "labjack_read", fields{
					"device": dev.Key, "sample_rate": 77, "stream_rate": 11,
					"channels": []fields{
						input("a", "AIN0", keys[0], fields{"name": "ox"}),
						input("b", "AIN1", keys[1]),
						input("c", "AIN2", keys[2]),
					},
				})
				res := MustSucceed(apply(
					ctx, false, to(keys[0], other, "AIN5"), to(keys[2], other, "AIN2"),
				))
				Expect(res.Created).To(HaveLen(1))
				Expect(res.Emptied).To(BeEmpty())
				made := retrieve(ctx, res.Created[0])
				Expect(made.Name).To(Equal(otherName))
				Expect(made.Type).To(Equal("labjack_read"))
				Expect(made.Rack).To(HaveValue(Equal(racks.EmbeddedKey)))
				Expect(made.Config).To(SatisfyAll(
					HaveKeyWithValue("device", other.Key),
					HaveKeyWithValue("sample_rate", BeNumerically("==", 77)),
					HaveKeyWithValue("channels", HaveExactElements(
						SatisfyAll(
							HaveKeyWithValue("name", "ox"),
							HaveKeyWithValue("port", "AIN5"),
						),
						HaveKeyWithValue("port", "AIN2"),
					)),
				))
				for _, m := range res.Moved {
					Expect(m.From.Task).To(Equal(key))
					Expect(m.To.Task).To(Equal(made.Key))
					Expect(m.To.TaskName).To(Equal(otherName))
				}
				Expect(at(ctx, key, keys[0])).To(BeEmpty())
				Expect(at(ctx, key, keys[1])).To(Equal([]move.Spot{spot("AIN1")}))
			})

			It("Should join the one task that uses the device", func(ctx SpecContext) {
				from := readOn(ctx, dev, input("a", "AIN0", keys[0]))
				into := readOn(ctx, other, input("a", "AIN1", keys[1]))
				writeOn(ctx, other, output("a", "DAC1", keys[2], 0))
				res := MustSucceed(apply(ctx, false, to(keys[0], other, "AIN0")))
				Expect(res.Created).To(BeEmpty())
				Expect(res.Emptied).To(Equal([]task.Key{from}))
				Expect(at(ctx, into, keys[0])).To(Equal(there("AIN0")))
				Expect(at(ctx, into, keys[1])).To(Equal(there("AIN1")))
				entries := retrieve(ctx, into).Config["channels"]
				Expect(entries).To(HaveLen(2))
				Expect(entries).To(HaveExactElements(
					HaveKeyWithValue(
						"key",
						"a",
					),
					HaveKeyWithValue("key", Not(Equal("a"))),
				))
			})

			It("Should swap channels between two tasks", func(ctx SpecContext) {
				from := readOn(ctx, dev, input("a", "AIN0", keys[0]))
				into := readOn(ctx, other, input("b", "AIN1", keys[1]))
				change := to(keys[0], other, "AIN1")
				Expect(apply(ctx, false, change)).Error().To(refusal(
					"changes.0.to",
					"AIN1 is taken by "+nameOf(ctx, channel.ResourceID(keys[1])),
				))
				res := MustSucceed(apply(ctx, true, change))
				Expect(res.Created).To(BeEmpty())
				Expect(res.Emptied).To(BeEmpty())
				Expect(at(ctx, into, keys[0])).To(Equal(there("AIN1")))
				Expect(at(ctx, from, keys[1])).To(Equal([]move.Spot{spot("AIN0")}))
			})

			Describe("Deploy", func() {
				var from, into task.Key
				BeforeEach(func(ctx SpecContext) {
					from = readOn(ctx, dev,
						input("a", "AIN0", keys[0]), input("b", "AIN2", keys[2]),
					)
					into = readOn(ctx, other, input("b", "AIN1", keys[1]))
				})

				run := func(ctx SpecContext, keys ...task.Key) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						w := statuses.NewWriter(tx)
						for _, key := range keys {
							if err := w.Set(ctx, &task.Status{
								Owner:   new(task.ResourceID(key)),
								Variant: status.VariantSuccess,
								Message: "Running",
								Time:    telem.Now(),
								Details: task.StatusDetails{Running: true},
							}); err != nil {
								return err
							}
						}
						return nil
					})).To(Succeed())
				}

				It("Should deploy no task when none runs", func(ctx SpecContext) {
					res := MustSucceed(apply(ctx, false, to(keys[0], other, "AIN0")))
					Expect(res.Stop).To(BeEmpty())
					Expect(res.Deploy).To(BeEmpty())
				})

				It("Should deploy the task that a channel leaves first", func(
					ctx SpecContext,
				) {
					run(ctx, into, from)
					res := MustSucceed(apply(ctx, false, to(keys[0], other, "AIN0")))
					Expect(res.Stop).To(BeEmpty())
					Expect(res.Deploy).To(Equal([]task.Key{from, into}))
				})

				It(
					"Should deploy the task that takes a channel from a running one",
					func(
						ctx SpecContext,
					) {
						run(ctx, from)
						res := MustSucceed(
							apply(ctx, false, to(keys[0], other, "AIN0")),
						)
						Expect(res.Deploy).To(Equal([]task.Key{from, into}))
					},
				)

				It("Should leave a stopped task that gives a channel stopped", func(
					ctx SpecContext,
				) {
					run(ctx, into)
					res := MustSucceed(apply(ctx, false, to(keys[0], other, "AIN0")))
					Expect(res.Deploy).To(Equal([]task.Key{into}))
				})

				It("Should stop a running task with no channels left", func(
					ctx SpecContext,
				) {
					run(ctx, from)
					res := MustSucceed(apply(ctx, false,
						to(keys[0], other, "AIN0"), to(keys[2], other, "AIN2"),
					))
					Expect(res.Stop).To(Equal([]task.Key{from}))
					Expect(res.Deploy).To(Equal([]task.Key{into}))
				})

				It("Should stop one of two tasks that swap channels", func(
					ctx SpecContext,
				) {
					run(ctx, from, into)
					res := MustSucceed(apply(ctx, true, to(keys[0], other, "AIN1")))
					Expect(res.Deploy).To(Equal([]task.Key{from, into}))
					Expect(res.Stop).To(Equal([]task.Key{into}))
				})

				It("Should stop one of two tasks that swap ports", func(
					ctx SpecContext,
				) {
					a := writeOn(ctx, dev, output("a", "DAC0", keys[3], 0))
					b := writeOn(ctx, dev, output("a", "DAC1", keys[4], 0))
					run(ctx, a, b)
					res := MustSucceed(apply(ctx, false,
						to(keys[3], dev, "DAC1"), to(keys[4], dev, "DAC0"),
					))
					Expect(res.Moved).To(HaveEach(Satisfy(func(m move.Moved) bool {
						return m.From.Task == m.To.Task
					})))
					Expect(res.Deploy).To(Equal([]task.Key{a, b}))
					Expect(res.Stop).To(Equal([]task.Key{b}))
				})

				It("Should stop no task for a port that a stopped task gives up", func(
					ctx SpecContext,
				) {
					run(ctx, into)
					res := MustSucceed(apply(ctx, true, to(keys[1], dev, "AIN0")))
					Expect(res.Deploy).To(Equal([]task.Key{into, from}))
					Expect(res.Stop).To(BeEmpty())
				})

				It("Should deploy a task whose channel changes its port", func(
					ctx SpecContext,
				) {
					run(ctx, from)
					res := MustSucceed(apply(ctx, false, to(keys[0], dev, "AIN5")))
					Expect(res.Deploy).To(Equal([]task.Key{from}))
				})
			})

			It("Should ask which of several tasks it joins", func(ctx SpecContext) {
				readOn(ctx, dev, input("a", "AIN0", keys[0]))
				one := readOn(ctx, other, input("b", "AIN1", keys[1]))
				two := readOn(ctx, other, input("c", "AIN2", keys[2]))
				change := to(keys[0], other, "AIN0")
				Expect(apply(ctx, false, change)).Error().To(SatisfyAll(
					refusal("changes.0.task", "several tasks use the device"),
					MatchError(ContainSubstring(retrieve(ctx, one).Name)),
					MatchError(ContainSubstring(retrieve(ctx, two).Name)),
				))
				change.Task = &two
				MustSucceed(apply(ctx, false, change))
				Expect(at(ctx, two, keys[0])).To(Equal(there("AIN0")))
			})

			It("Should refuse a task that cannot take the channel", func(
				ctx SpecContext,
			) {
				readOn(ctx, dev, input("a", "AIN0", keys[0]))
				change := to(keys[0], other, "AIN0")
				change.Task = new(writeOn(ctx, other, output("b", "DAC0", keys[1], 0)))
				Expect(apply(ctx, false, change)).Error().
					To(refusal("changes.0.task", "a task of another kind"))
				third, _ := createLabJack(ctx)
				change.Task = new(readOn(ctx, third, input("c", "AIN2", keys[2])))
				Expect(apply(ctx, false, change)).Error().
					To(refusal("changes.0.task", "cannot use the device"))
			})

			Describe("By its key or its name", func() {
				named := func(ch channel.Key, name string) move.Change {
					return move.Change{Channel: ch, To: "2", Device: name}
				}
				BeforeEach(func(ctx SpecContext) {
					readOn(ctx, dev, input("a", "AIN0", keys[0]))
				})

				It("Should find the device, and take a port number alone", func(
					ctx SpecContext,
				) {
					res := MustSucceed(apply(ctx, false, named(keys[0], otherName)))
					Expect(res.Moved[0].To.Spot).To(Equal(there("AIN2")[0]))
				})

				It("Should find the device by its key", func(ctx SpecContext) {
					res := MustSucceed(apply(ctx, false, named(keys[0], other.Key)))
					Expect(res.Moved[0].To.Spot).To(Equal(there("AIN2")[0]))
				})

				It("Should refuse a key that no device has", func(ctx SpecContext) {
					key := uuid.New().String()
					Expect(apply(ctx, false, named(keys[0], key))).Error().
						To(refusal("changes.0.device", "is named "+key))
				})

				It("Should refuse a name that no device has", func(ctx SpecContext) {
					Expect(apply(ctx, false, named(keys[0], "nowhere"))).Error().
						To(refusal(
							"changes.0.device",
							"no device of the kind that the channel uses is named nowhere",
						))
				})

				It("Should refuse a device that the subject cannot see", func(
					ctx SpecContext,
				) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						_, err := svc.NewWriter(tx, func(id resource.ID) bool {
							return id != other
						}).Apply(ctx, []move.Change{named(keys[0], otherName)}, false)
						return err
					})).To(refusal("changes.0.device", "no device of the kind"))
				})
			})

			It("Should refuse a device of another kind", func(ctx SpecContext) {
				readOn(ctx, dev, input("a", "AIN0", keys[0]))
				Expect(apply(
					ctx, false, to(keys[0], createModules(ctx, 1)[0], "ai0"),
				)).Error().To(refusal("changes.0.device", "no device of the kind"))
			})

			It("Should make one task for the channels of two", func(ctx SpecContext) {
				for i := range 2 {
					readOn(ctx, dev,
						input("a", "AIN0", keys[i]), input("b", "AIN1", keys[i+2]),
					)
				}
				res := MustSucceed(apply(
					ctx, false, to(keys[0], other, "AIN0"), to(keys[1], other, "AIN1"),
				))
				Expect(res.Created).To(HaveLen(1))
				Expect(at(ctx, res.Created[0], keys[0])).To(Equal(there("AIN0")))
				Expect(at(ctx, res.Created[0], keys[1])).To(Equal(there("AIN1")))
			})
		})

		Describe("A cold junction", func() {
			thermocouple := func(key, port, cjc string, ch channel.Key) fields {
				return fields{
					"key": key, "type": "thermocouple", "port": port, "channel": ch,
					"cjc_source": cjc, "thermocouple_type": "K",
				}
			}

			It("Should name the thermocouple whose cold junction left its port", func(
				ctx SpecContext,
			) {
				readOn(ctx, dev,
					input("a", "AIN0", keys[0]),
					thermocouple("b", "AIN1", "AIN0", keys[1]),
					thermocouple("c", "AIN2", "TEMPERATURE_DEVICE_K", keys[2]),
				)
				Expect(MustSucceed(apply(
					ctx, false, to(keys[0], dev, "AIN5"),
				)).Needs).To(Equal([]move.Need{{Channel: keys[1], Address: "AIN0"}}))
			})

			It("Should name a thermocouple that leaves its cold junction", func(
				ctx SpecContext,
			) {
				readOn(ctx, dev,
					input("a", "AIN0", keys[0]),
					thermocouple("b", "AIN1", "AIN0", keys[1]),
				)
				other, _ := createLabJack(ctx)
				Expect(MustSucceed(apply(
					ctx, false, to(keys[1], other, "AIN1"),
				)).Needs).To(Equal([]move.Need{{Channel: keys[1], Address: "AIN0"}}))
			})

			It("Should name none when the thermocouple stays on its device", func(
				ctx SpecContext,
			) {
				readOn(ctx, dev, thermocouple("b", "AIN1", "AIN0", keys[1]))
				Expect(MustSucceed(apply(
					ctx, false, to(keys[1], dev, "AIN3"),
				)).Needs).To(BeEmpty())
			})
		})

		Describe("The modules of a chassis", func() {
			module := func(key string, dev resource.ID, port int, ch channel.Key) fields {
				return fields{
					"key": key, "type": "ai_voltage", "device": dev.Key, "port": port,
					"channel": ch,
				}
			}
			read := func(ctx SpecContext, entries ...fields) task.Key {
				GinkgoHelper()
				return create(ctx, "ni_analog_read", fields{"channels": entries})
			}

			It("Should keep a channel in its task on another module", func(
				ctx SpecContext,
			) {
				mods := createModules(ctx, 2)
				key := read(ctx,
					module("a", mods[0], 0, keys[0]), module("b", mods[0], 1, keys[1]),
				)
				read(ctx, module("a", mods[1], 7, keys[2]))
				Expect(MustSucceed(apply(
					ctx, false, to(keys[0], mods[1], "ai3"),
				)).Created).To(BeEmpty())
				Expect(at(ctx, key, keys[0])).To(Equal([]move.Spot{
					{Device: mods[1], Address: "ai3"},
				}))
			})

			It("Should join the task of another chassis", func(ctx SpecContext) {
				near, far := createModules(ctx, 1), createModules(ctx, 2)
				read(ctx,
					module("a", near[0], 0, keys[0]), module("b", near[0], 1, keys[1]),
				)
				into := read(ctx, module("c", far[0], 0, keys[2]))
				MustSucceed(apply(ctx, false, to(keys[0], far[1], "ai3")))
				Expect(at(ctx, into, keys[0])).To(Equal([]move.Spot{
					{Device: far[1], Address: "ai3"},
				}))
			})

			It("Should keep the task when all its channels go to one chassis", func(
				ctx SpecContext,
			) {
				near, far := createModules(ctx, 1), createModules(ctx, 2)
				key := read(ctx,
					module("a", near[0], 0, keys[0]), module("b", near[0], 1, keys[1]),
				)
				Expect(MustSucceed(apply(
					ctx, false, to(keys[0], far[0], "ai0"), to(keys[1], far[1], "ai0"),
				)).Created).To(BeEmpty())
				Expect(at(ctx, key, keys[1])).To(Equal([]move.Spot{
					{Device: far[1], Address: "ai0"},
				}))
			})

			It("Should make one task for the channels that leave the chassis", func(
				ctx SpecContext,
			) {
				near, far := createModules(ctx, 1), createModules(ctx, 2)
				read(ctx,
					module("a", near[0], 0, keys[0]),
					module("b", near[0], 1, keys[1]),
					module("c", near[0], 2, keys[2]),
				)
				Expect(MustSucceed(apply(
					ctx, false, to(keys[0], far[0], "ai0"), to(keys[1], far[1], "ai0"),
				)).Created).To(HaveLen(1))
			})
		})

		It("Should move all 94 analog inputs of a T7 together", func(ctx SpecContext) {
			many := createChannels(ctx, 94)
			port := func(i int) string {
				// AIN14 to AIN47 do not exist.
				if i %= len(many); i > 13 {
					i += 34
				}
				return fmt.Sprintf("AIN%d", i)
			}
			entries := make([]fields, len(many))
			changes := make([]move.Change, len(many))
			for i, ch := range many {
				entries[i] = input(strconv.Itoa(i), port(i), ch)
				changes[i] = to(ch, dev, port(i+1))
			}
			readOn(ctx, dev, entries...)
			Expect(MustSucceed(apply(ctx, false, changes...)).Moved).
				To(HaveLen(len(many)))
		})

		It("Should leave no trace when the transaction rolls back", func(
			ctx SpecContext,
		) {
			key := readOn(ctx, dev, input("a", "AIN0", keys[0]))
			before := retrieve(ctx, key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				res := MustSucceed(svc.NewWriter(tx, nil).Apply(
					ctx, []move.Change{to(keys[0], dev, "AIN7")}, false,
				))
				Expect(res.Moved[0].To.Address).To(Equal("AIN7"))
				return errUndo
			})).To(MatchError(errUndo))
			Expect(retrieve(ctx, key)).To(Equal(before))
		})
	})
})

var _ = Describe("ServiceConfig", func() {
	It("Should require each dependency", func() {
		Expect(move.NewService()).Error().To(SatisfyAll(
			MatchError(ContainSubstring("db")),
			MatchError(ContainSubstring("task")),
			MatchError(ContainSubstring("configs")),
			MatchError(ContainSubstring("names")),
			MatchError(ContainSubstring("named")),
			MatchError(ContainSubstring("status")),
		))
	})
	It("Should keep each value that a later config does not set", func() {
		later := move.ServiceConfig{
			DB:      db,
			Task:    tasks,
			Configs: configs,
			Names:   resources.Names,
			Named:   resources.Named,
			Status:  statuses,
		}
		Expect(move.ServiceConfig{}.Override(later).Validate()).To(Succeed())
		Expect(later.Override(move.ServiceConfig{}).Validate()).To(Succeed())
	})
})

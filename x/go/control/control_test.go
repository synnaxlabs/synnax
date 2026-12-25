// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package control_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/control"
)

var _ = Describe("State", func() {
	Describe("Subject", func() {
		Describe("String", func() {
			It("Should return both the key and name when present", func() {
				s := control.Subject{Key: "cat", Name: "Hat"}
				Expect(s.String()).To(Equal("[Hat]<cat>"))
			})
			It("Should return just the key when the name is absent", func() {
				s := control.Subject{Key: "cat"}
				Expect(s.String()).To(Equal("<cat>"))
			})
		})
		Describe("Validate", func() {
			It("Should return no error when key and name are set", func() {
				s := control.Subject{Key: "mykey", Name: "myname"}
				Expect(s.Validate()).To(Succeed())
			})
			It("Should return an error when key is empty", func() {
				s := control.Subject{Name: "myname"}
				Expect(s.Validate()).To(MatchError(ContainSubstring("key: required")))
			})
			It("Should return an error when name is empty", func() {
				s := control.Subject{Key: "mykey"}
				Expect(s.Validate()).To(MatchError(ContainSubstring("name: required")))
			})
		})
		Describe("Override", func() {
			It("Should override zero-valued fields from other", func() {
				s := control.Subject{Key: "mykey"}
				source := &control.Reference{Type: "schematic", Key: "1"}
				owner := &control.Reference{Type: "user", Key: "2"}
				other := control.Subject{
					Name:   "myname",
					Group:  42,
					Source: source,
					Owner:  owner,
				}
				Expect(s.Override(other)).To(Equal(control.Subject{
					Key:    "mykey",
					Name:   "myname",
					Group:  42,
					Source: source,
					Owner:  owner,
				}))
			})
			It("Should override with non-zero values from other", func() {
				s := control.Subject{Key: "original", Name: "original", Group: 1}
				other := control.Subject{Key: "other", Name: "other", Group: 2}
				result := s.Override(other)
				Expect(result.Key).To(Equal("other"))
				Expect(result.Name).To(Equal("other"))
				Expect(result.Group).To(Equal(uint32(2)))
			})
			It("Should return the base subject when other is zero-valued", func() {
				s := control.Subject{
					Key:    "mykey",
					Name:   "myname",
					Group:  5,
					Source: &control.Reference{Type: "task", Key: "1"},
					Owner:  &control.Reference{Type: "rack", Key: "2"},
				}
				result := s.Override(control.Subject{})
				Expect(result).To(Equal(s))
			})
		})
	})

	Describe("State", func() {
		Describe("String", func() {
			It("Should return a nicely formatted state string", func() {
				s := control.Subject{Key: "cat", Name: "Hat"}
				state := control.State[int]{
					Subject:   s,
					Resource:  1,
					Authority: control.AuthorityAbsolute,
				}
				Expect(state.String()).To(Equal("[Hat]<cat> with authority 255 over 1"))
			})
		})
	})

	Describe("Transfer", func() {
		var state1 control.State[string]
		var state2 control.State[string]
		BeforeEach(func() {
			state1 = control.State[string]{
				Subject:   control.Subject{Key: "cat", Name: "Hat"},
				Resource:  "cookie",
				Authority: 12,
			}
			state2 = control.State[string]{
				Subject:   control.Subject{Key: "shredr", Name: "Dog"},
				Resource:  "cookie",
				Authority: 13,
			}
		})
		Describe("IsAcquire", func() {
			It("Should return false when from is not nil", func() {
				Expect(
					control.Transfer[string]{From: &state1, To: &state2}.IsAcquire(),
				).To(BeFalse())
			})

			It("Should return false when both from and to are nil", func() {
				Expect(
					control.Transfer[string]{From: nil, To: nil}.IsAcquire(),
				).To(BeFalse())
			})

			It("Should return true when from is nil and to is not nil", func() {
				Expect(
					control.Transfer[string]{From: nil, To: &state2}.IsAcquire(),
				).To(BeTrue())
			})
		})

		Describe("IsRelease", func() {
			It("Should return false when to is not nil", func() {
				Expect(
					control.Transfer[string]{From: &state1, To: &state2}.IsRelease(),
				).To(BeFalse())
			})

			It("Should return false when both from and to are nil", func() {
				Expect(
					control.Transfer[string]{From: nil, To: nil}.IsRelease(),
				).To(BeFalse())
			})

			It("Should return true when from is not nil and to is nil", func() {
				Expect(
					control.Transfer[string]{From: &state1, To: nil}.IsRelease(),
				).To(BeTrue())
			})
		})

		Describe("Occurred", func() {
			It("Should return false when both to and from are nil", func() {
				Expect(
					control.Transfer[string]{From: nil, To: nil}.Occurred(),
				).To(BeFalse())
			})

			It(
				"Should return false when both the from and to states are the same",
				func() {
					Expect(
						control.Transfer[string]{From: &state1, To: &state1}.Occurred(),
					).To(BeFalse())
				},
			)
			DescribeTable(
				"Should compare the subjects by key and the authorities",
				func(change func(s *control.State[string]), occurred bool) {
					state := func() *control.State[string] {
						return &control.State[string]{
							Subject: control.Subject{
								Key:    "cat",
								Name:   "Hat",
								Source: &control.Reference{Type: "task", Key: "1"},
							},
							Resource:  "cookie",
							Authority: 12,
						}
					}
					to := state()
					change(to)
					Expect(
						control.Transfer[string]{From: state(), To: to}.Occurred(),
					).To(Equal(occurred))
				},
				Entry(
					"with nothing changed",
					func(*control.State[string]) {},
					false,
				),
				Entry(
					"with another subject",
					func(s *control.State[string]) { s.Subject.Key = "dog" },
					true,
				),
				Entry(
					"with another authority",
					func(s *control.State[string]) { s.Authority = 13 },
					true,
				),
			)
		})

		Describe("String", func() {
			Context("Release", func() {
				It("Should return a nicely formatted release string", func() {
					releaseT := control.Transfer[string]{
						From: &state1,
						To:   nil,
					}
					Expect(releaseT.String()).To(Equal(
						"[Hat]<cat>(12) released cookie",
					))
				})
			})

			Context("Acquire", func() {
				It("Should return a nicely formatted release string", func() {
					acquireT := control.Transfer[string]{
						From: nil,
						To:   &state2,
					}
					Expect(acquireT.String()).To(Equal(
						"[Dog]<shredr>(13) acquired cookie",
					))
				})
			})

			Context("Transfer", func() {
				It("Should return a nicely formatted release string", func() {
					transferT := control.Transfer[string]{
						From: &state1,
						To:   &state2,
					}
					Expect(transferT.String()).To(Equal(
						"transfer over cookie from [Hat]<cat>(12) to [Dog]<shredr>(13)",
					))
				})
			})

			Context("No Transfer", func() {
				It("Should return a nicely formatted string", func() {
					Expect(
						control.Transfer[string]{}.String(),
					).To(Equal("no transfer occurred"))
				})
			})
		})
	})
})

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rbac_test

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// createUser creates a user to act as the subject of access requests. The user holds a
// role with no policies, so it can do nothing.
func createUser(ctx context.Context, tx gorp.Tx) resource.ID {
	GinkgoHelper()
	r := role.Role{Name: "no-access-" + uuid.New().String()}
	Expect(rbacSvc.Role.NewWriter(tx, false).Create(ctx, &r)).To(Succeed())
	u := MustSucceed(userSvc.NewWriter(tx).Create(ctx, user.User{
		Name: "subject-" + uuid.New().String(),
		Role: r.Key,
	}))
	return u.ResourceID()
}

func userKey(subject resource.ID) user.Key {
	GinkgoHelper()
	return MustSucceed(user.KeyFromResourceID(subject))
}

func setRole(ctx context.Context, tx gorp.Tx, subject resource.ID, r role.Key) {
	GinkgoHelper()
	Expect(userSvc.NewWriter(tx).SetRole(ctx, r, userKey(subject))).To(Succeed())
}

var _ = Describe("ServiceConfig", func() {
	// fullCfg returns a ServiceConfig with every required field populated. Override and
	// Validate specs branch off this to exercise individual fields.
	var cfg rbac.ServiceConfig
	BeforeEach(func() {
		cfg = rbac.ServiceConfig{
			DB:      db,
			Roles:   roles,
			User:    userSvc,
			Rack:    rackSvc,
			Shipped: []resource.ID{shipped},
		}
	})
	Describe("Override", func() {
		It(
			"Should take each field from the override when the base is zero",
			func() {
				result := rbac.ServiceConfig{}.Override(cfg)
				Expect(result.DB).To(Equal(db))
				Expect(result.Roles).To(Equal(roles))
				Expect(result.User).To(Equal(userSvc))
				Expect(result.Rack).To(Equal(rackSvc))
				Expect(result.Shipped).To(Equal([]resource.ID{shipped}))
			},
		)
		It(
			"Should keep each field from the base when the override is zero",
			func() {
				result := cfg.Override(rbac.ServiceConfig{})
				Expect(result.DB).To(Equal(db))
				Expect(result.Roles).To(Equal(roles))
				Expect(result.User).To(Equal(userSvc))
				Expect(result.Rack).To(Equal(rackSvc))
				Expect(result.Shipped).To(Equal([]resource.ID{shipped}))
			},
		)
	})
	Describe("Validate", func() {
		It("Should succeed when every required field is set", func() {
			Expect(cfg.Validate()).To(Succeed())
		})
		DescribeTable(
			"Should return an error when a required field is missing",
			func(mutate func(*rbac.ServiceConfig), errorMsg string) {
				mutate(&cfg)
				Expect(cfg.Validate()).To(MatchError(ContainSubstring(errorMsg)))
			},
			Entry(
				"db",
				func(c *rbac.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"roles",
				func(c *rbac.ServiceConfig) { c.Roles = nil },
				"roles: must be non-nil",
			),
			Entry(
				"user",
				func(c *rbac.ServiceConfig) { c.User = nil },
				"user: must be non-nil",
			),
			Entry(
				"rack",
				func(c *rbac.ServiceConfig) { c.Rack = nil },
				"rack: must be non-nil",
			),
		)
	})
})

var _ = Describe("Service", func() {
	var tx gorp.Tx

	Describe("OpenRoles", func() {
		It("Should open roles with a valid configuration", func(ctx SpecContext) {
			r := MustSucceed(rbac.OpenRoles(ctx, newRolesConfig()))
			Expect(r.Policy).ToNot(BeNil())
			Expect(r.Role).ToNot(BeNil())
			Expect(r.Close()).To(Succeed())
		})
		DescribeTable(
			"Should return an error when a required field is missing",
			func(ctx SpecContext, mutate func(*rbac.RolesConfig), errorMsg string) {
				cfg := newRolesConfig()
				mutate(&cfg)
				Expect(rbac.OpenRoles(ctx, cfg)).Error().
					To(MatchError(ContainSubstring(errorMsg)))
			},
			Entry(
				"db",
				func(c *rbac.RolesConfig) { c.DB = nil },
				"db: must be non-nil",
			),
		)
	})

	Describe("NewService", func() {
		It("Should propagate ServiceConfig.Validate errors", func(ctx SpecContext) {
			Expect(rbac.NewService(ctx, rbac.ServiceConfig{})).
				Error().To(MatchError(ContainSubstring("db: must be non-nil")))
		})
	})

	Describe("Enforcer", func() {
		var (
			policyWriter policy.Writer
			roleWriter   role.Writer
			subject      resource.ID
			obj1         resource.ID
			obj2         resource.ID
		)
		BeforeEach(func(ctx SpecContext) {
			tx = DeferClose(db.OpenTx())
			policyWriter = rbacSvc.Policy.NewWriter(tx, true)
			roleWriter = rbacSvc.Role.NewWriter(tx, true)
			subject = createUser(ctx, tx)
			obj1 = resource.ID{Type: "channel", Key: "channel-1"}
			obj2 = resource.ID{Type: "channel", Key: "channel-2"}
		})

		Describe("Enforce with role-based policies", func() {
			It("Should allow access when policy allows action", func(ctx SpecContext) {
				r := &role.Role{Name: "test-role", Description: "Test role"}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())

				p := &policy.Policy{
					Role:    r.Key,
					Name:    "allow-read",
					Objects: []resource.ID{obj1},
					Actions: []access.Action{access.ActionRetrieve},
				}
				Expect(policyWriter.Create(ctx, p)).To(Succeed())
				setRole(ctx, tx, subject, r.Key)

				req := access.Request{
					Subject: rbactestutil.Subject(subject),
					Objects: []resource.ID{obj1},
					Action:  access.ActionRetrieve,
				}
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).To(Succeed())
			})

			It("Should deny access when no policy exists", func(ctx SpecContext) {
				req := access.Request{
					Subject: rbactestutil.Subject(subject),
					Objects: []resource.ID{obj1},
					Action:  access.ActionRetrieve,
				}
				Expect(
					rbacSvc.NewEnforcer(tx).Enforce(ctx, req),
				).To(MatchError(access.ErrDenied))
			})

			It("Should deny a subject that does not exist", func(ctx SpecContext) {
				req := access.Request{
					Subject: rbactestutil.Subject(
						resource.ID{Type: "user", Key: uuid.New().String()},
					),
					Objects: []resource.ID{obj1},
					Action:  access.ActionRetrieve,
				}
				Expect(
					rbacSvc.NewEnforcer(tx).Enforce(ctx, req),
				).To(MatchError(access.ErrDenied))
			})

			It("Should name the subject, action, and denied object", func(
				ctx SpecContext,
			) {
				req := access.Request{
					Subject: rbactestutil.Subject(subject),
					Objects: []resource.ID{obj1},
					Action:  access.ActionRetrieve,
				}
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).To(MatchError(
					ContainSubstring(
						"%s cannot retrieve %s",
						subject.String(),
						obj1.String(),
					),
				))
			})

			It("Should name the object that stopped a multi-object request", func(
				ctx SpecContext,
			) {
				r := &role.Role{Name: "test-role", Description: "Test role"}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())
				p := &policy.Policy{
					Role:    r.Key,
					Name:    "allow-read-obj1",
					Objects: []resource.ID{obj1},
					Actions: []access.Action{access.ActionRetrieve},
				}
				Expect(policyWriter.Create(ctx, p)).To(Succeed())
				setRole(ctx, tx, subject, r.Key)

				req := access.Request{
					Subject: rbactestutil.Subject(subject),
					Objects: []resource.ID{obj1, obj2},
					Action:  access.ActionRetrieve,
				}
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(obj2.String())),
					Not(MatchError(ContainSubstring(obj1.String()))),
				))
			})

			It("Should give the rights of a subject", func(ctx SpecContext) {
				r := &role.Role{Name: "test-role", Description: "Test role"}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())
				Expect(policyWriter.Create(ctx, &policy.Policy{
					Role:    r.Key,
					Name:    "read-one-create-one",
					Objects: []resource.ID{obj1},
					Actions: []access.Action{
						access.ActionRetrieve,
						access.ActionCreate,
					},
				})).To(Succeed())
				setRole(ctx, tx, subject, r.Key)
				rights := MustSucceed(
					rbacSvc.NewEnforcer(tx).Rights(ctx, rbactestutil.Subject(subject)),
				)
				Expect(rights.Subject()).To(Equal(rbactestutil.Subject(subject)))
				Expect(rights.Allows(access.ActionRetrieve, obj1)).To(BeTrue())
				Expect(rights.Allows(access.ActionRetrieve, obj2)).To(BeFalse())
				Expect(rights.Allows(access.ActionUpdate, obj1)).To(BeFalse())
				Expect(rights.Allowed(access.ActionRetrieve)(obj1)).To(BeTrue())
				Expect(rights.Allowed(access.ActionRetrieve)(obj2)).To(BeFalse())
				// A policy on one channel gives no right to create any other.
				Expect(rights.Allows(
					access.ActionCreate,
					resource.ID{Type: "channel", Key: "0"},
				)).To(BeFalse())
			})

			It("Should give a subject that does not exist no rights", func(
				ctx SpecContext,
			) {
				rights := MustSucceed(rbacSvc.NewEnforcer(tx).Rights(
					ctx,
					rbactestutil.Subject(resource.ID{Type: "user", Key: uuid.New().String()}),
				),
				)
				Expect(rights.Policies()).To(BeEmpty())
				Expect(rights.Allows(access.ActionRetrieve, obj1)).To(BeFalse())
				Expect(rights.Allows(access.ActionRetrieve, shipped)).To(BeFalse())
			})

			Describe("Many objects", func() {
				var objects []resource.ID
				BeforeEach(func(ctx SpecContext) {
					r := &role.Role{Name: "many"}
					Expect(roleWriter.Create(ctx, r)).To(Succeed())
					objects = make([]resource.ID, 32)
					for i := range objects {
						objects[i] = resource.ID{
							Type: "channel",
							Key:  fmt.Sprintf("many-%d", i),
						}
					}
					Expect(policyWriter.Create(ctx, &policy.Policy{
						Role:    r.Key,
						Name:    "many",
						Objects: objects,
						Actions: []access.Action{access.ActionRetrieve},
					})).To(Succeed())
					setRole(ctx, tx, subject, r.Key)
				})
				It("Should allow a request for objects that a policy names", func(
					ctx SpecContext,
				) {
					Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
						Subject: rbactestutil.Subject(subject),
						Objects: objects,
						Action:  access.ActionRetrieve,
					})).To(Succeed())
				})
				It("Should name the first object that no policy names", func(
					ctx SpecContext,
				) {
					missing := resource.ID{Type: "channel", Key: "missing"}
					Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
						Subject: rbactestutil.Subject(subject),
						Objects: append(slices.Clone(objects), missing, obj2),
						Action:  access.ActionRetrieve,
					})).To(SatisfyAll(
						MatchError(access.ErrDenied),
						MatchError(ContainSubstring(missing.String())),
						Not(MatchError(ContainSubstring(obj2.String()))),
					))
				})
				It("Should deny an action that the policy leaves out", func(
					ctx SpecContext,
				) {
					Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
						Subject: rbactestutil.Subject(subject),
						Objects: objects,
						Action:  access.ActionUpdate,
					})).To(MatchError(access.ErrDenied))
				})
			})

			It("Should allow access with ActionAll wildcard", func(ctx SpecContext) {
				r := &role.Role{Name: "test-role", Description: "Test role"}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())

				p := &policy.Policy{
					Role:    r.Key,
					Name:    "allow-all-actions",
					Objects: []resource.ID{obj1},
					Actions: access.AllActions,
				}
				Expect(policyWriter.Create(ctx, p)).To(Succeed())
				setRole(ctx, tx, subject, r.Key)

				for _, action := range []access.Action{
					access.ActionCreate,
					access.ActionRetrieve,
					access.ActionUpdate,
					access.ActionDelete,
				} {
					req := access.Request{
						Subject: rbactestutil.Subject(subject),
						Objects: []resource.ID{obj1},
						Action:  action,
					}
					Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).To(Succeed())
				}
			})

			It("Should allow access with type-based matching", func(ctx SpecContext) {
				r := &role.Role{Name: "test-role", Description: "Test role"}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())

				typeWildcard := resource.ID{Type: "channel"}
				p := &policy.Policy{
					Role:    r.Key,
					Name:    "allow-all-channels",
					Objects: []resource.ID{typeWildcard},
					Actions: []access.Action{access.ActionRetrieve},
				}
				Expect(policyWriter.Create(ctx, p)).To(Succeed())
				setRole(ctx, tx, subject, r.Key)

				req := access.Request{
					Subject: rbactestutil.Subject(subject),
					Objects: []resource.ID{obj1, obj2},
					Action:  access.ActionRetrieve,
				}
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).To(Succeed())
			})

			It(
				"Should deny when multiple objects and only one is allowed",
				func(ctx SpecContext) {
					r := &role.Role{Name: "test-role", Description: "Test role"}
					Expect(roleWriter.Create(ctx, r)).To(Succeed())

					p := &policy.Policy{
						Role:    r.Key,
						Name:    "allow-obj1",
						Objects: []resource.ID{obj1},
						Actions: []access.Action{access.ActionRetrieve},
					}
					Expect(policyWriter.Create(ctx, p)).To(Succeed())
					setRole(ctx, tx, subject, r.Key)

					req := access.Request{
						Subject: rbactestutil.Subject(subject),
						Objects: []resource.ID{obj1, obj2},
						Action:  access.ActionRetrieve,
					}
					Expect(
						rbacSvc.NewEnforcer(tx).Enforce(ctx, req),
					).To(MatchError(access.ErrDenied))
				},
			)
		})

		Describe("Allowed", func() {
			grant := func(ctx SpecContext, objects ...resource.ID) {
				GinkgoHelper()
				r := &role.Role{Name: "test-role", Description: "Test role"}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())
				Expect(policyWriter.Create(ctx, &policy.Policy{
					Role:    r.Key,
					Name:    "allow-read",
					Objects: objects,
					Actions: []access.Action{access.ActionRetrieve},
				})).To(Succeed())
				setRole(ctx, tx, subject, r.Key)
			}

			It(
				"Should allow only the objects that a policy names",
				func(ctx SpecContext) {
					grant(ctx, obj1)
					allowed := MustSucceed(rbacSvc.NewEnforcer(tx).Allowed(
						ctx,
						rbactestutil.Subject(subject),
						access.ActionRetrieve,
					))
					Expect(allowed(obj1)).To(BeTrue())
					Expect(allowed(obj2)).To(BeFalse())
				},
			)

			It("Should allow every object of a type that a policy names",
				func(ctx SpecContext) {
					grant(ctx, resource.ID{Type: "channel"})
					allowed := MustSucceed(rbacSvc.NewEnforcer(tx).Allowed(
						ctx,
						rbactestutil.Subject(subject),
						access.ActionRetrieve,
					))
					Expect(allowed(obj1)).To(BeTrue())
					Expect(allowed(resource.ID{Type: "task", Key: "1"})).To(BeFalse())
				},
			)

			It("Should allow nothing for an action that no policy names",
				func(ctx SpecContext) {
					grant(ctx, obj1)
					allowed := MustSucceed(rbacSvc.NewEnforcer(tx).Allowed(
						ctx,
						rbactestutil.Subject(subject),
						access.ActionDelete,
					))
					Expect(allowed(obj1)).To(BeFalse())
				},
			)

			It("Should allow nothing for a subject that does not exist",
				func(ctx SpecContext) {
					allowed := MustSucceed(rbacSvc.NewEnforcer(tx).Allowed(
						ctx,
						rbactestutil.Subject(user.ResourceID(uuid.New())),
						access.ActionRetrieve,
					))
					Expect(allowed(obj1)).To(BeFalse())
				},
			)

			It(
				"Should reject a subject that cannot hold a role",
				func(ctx SpecContext) {
					Expect(rbacSvc.NewEnforcer(tx).Allowed(
						ctx,
						rbactestutil.Subject(obj1),
						access.ActionRetrieve,
					)).Error().To(And(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("cannot hold a role")),
					))
				},
			)
		})

		Describe("Rights", func() {
			// rightsOf gives the subject a role that holds policies, and returns its
			// rights. It sets the role and the name of each policy.
			rightsOf := func(
				ctx context.Context,
				policies ...policy.Policy,
			) rbac.Rights {
				GinkgoHelper()
				r := role.Role{Name: uuid.New().String()}
				Expect(roleWriter.Create(ctx, &r)).To(Succeed())
				for _, p := range policies {
					p.Role, p.Name = r.Key, p.Key.String()
					Expect(policyWriter.Create(ctx, &p)).To(Succeed())
				}
				setRole(ctx, tx, subject, r.Key)
				return MustSucceed(
					rbacSvc.NewEnforcer(tx).Rights(ctx, rbactestutil.Subject(subject)),
				)
			}

			Describe("A narrowed subject", func() {
				channels := resource.ID{Type: resource.TypeChannel}
				channel1 := resource.ID{Type: resource.TypeChannel, Key: "1"}
				ranges := resource.ID{Type: resource.TypeRange}
				users := resource.ID{Type: resource.TypeUser}
				roles := resource.ID{Type: resource.TypeRole}
				policies := resource.ID{Type: resource.TypePolicy}
				// grant is the objects and actions of one policy.
				type grant struct {
					objects []resource.ID
					actions []access.Action
				}
				retrieve := []access.Action{access.ActionRetrieve}
				allow := func(
					actions []access.Action,
					types ...resource.Type,
				) auth.Permission {
					return auth.Permission{Types: types, Actions: actions}
				}
				DescribeTable("Should hold what both its role and its scope allow",
					func(
						ctx SpecContext,
						holds grant,
						permissions []auth.Permission,
						expected ...grant,
					) {
						r := &role.Role{Name: "held"}
						Expect(roleWriter.Create(ctx, r)).To(Succeed())
						Expect(policyWriter.Create(ctx, &policy.Policy{
							Role:    r.Key,
							Name:    "held",
							Objects: holds.objects,
							Actions: holds.actions,
						})).To(Succeed())
						setRole(ctx, tx, subject, r.Key)
						held := MustSucceed(rbacSvc.NewEnforcer(tx).Rights(
							ctx,
							access.SubjectOf(auth.Session{
								Subject: subject,
								Scope: &auth.Scope{
									Name:        "narrowed",
									Permissions: permissions,
								},
							}),
						)).Policies()
						got := make([]grant, len(held))
						for i, p := range held {
							got[i] = grant{objects: p.Objects, actions: p.Actions}
						}
						Expect(got).To(Equal(append([]grant{}, expected...)))
					},
					Entry(
						"a type that both allow",
						grant{[]resource.ID{channels, ranges}, access.AllActions},
						[]auth.Permission{allow(retrieve, resource.TypeChannel)},
						grant{[]resource.ID{channels}, retrieve},
					),
					Entry(
						"one record of a type that the scope allows",
						grant{[]resource.ID{channel1}, access.AllActions},
						[]auth.Permission{allow(retrieve, resource.TypeChannel)},
						grant{[]resource.ID{channel1}, retrieve},
					),
					Entry(
						"nothing of a type that the role alone allows",
						grant{[]resource.ID{ranges}, access.AllActions},
						[]auth.Permission{allow(retrieve, resource.TypeChannel)},
					),
					Entry(
						"nothing of a type that the scope alone allows",
						grant{[]resource.ID{channels}, access.AllActions},
						[]auth.Permission{allow(retrieve, resource.TypeRange)},
					),
					Entry(
						"nothing of an action that one of the two leaves out",
						grant{[]resource.ID{channels}, retrieve},
						[]auth.Permission{allow(
							[]access.Action{access.ActionUpdate},
							resource.TypeChannel,
						)},
					),
					Entry(
						"nothing with no permissions",
						grant{[]resource.ID{channels}, access.AllActions},
						nil,
					),
					Entry(
						"other actions for each of several permissions",
						grant{[]resource.ID{channels, ranges}, access.AllActions},
						[]auth.Permission{
							allow(retrieve, resource.TypeChannel),
							allow(access.AllActions, resource.TypeRange),
						},
						grant{[]resource.ID{channels}, retrieve},
						grant{[]resource.ID{ranges}, access.AllActions},
					),
					Entry(
						"only the retrieve of users, roles, and policies",
						grant{
							[]resource.ID{users, roles, policies, channels},
							access.AllActions,
						},
						[]auth.Permission{allow(
							access.AllActions,
							resource.TypeUser,
							resource.TypeRole,
							resource.TypePolicy,
							resource.TypeChannel,
						)},
						grant{[]resource.ID{channels}, access.AllActions},
						grant{[]resource.ID{users, roles, policies}, retrieve},
					),
					Entry(
						"no user, role, or policy when the scope leaves out retrieve",
						grant{[]resource.ID{users, roles, policies}, access.AllActions},
						[]auth.Permission{allow(
							[]access.Action{access.ActionUpdate},
							resource.TypeUser,
							resource.TypeRole,
							resource.TypePolicy,
						)},
					),
				)
				It("Should retrieve the shipped records, but not its own record", func(
					ctx SpecContext,
				) {
					rights := MustSucceed(rbacSvc.NewEnforcer(tx).Rights(
						ctx,
						access.SubjectOf(auth.Session{
							Subject: subject,
							Scope:   &auth.Scope{Name: "narrowed"},
						}),
					))
					Expect(rights.Allows(access.ActionRetrieve, shipped)).To(BeTrue())
					Expect(rights.Allows(access.ActionUpdate, shipped)).To(BeFalse())
					Expect(rights.Allows(access.ActionRetrieve, subject)).To(BeFalse())
				})
			})

			// pad grants each action on enough schematics that Allowed checks sets
			// instead of scanning the policies.
			pad := policy.Policy{Key: uuid.New(), Actions: access.AllActions}
			for i := range 16 {
				pad.Objects = append(pad.Objects, resource.ID{
					Type: "schematic",
					Key:  fmt.Sprintf("pad-%d", i),
				})
			}
			channel1 := resource.ID{Type: "channel", Key: "1"}
			channel2 := resource.ID{Type: "channel", Key: "2"}
			channels := resource.ID{Type: "channel"}
			retrieveOf := func(objects ...resource.ID) policy.Policy {
				return policy.Policy{
					Key:     uuid.New(),
					Objects: objects,
					Actions: []access.Action{access.ActionRetrieve},
				}
			}
			for _, padded := range []bool{false, true} {
				with := func(policies ...policy.Policy) []policy.Policy {
					if padded {
						return append(policies, pad)
					}
					return policies
				}
				DescribeTable(
					fmt.Sprintf("Should cover an object (padded: %t)", padded),
					func(
						ctx SpecContext,
						policies []policy.Policy,
						action access.Action,
						obj resource.ID,
						covered bool,
					) {
						Expect(
							rightsOf(ctx, with(policies...)...).Allowed(action)(obj),
						).
							To(Equal(covered))
					},
					Entry("by its type", []policy.Policy{retrieveOf(channels)},
						access.ActionRetrieve, channel1, true),
					Entry("as a type that a policy names",
						[]policy.Policy{retrieveOf(channels)},
						access.ActionRetrieve, channels, true),
					Entry("not of another type", []policy.Policy{retrieveOf(channels)},
						access.ActionRetrieve, resource.ID{Type: "task", Key: "1"},
						false),
					Entry("by its key", []policy.Policy{retrieveOf(channel1)},
						access.ActionRetrieve, channel1, true),
					Entry("not by another key of its type",
						[]policy.Policy{retrieveOf(channel1)},
						access.ActionRetrieve, channel2, false),
					Entry("not by the same key of another type",
						[]policy.Policy{retrieveOf(channel1)},
						access.ActionRetrieve, resource.ID{Type: "task", Key: "1"},
						false),
					Entry("not as a type when a policy names one key",
						[]policy.Policy{retrieveOf(channel1)},
						access.ActionRetrieve, channels, false),
					Entry("not for an action the policy leaves out",
						[]policy.Policy{retrieveOf(channel1, channels)},
						access.ActionUpdate, channel1, false),
					Entry("for each action of AllActions", []policy.Policy{{
						Key:     uuid.New(),
						Objects: []resource.ID{channel1},
						Actions: access.AllActions,
					}}, access.ActionDelete, channel1, true),
					Entry("by a later policy that names the action", []policy.Policy{
						{
							Key:     uuid.New(),
							Objects: []resource.ID{channel1},
							Actions: []access.Action{access.ActionUpdate},
						},
						retrieveOf(channel1),
					}, access.ActionRetrieve, channel1, true),
					Entry("by duplicate objects", []policy.Policy{
						retrieveOf(channel1, channel1),
						retrieveOf(channel1),
					}, access.ActionRetrieve, channel1, true),
					Entry("not by no policies", nil,
						access.ActionRetrieve, channel1, false),
					Entry("not by a policy with no objects", []policy.Policy{
						retrieveOf(),
					}, access.ActionRetrieve, channel1, false),
					Entry("not as an empty ID", []policy.Policy{retrieveOf(channels)},
						access.ActionRetrieve, resource.ID{}, false),
					Entry("shipped, by no policy", nil,
						access.ActionRetrieve, shipped, true),
					Entry("shipped, beside a policy on another type",
						[]policy.Policy{retrieveOf(channels)},
						access.ActionRetrieve, shipped, true),
					Entry("not shipped, for update",
						[]policy.Policy{retrieveOf(channels)},
						access.ActionUpdate, shipped, false),
					Entry("not shipped, for delete", nil,
						access.ActionDelete, shipped, false),
					Entry("not by the type of a shipped record", nil,
						access.ActionRetrieve,
						resource.ID{Type: shipped.Type, Key: uuid.New().String()},
						false),
				)
				It(fmt.Sprintf(
					"Should cover the subject and its policies for retrieve alone "+
						"(padded: %t)",
					padded,
				), func(ctx SpecContext) {
					held := retrieveOf(channel1)
					rights := rightsOf(ctx, with(held)...)
					retrieve := rights.Allowed(access.ActionRetrieve)
					update := rights.Allowed(access.ActionUpdate)
					Expect(retrieve(subject)).To(BeTrue())
					Expect(retrieve(held.ResourceID())).To(BeTrue())
					Expect(update(subject)).To(BeFalse())
					Expect(update(held.ResourceID())).To(BeFalse())
					Expect(retrieve(policy.Policy{Key: uuid.New()}.ResourceID())).
						To(BeFalse())
				})
			}

			It("Should hold the subject and the policies of its role", func(
				ctx SpecContext,
			) {
				held := retrieveOf(channel1)
				rights := rightsOf(ctx, held)
				Expect(rights.Subject()).To(Equal(rbactestutil.Subject(subject)))
				policies := rights.Policies()
				Expect(policies).To(HaveLen(1))
				Expect(policies[0].Key).To(Equal(held.Key))
			})
		})

		Describe("Shipped records", func() {
			request := func(
				subject resource.ID,
				action access.Action,
				objects ...resource.ID,
			) access.Request {
				return access.Request{
					Subject: rbactestutil.Subject(subject),
					Action:  action,
					Objects: objects,
				}
			}
			It("Should let a subject with no policy retrieve one", func(
				ctx SpecContext,
			) {
				Expect(rbacSvc.NewEnforcer(tx).Enforce(
					ctx, request(subject, access.ActionRetrieve, shipped),
				)).To(Succeed())
			})
			It("Should deny a change to one without a policy", func(ctx SpecContext) {
				Expect(rbacSvc.NewEnforcer(tx).Enforce(
					ctx, request(subject, access.ActionUpdate, shipped),
				)).To(MatchError(access.ErrDenied))
			})
			It("Should deny another record of the same type", func(ctx SpecContext) {
				other := resource.ID{Type: shipped.Type, Key: uuid.New().String()}
				Expect(rbacSvc.NewEnforcer(tx).Enforce(
					ctx, request(subject, access.ActionRetrieve, shipped, other),
				)).To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(other.String())),
				))
			})
			It("Should deny a subject that does not exist", func(ctx SpecContext) {
				gone := user.ResourceID(uuid.New())
				Expect(rbacSvc.NewEnforcer(tx).Enforce(
					ctx, request(gone, access.ActionRetrieve, shipped),
				)).To(MatchError(access.ErrDenied))
			})
		})

		Describe("Allows for a narrowed subject", func() {
			// held is what narrow leaves of a policy: the scope takes no part in
			// Allows.
			held := policy.Policy{
				Key:     uuid.New(),
				Objects: []resource.ID{{Type: resource.TypeChannel}},
				Actions: []access.Action{access.ActionRetrieve},
			}
			// pad holds enough objects that Allows checks sets in place of a scan.
			pad := policy.Policy{Key: uuid.New(), Actions: access.AllActions}
			for i := range 16 {
				pad.Objects = append(pad.Objects, resource.ID{
					Type: resource.TypeSchematic,
					Key:  strconv.Itoa(i),
				})
			}
			DescribeTable("Should cover neither its user nor the policies it holds",
				func(policies ...policy.Policy) {
					allowed := rbac.Allows(
						access.SubjectOf(auth.Session{
							Subject: subject,
							Scope:   &auth.Scope{Name: "narrowed"},
						}),
						policies,
						access.ActionRetrieve,
					)
					Expect(allowed(subject)).To(BeFalse())
					Expect(allowed(held.ResourceID())).To(BeFalse())
					Expect(allowed(obj1)).To(BeTrue())
				},
				Entry("few policies", held),
				Entry("many policies", held, pad),
			)
		})

		Describe("SameAccess", func() {
			labels := resource.ID{Type: "label"}
			base := policy.Policy{
				Key:     uuid.New(),
				Name:    "base",
				Role:    uuid.New(),
				Objects: []resource.ID{{Type: "channel", Key: "1"}, labels},
				Actions: []access.Action{access.ActionRetrieve},
			}
			DescribeTable("Should report whether two lists grant the same access",
				func(change func(policy.Policy) []policy.Policy, same bool) {
					Expect(rbac.SameAccess([]policy.Policy{base}, change(base))).
						To(Equal(same))
				},
				Entry("the same policies", func(p policy.Policy) []policy.Policy {
					return []policy.Policy{p}
				}, true),
				Entry("a new name", func(p policy.Policy) []policy.Policy {
					p.Name = "renamed"
					return []policy.Policy{p}
				}, true),
				Entry("another role", func(p policy.Policy) []policy.Policy {
					p.Role = uuid.New()
					return []policy.Policy{p}
				}, true),
				Entry("an internal policy", func(p policy.Policy) []policy.Policy {
					p.Internal = true
					return []policy.Policy{p}
				}, true),
				Entry("another key", func(p policy.Policy) []policy.Policy {
					p.Key = uuid.New()
					return []policy.Policy{p}
				}, false),
				Entry("another action", func(p policy.Policy) []policy.Policy {
					p.Actions = []access.Action{access.ActionUpdate}
					return []policy.Policy{p}
				}, false),
				Entry("one object fewer", func(p policy.Policy) []policy.Policy {
					p.Objects = p.Objects[:1]
					return []policy.Policy{p}
				}, false),
				Entry("another object type", func(p policy.Policy) []policy.Policy {
					p.Objects = []resource.ID{{Type: "range", Key: "1"}, labels}
					return []policy.Policy{p}
				}, false),
				Entry("another object key", func(p policy.Policy) []policy.Policy {
					p.Objects = []resource.ID{{Type: "channel", Key: "2"}, labels}
					return []policy.Policy{p}
				}, false),
				Entry("a type-only object", func(p policy.Policy) []policy.Policy {
					p.Objects = []resource.ID{{Type: "channel"}, labels}
					return []policy.Policy{p}
				}, false),
				Entry("reordered objects", func(p policy.Policy) []policy.Policy {
					p.Objects = []resource.ID{p.Objects[1], p.Objects[0]}
					return []policy.Policy{p}
				}, false),
				Entry("one more policy", func(p policy.Policy) []policy.Policy {
					other := p
					other.Key = uuid.New()
					return []policy.Policy{p, other}
				}, false),
				Entry("no policies", func(policy.Policy) []policy.Policy {
					return nil
				}, false),
			)
		})

		Describe("Policies of the subject's role", func() {
			var held, other *policy.Policy
			BeforeEach(func(ctx SpecContext) {
				r := &role.Role{Name: "held"}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())
				held = &policy.Policy{
					Role:    r.Key,
					Name:    "held",
					Objects: []resource.ID{obj1},
					Actions: []access.Action{access.ActionUpdate},
				}
				Expect(policyWriter.Create(ctx, held)).To(Succeed())
				setRole(ctx, tx, subject, r.Key)
				otherRole := &role.Role{Name: "other"}
				Expect(roleWriter.Create(ctx, otherRole)).To(Succeed())
				other = &policy.Policy{
					Role:    otherRole.Key,
					Name:    "other",
					Objects: []resource.ID{obj1},
					Actions: []access.Action{access.ActionUpdate},
				}
				Expect(policyWriter.Create(ctx, other)).To(Succeed())
			})
			It("Should let the subject retrieve them alone", func(ctx SpecContext) {
				allowed := MustSucceed(rbacSvc.NewEnforcer(tx).Allowed(
					ctx,
					rbactestutil.Subject(subject),
					access.ActionRetrieve,
				))
				Expect(allowed(held.ResourceID())).To(BeTrue())
				Expect(allowed(other.ResourceID())).To(BeFalse())
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
					Subject: rbactestutil.Subject(subject),
					Action:  access.ActionRetrieve,
					Objects: []resource.ID{held.ResourceID()},
				})).To(Succeed())
			})
			It("Should not let the subject delete them", func(ctx SpecContext) {
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
					Subject: rbactestutil.Subject(subject),
					Action:  access.ActionDelete,
					Objects: []resource.ID{held.ResourceID()},
				})).To(MatchError(access.ErrDenied))
			})
		})

		Describe("Own record", func() {
			var other resource.ID
			BeforeEach(func(ctx SpecContext) { other = createUser(ctx, tx) })
			It("Should let the subject retrieve itself alone", func(ctx SpecContext) {
				allowed := MustSucceed(rbacSvc.NewEnforcer(tx).Allowed(
					ctx,
					rbactestutil.Subject(subject),
					access.ActionRetrieve,
				))
				Expect(allowed(subject)).To(BeTrue())
				Expect(allowed(other)).To(BeFalse())
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
					Subject: rbactestutil.Subject(subject),
					Action:  access.ActionRetrieve,
					Objects: []resource.ID{subject},
				})).To(Succeed())
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
					Subject: rbactestutil.Subject(subject),
					Action:  access.ActionRetrieve,
					Objects: []resource.ID{subject, other},
				})).To(MatchError(ContainSubstring(
					"%s cannot retrieve %s",
					subject,
					other,
				)))
			})
			It("Should not let the subject update itself", func(ctx SpecContext) {
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
					Subject: rbactestutil.Subject(subject),
					Action:  access.ActionUpdate,
					Objects: []resource.ID{subject},
				})).To(MatchError(access.ErrDenied))
			})
		})

		Describe("Enforce after a role change", func() {
			It("Should allow access through the new role", func(ctx SpecContext) {
				r := &role.Role{
					Name:        "reader",
					Description: "Read-only access",
				}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())

				p := &policy.Policy{
					Role:    r.Key,
					Name:    "allow-read",
					Objects: []resource.ID{obj1},
					Actions: []access.Action{access.ActionRetrieve},
				}
				Expect(policyWriter.Create(ctx, p)).To(Succeed())
				setRole(ctx, tx, subject, r.Key)

				req := access.Request{
					Subject: rbactestutil.Subject(subject),
					Objects: []resource.ID{obj1},
					Action:  access.ActionRetrieve,
				}
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).To(Succeed())
			})

			It("Should deny access after the user moves to another role", func(
				ctx SpecContext,
			) {
				r := &role.Role{
					Name:        "reader",
					Description: "Read-only access",
				}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())

				p := &policy.Policy{
					Role:    r.Key,
					Name:    "allow-read",
					Objects: []resource.ID{obj1},
					Actions: []access.Action{access.ActionRetrieve},
				}
				Expect(policyWriter.Create(ctx, p)).To(Succeed())
				setRole(ctx, tx, subject, r.Key)

				req := access.Request{
					Subject: rbactestutil.Subject(subject),
					Objects: []resource.ID{obj1},
					Action:  access.ActionRetrieve,
				}
				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).To(Succeed())

				empty := &role.Role{Name: "empty"}
				Expect(roleWriter.Create(ctx, empty)).To(Succeed())
				setRole(ctx, tx, subject, empty.Key)
				Expect(
					rbacSvc.NewEnforcer(tx).Enforce(ctx, req),
				).To(MatchError(access.ErrDenied))
			})
		})
	})

	Describe("allowRequest action filtering", func() {
		// These specs exercise the !hasAction branch of allowRequest: a policy is
		// attached to the subject and its objects match the request, but its
		// Actions slice does not contain the requested action, so the policy must
		// be skipped during the search.
		var (
			policyWriter policy.Writer
			roleWriter   role.Writer
			subject      resource.ID
			obj          resource.ID
		)
		BeforeEach(func(ctx SpecContext) {
			tx = DeferClose(db.OpenTx())
			policyWriter = rbacSvc.Policy.NewWriter(tx, true)
			roleWriter = rbacSvc.Role.NewWriter(tx, true)
			subject = createUser(ctx, tx)
			obj = resource.ID{Type: "channel", Key: uuid.New().String()}
		})

		It(
			"Should deny when the matching policy's actions do not contain the requested action",
			func(ctx SpecContext) {
				r := &role.Role{Name: "read-only-" + uuid.New().String()}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())
				p := &policy.Policy{
					Role:    r.Key,
					Name:    "read-only-policy-" + uuid.New().String(),
					Objects: []resource.ID{obj},
					Actions: []access.Action{access.ActionRetrieve},
				}
				Expect(policyWriter.Create(ctx, p)).To(Succeed())
				setRole(ctx, tx, subject, r.Key)

				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
					Subject: rbactestutil.Subject(subject),
					Objects: []resource.ID{obj},
					Action:  access.ActionUpdate,
				})).To(MatchError(access.ErrDenied))
			},
		)

		It(
			"Should fall through a non-matching-action policy to a matching-action policy",
			func(ctx SpecContext) {
				r := &role.Role{Name: "split-actions-" + uuid.New().String()}
				Expect(roleWriter.Create(ctx, r)).To(Succeed())
				retrievePolicy := &policy.Policy{
					Role:    r.Key,
					Name:    "retrieve-only-" + uuid.New().String(),
					Objects: []resource.ID{obj},
					Actions: []access.Action{access.ActionRetrieve},
				}
				updatePolicy := &policy.Policy{
					Role:    r.Key,
					Name:    "update-only-" + uuid.New().String(),
					Objects: []resource.ID{obj},
					Actions: []access.Action{access.ActionUpdate},
				}
				Expect(policyWriter.Create(ctx, retrievePolicy)).To(Succeed())
				Expect(policyWriter.Create(ctx, updatePolicy)).To(Succeed())
				setRole(ctx, tx, subject, r.Key)

				Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
					Subject: rbactestutil.Subject(subject),
					Objects: []resource.ID{obj},
					Action:  access.ActionUpdate,
				})).To(Succeed())
			},
		)
	})

	Describe("Role policies", func() {
		var (
			policyWriter policy.Writer
			roleWriter   role.Writer
			subject      resource.ID
		)
		BeforeEach(func(ctx SpecContext) {
			tx = DeferClose(db.OpenTx())
			policyWriter = rbacSvc.Policy.NewWriter(tx, true)
			roleWriter = rbacSvc.Role.NewWriter(tx, true)
			subject = createUser(ctx, tx)
		})

		It("Should enforce the policies of an assigned role", func(ctx SpecContext) {
			r := &role.Role{
				Name:        "admin",
				Description: "Administrator role",
				Internal:    true,
			}
			Expect(roleWriter.Create(ctx, r)).To(Succeed())

			p1 := &policy.Policy{
				Role:     r.Key,
				Name:     "policy-1",
				Objects:  []resource.ID{{Type: "channel", Key: "ch1"}},
				Actions:  access.AllActions,
				Internal: true,
			}
			p2 := &policy.Policy{
				Role:    r.Key,
				Name:    "policy-2",
				Objects: []resource.ID{{Type: "project", Key: "p1"}},
				Actions: []access.Action{access.ActionRetrieve},
			}
			Expect(policyWriter.Create(ctx, p1)).To(Succeed())
			Expect(policyWriter.Create(ctx, p2)).To(Succeed())
			setRole(ctx, tx, subject, r.Key)

			enforcer := rbacSvc.NewEnforcer(tx)
			Expect(enforcer.Enforce(ctx, access.Request{
				Subject: rbactestutil.Subject(subject),
				Objects: []resource.ID{{Type: "channel", Key: "ch1"}},
				Action:  access.ActionDelete,
			})).To(Succeed())
			Expect(enforcer.Enforce(ctx, access.Request{
				Subject: rbactestutil.Subject(subject),
				Objects: []resource.ID{{Type: "project", Key: "p1"}},
				Action:  access.ActionRetrieve,
			})).To(Succeed())
			Expect(enforcer.Enforce(ctx, access.Request{
				Subject: rbactestutil.Subject(subject),
				Objects: []resource.ID{{Type: "project", Key: "p1"}},
				Action:  access.ActionUpdate,
			})).To(MatchError(access.ErrDenied))
		})

		It("Should deny a subject whose role has no policies", func(ctx SpecContext) {
			Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
				Subject: rbactestutil.Subject(subject),
				Objects: []resource.ID{{Type: "channel", Key: "ch1"}},
				Action:  access.ActionRetrieve,
			})).To(MatchError(access.ErrDenied))
		})
	})

	Describe("Role deletion", func() {
		BeforeEach(func() { tx = DeferClose(db.OpenTx()) })
		It("Should delete the policies of a role that no one holds", func(
			ctx SpecContext,
		) {
			roleWriter := rbacSvc.Role.NewWriter(tx, true)
			r := &role.Role{Name: "doomed"}
			Expect(roleWriter.Create(ctx, r)).To(Succeed())
			p := &policy.Policy{
				Role:    r.Key,
				Name:    "doomed-policy",
				Objects: []resource.ID{{Type: resource.TypeChannel}},
				Actions: []access.Action{access.ActionRetrieve},
			}
			Expect(rbacSvc.Policy.NewWriter(tx, true).Create(ctx, p)).To(Succeed())
			Expect(roleWriter.Delete(ctx, r.Key)).To(Succeed())
			Expect(rbacSvc.Policy.NewRetrieve().
				Where(policy.MatchKeys(p.Key)).
				Exists(ctx, tx)).To(BeFalse())
		})

		It("Should refuse to delete a role that a user holds", func(ctx SpecContext) {
			roleWriter := rbacSvc.Role.NewWriter(tx, true)
			r := &role.Role{Name: "held"}
			Expect(roleWriter.Create(ctx, r)).To(Succeed())
			subject := createUser(ctx, tx)
			setRole(ctx, tx, subject, r.Key)
			Expect(roleWriter.Delete(ctx, r.Key)).To(MatchError(gorp.RestrictError{
				Target:    gorp.NewTarget("role", r.Key),
				Holder:    gorp.NewTarget("user", userKey(subject)),
				Reference: "role",
			}))
			Expect(rbacSvc.RolesOf(ctx, tx, subject)).To(Equal([]role.Key{r.Key}))
		})

		It("Should refuse to delete a role that a rack holds", func(ctx SpecContext) {
			Expect(rbacSvc.Role.NewWriter(tx, true).
				Delete(ctx, rbacSvc.Builtin.DriverKey)).To(MatchError(
				gorp.RestrictError{
					Target:    gorp.NewTarget("role", rbacSvc.Builtin.DriverKey),
					Holder:    gorp.NewTarget("rack", rackSvc.EmbeddedKey),
					Reference: "role",
				},
			))
			Expect(rbacSvc.Policy.NewRetrieve().
				Where(policy.MatchRoles(rbacSvc.Builtin.DriverKey)).
				Exists(ctx, tx)).To(BeTrue())
		})
	})

	Describe("NewPolicyRetrieve", func() {
		var (
			held, other         *role.Role
			heldPolicy, outside policy.Policy
			subject             resource.ID
		)
		BeforeEach(func(ctx SpecContext) {
			tx = DeferClose(db.OpenTx())
			held = &role.Role{Name: "held"}
			other = &role.Role{Name: "other"}
			rw := rbacSvc.Role.NewWriter(tx, true)
			Expect(rw.Create(ctx, held)).To(Succeed())
			Expect(rw.Create(ctx, other)).To(Succeed())
			pw := rbacSvc.Policy.NewWriter(tx, true)
			heldPolicy = policy.Policy{
				Role:    held.Key,
				Name:    "held-policy",
				Objects: []resource.ID{{Type: resource.TypeChannel}},
				Actions: []access.Action{access.ActionRetrieve},
			}
			outside = policy.Policy{
				Role:    other.Key,
				Name:    "outside-policy",
				Objects: []resource.ID{{Type: resource.TypeChannel}},
				Actions: []access.Action{access.ActionRetrieve},
			}
			Expect(pw.Create(ctx, &heldPolicy)).To(Succeed())
			Expect(pw.Create(ctx, &outside)).To(Succeed())
			subject = createUser(ctx, tx)
			setRole(ctx, tx, subject, held.Key)
		})

		retrieve := func(ctx SpecContext, f policy.Filter) []policy.Policy {
			GinkgoHelper()
			var ps []policy.Policy
			Expect(rbacSvc.NewPolicyRetrieve().
				Where(f).
				Entries(&ps).
				Exec(ctx, tx)).To(Succeed())
			return ps
		}

		It("Should match the policies of a subject's role", func(ctx SpecContext) {
			Expect(retrieve(ctx, policy.MatchSubjects(subject))).
				To(ConsistOf(heldPolicy))
		})

		It("Should match no policies for a subject that does not exist", func(
			ctx SpecContext,
		) {
			missing := user.ResourceID(uuid.New())
			Expect(retrieve(ctx, policy.Or(
				policy.MatchSubjects(missing),
				policy.MatchKeys(outside.Key),
			))).To(ConsistOf(outside))
		})

		It("Should compose MatchSubjects under Not", func(ctx SpecContext) {
			Expect(retrieve(ctx, policy.And(
				policy.MatchKeys(heldPolicy.Key, outside.Key),
				policy.Not(policy.MatchSubjects(subject)),
			))).To(ConsistOf(outside))
		})

		It("Should match the policies of several subjects", func(ctx SpecContext) {
			second := createUser(ctx, tx)
			setRole(ctx, tx, second, other.Key)
			Expect(retrieve(ctx, policy.MatchSubjects(subject, second))).
				To(ConsistOf(heldPolicy, outside))
		})
	})

	Describe("RolesOf", func() {
		BeforeEach(func() { tx = DeferClose(db.OpenTx()) })
		It("Should return the roles of several subjects once each", func(
			ctx SpecContext,
		) {
			r := &role.Role{Name: "shared"}
			Expect(rbacSvc.Role.NewWriter(tx, true).Create(ctx, r)).To(Succeed())
			first, second := createUser(ctx, tx), createUser(ctx, tx)
			setRole(ctx, tx, first, r.Key)
			setRole(ctx, tx, second, r.Key)
			Expect(rbacSvc.RolesOf(ctx, tx, first, second)).
				To(Equal([]role.Key{r.Key}))
		})

		It("Should return the roles of a subject through a snapshot", func(
			ctx SpecContext,
		) {
			r := &role.Role{Name: "snapshot"}
			Expect(rbacSvc.Role.NewWriter(tx, true).Create(ctx, r)).To(Succeed())
			subject := createUser(ctx, tx)
			setRole(ctx, tx, subject, r.Key)
			Expect(tx.Commit(ctx)).To(Succeed())
			var roles []role.Key
			Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
				roles, err = rbacSvc.RolesOf(ctx, snap, subject)
				return err
			})).To(Succeed())
			Expect(roles).To(Equal([]role.Key{r.Key}))
		})

		It("Should return not found for a user that does not exist", func(
			ctx SpecContext,
		) {
			subject := createUser(ctx, tx)
			Expect(userSvc.NewWriter(tx).Delete(ctx, userKey(subject))).To(Succeed())
			Expect(rbacSvc.RolesOf(ctx, tx, subject)).Error().
				To(MatchError(query.ErrNotFound))
		})

		It(
			"Should return a validation error for a subject that cannot hold a role",
			func(ctx SpecContext) {
				Expect(rbacSvc.RolesOf(ctx, tx, resource.ID{
					Type: resource.TypeChannel,
					Key:  "ch1",
				})).Error().To(MatchError(ContainSubstring("cannot hold a role")))
			},
		)
	})

	Describe("Missing subjects", func() {
		BeforeEach(func() { tx = DeferClose(db.OpenTx()) })
		It("Should deny a user that was deleted", func(ctx SpecContext) {
			r := &role.Role{Name: "reader"}
			Expect(rbacSvc.Role.NewWriter(tx, true).Create(ctx, r)).To(Succeed())
			Expect(rbacSvc.Policy.NewWriter(tx, true).Create(ctx, &policy.Policy{
				Role:    r.Key,
				Name:    "read-channels",
				Objects: []resource.ID{{Type: resource.TypeChannel}},
				Actions: []access.Action{access.ActionRetrieve},
			})).To(Succeed())
			subject := createUser(ctx, tx)
			setRole(ctx, tx, subject, r.Key)
			req := access.Request{
				Subject: rbactestutil.Subject(subject),
				Objects: []resource.ID{{Type: resource.TypeChannel, Key: "ch1"}},
				Action:  access.ActionRetrieve,
			}
			Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).To(Succeed())
			Expect(userSvc.NewWriter(tx).Delete(ctx, userKey(subject))).To(Succeed())
			Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).
				To(MatchError(access.ErrDenied))
		})

		It("Should deny a rack that was deleted", func(ctx SpecContext) {
			r := &rack.Rack{Name: "doomed"}
			Expect(rackSvc.NewWriter(tx).Create(ctx, r)).To(Succeed())
			req := access.Request{
				Subject: rbactestutil.Subject(r.ResourceID()),
				Objects: []resource.ID{{Type: resource.TypeDevice, Key: "d1"}},
				Action:  access.ActionRetrieve,
			}
			Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).To(Succeed())
			Expect(rackSvc.NewWriter(tx).Delete(ctx, nil, r.Key)).To(Succeed())
			Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, req)).
				To(MatchError(access.ErrDenied))
		})

		It("Should reject a subject that cannot hold a role", func(ctx SpecContext) {
			Expect(rbacSvc.NewEnforcer(tx).Enforce(ctx, access.Request{
				Subject: rbactestutil.Subject(
					resource.ID{Type: resource.TypeChannel, Key: "ch1"},
				),
				Objects: []resource.ID{{Type: resource.TypeChannel, Key: "ch1"}},
				Action:  access.ActionRetrieve,
			})).To(MatchError(validate.ErrValidation))
		})
	})

	Describe("NewEnforcer", func() {
		It("Should enforce through a snapshot", func(ctx SpecContext) {
			tx = DeferClose(db.OpenTx())
			subject := createUser(ctx, tx)
			obj := resource.ID{Type: "channel", Key: "snapshot-channel"}
			r := &role.Role{Name: "snapshot-enforcer"}
			Expect(rbacSvc.Role.NewWriter(tx, true).Create(ctx, r)).To(Succeed())
			Expect(rbacSvc.Policy.NewWriter(tx, true).Create(ctx, &policy.Policy{
				Role:    r.Key,
				Name:    "snapshot-enforcer",
				Objects: []resource.ID{obj},
				Actions: []access.Action{access.ActionRetrieve},
			})).To(Succeed())
			setRole(ctx, tx, subject, r.Key)
			Expect(tx.Commit(ctx)).To(Succeed())
			req := access.Request{
				Subject: rbactestutil.Subject(subject),
				Objects: []resource.ID{obj},
				Action:  access.ActionRetrieve,
			}
			Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
				return rbacSvc.NewEnforcer(snap).Enforce(ctx, req)
			})).To(Succeed())
		})

		It("Should create a functional enforcer", func(ctx SpecContext) {
			enforcer := rbacSvc.NewEnforcer(db)
			Expect(enforcer).ToNot(BeNil())

			var subject resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				subject = createUser(ctx, tx)
				return nil
			})).To(Succeed())
			obj := resource.ID{Type: "channel", Key: "ch1"}
			req := access.Request{
				Subject: rbactestutil.Subject(subject),
				Objects: []resource.ID{obj},
				Action:  access.ActionRetrieve,
			}
			Expect(enforcer.Enforce(ctx, req)).To(MatchError(access.ErrDenied))
		})

		It("Should use provided transaction", func(ctx SpecContext) {
			tx = DeferClose(db.OpenTx())
			enforcer := rbacSvc.NewEnforcer(tx)
			Expect(enforcer).ToNot(BeNil())

			policyWriter := rbacSvc.Policy.NewWriter(tx, true)
			roleWriter := rbacSvc.Role.NewWriter(tx, true)
			subject := createUser(ctx, tx)
			obj := resource.ID{Type: "channel", Key: "ch1"}

			r := &role.Role{Name: "test-role", Description: "Test role"}
			Expect(roleWriter.Create(ctx, r)).To(Succeed())

			p := &policy.Policy{
				Role:    r.Key,
				Name:    "allow-read",
				Objects: []resource.ID{obj},
				Actions: []access.Action{access.ActionRetrieve},
			}
			Expect(policyWriter.Create(ctx, p)).To(Succeed())
			setRole(ctx, tx, subject, r.Key)

			req := access.Request{
				Subject: rbactestutil.Subject(subject),
				Objects: []resource.ID{obj},
				Action:  access.ActionRetrieve,
			}
			Expect(enforcer.Enforce(ctx, req)).To(Succeed())
		})
	})
})

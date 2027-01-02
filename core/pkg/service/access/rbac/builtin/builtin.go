// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package builtin defines the built-in roles of the Core and their policies: Owner,
// Engineer, Operator, Driver, and Viewer, and two for the user of a linked Core that
// keeps backups: Managing Core with backups and Viewer with backups. The Core creates
// each one that is missing on start, and never changes one that exists.
package builtin

import (
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// The keys of the built-in roles. A shipped key never changes. A release that changes
// a shipped value of a built-in role or policy adds a migration that sets the value
// only where the stored record still holds the old one.
var (
	ownerKey    = uuid.MustParse("541d8eee-3b70-4b3c-9189-5062523b2634")
	engineerKey = uuid.MustParse("4381e241-060d-4358-801e-3a3e27274e99")
	operatorKey = uuid.MustParse("59b561d4-0e9c-4d72-a03b-74a548ce8013")
	driverKey   = uuid.MustParse("09dc679b-8466-4e90-ad26-a3698e05cf97")
	viewerKey   = uuid.MustParse("9a658a70-f1d8-4316-be24-c8d3478d9bcc")

	managingBackupsKey = uuid.MustParse("fb0bec31-c351-42a2-bdde-73dcc72f5b77")
	viewerBackupsKey   = uuid.MustParse("ef5fbdae-5ba2-4fd9-af67-0c7fe5a138b9")
)

// Role is a built-in role and the policies that it ships with.
type Role struct {
	Role     role.Role
	Policies []policy.Policy
}

// Roles returns the built-in roles with their shipped values, in the order the Core
// creates them.
func Roles() []Role {
	return []Role{
		{Role: viewerRole, Policies: viewerPolicies},
		{Role: viewerBackupsRole, Policies: viewerBackupsPolicies},
		{Role: driverRole, Policies: driverPolicies},
		{Role: operatorRole, Policies: operatorPolicies},
		{Role: engineerRole, Policies: engineerPolicies},
		{Role: managingBackupsRole, Policies: managingBackupsPolicies},
		{Role: ownerRole, Policies: ownerPolicies},
	}
}

// hardwareObjects are the records of the hardware that the Driver connects to.
var hardwareObjects = []resource.ID{
	{Type: resource.TypeDevice},
	{Type: resource.TypeEtherCATMaster},
	{Type: resource.TypeEtherCATSlave},
	{Type: resource.TypeHTTPServer},
	{Type: resource.TypeMqttBroker},
	{Type: resource.TypeKafkaCluster},
	{Type: resource.TypeLabjackDevice},
	{Type: resource.TypeModbusServer},
	{Type: resource.TypeNIChassis},
	{Type: resource.TypeNIDevice},
	{Type: resource.TypeOPCUAServer},
	{Type: resource.TypeSiftEnvironment},
	{Type: resource.TypeTCPServer},
	{Type: resource.TypeUDPSocket},
	{Type: resource.TypeSerialPort},
	{Type: resource.TypeCANBus},
	{Type: resource.TypeWebsocketServer},
	{Type: resource.TypeLogixController},
	{Type: resource.TypeRTSPCamera},
}

// userObjects are the records of user management.
var userObjects = []resource.ID{
	{Type: resource.TypeUser},
	{Type: resource.TypeRole},
	{Type: resource.TypePolicy},
	{Type: resource.TypeBuiltin},
}

var allObjects = slices.Concat([]resource.ID{
	{Type: resource.TypeLabel},
	{Type: resource.TypeLog},
	{Type: resource.TypeVideo},
	{Type: resource.TypeNode},
	{Type: resource.TypeChannel},
	{Type: resource.TypeGroup},
	{Type: resource.TypeRange},
	{Type: resource.TypeFramer},
	{Type: resource.TypeUser},
	{Type: resource.TypeProject},
	{Type: resource.TypePanel},
	{Type: resource.TypeSchematic},
	{Type: resource.TypeLineplot},
	{Type: resource.TypeRack},
}, hardwareObjects, []resource.ID{
	{Type: resource.TypeTask},
	{Type: resource.TypeTable},
	{Type: resource.TypeArc},
	{Type: resource.TypeArcFolder},
	{Type: resource.TypeSchematicSymbol},
	{Type: resource.TypeStatus},
	{Type: resource.TypeRole},
	{Type: resource.TypePolicy},
	{Type: resource.TypeBuiltin},
	{Type: resource.TypeView},
	{Type: resource.TypeSecret},
	{Type: resource.TypeCertificate},
	{Type: resource.TypeCommit},
	{Type: resource.TypeGitRemote},
	{Type: resource.TypeRetentionRule},
	{Type: resource.TypeColor},
	{Type: resource.TypeEnumeration},
	{Type: resource.TypeScale},
	{Type: resource.TypeTextStyle},
	{Type: resource.TypeCalculation},
	{Type: resource.TypeICD},
})

// linkObjects are in policies of their own. A type in allObjects would reach only the
// Cores that start for the first time, because a stored policy never changes.
var linkObjects = append(
	[]resource.ID{{Type: resource.TypeCoreLink}}, replicationObjects...,
)

var replicationObjects = []resource.ID{
	{Type: resource.TypeReplicationRule},
	{Type: resource.TypeReplicationDestination},
	{Type: resource.TypeReplicationPolicy},
}

var (
	ownerRoleName = "Owner"
	ownerRole     = role.Role{
		Key:         ownerKey,
		Name:        ownerRoleName,
		Description: "Full control of deployment, including user registration and security.",
		Internal:    true,
	}
	ownerPolicies = []policy.Policy{
		{
			Key:      uuid.MustParse("8e362063-3593-40b9-9ac4-f00835e3699e"),
			Role:     ownerKey,
			Name:     ownerRoleName,
			Objects:  allObjects,
			Actions:  access.AllActions,
			Internal: true,
		},
		{
			Key:      uuid.MustParse("d3368530-c773-480e-beeb-5ede59afc133"),
			Role:     ownerKey,
			Name:     "Owner Link Access",
			Objects:  linkObjects,
			Actions:  access.AllActions,
			Internal: true,
		},
	}
)

var (
	engineerRoleName = "Engineer"
	engineerRole     = role.Role{
		Key:         engineerKey,
		Name:        engineerRoleName,
		Description: "Full access to system configuration, except for user management.",
		Internal:    true,
	}
	engineerPolicies = []policy.Policy{
		{
			Key:      uuid.MustParse("3f2a7409-1be0-4b1b-b991-7dd19a00dced"),
			Role:     engineerKey,
			Name:     "Engineer Edit Access",
			Objects:  lo.Without(allObjects, userObjects...),
			Actions:  access.AllActions,
			Internal: true,
		},
		{
			Key:      uuid.MustParse("eab8db13-6dfb-4efd-b67e-81da399901c1"),
			Role:     engineerKey,
			Name:     "Engineer View Access",
			Objects:  userObjects,
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
		{
			Key:      uuid.MustParse("53ddb43c-5905-4576-b020-f2a152effd9f"),
			Role:     engineerKey,
			Name:     "Engineer Link View Access",
			Objects:  linkObjects,
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
		{
			Key:      uuid.MustParse("72e0525f-08dc-4afc-ab45-999bcdb8054a"),
			Role:     engineerKey,
			Name:     "Engineer Replication Access",
			Objects:  replicationObjects,
			Actions:  access.AllActions,
			Internal: true,
		},
	}
)

var (
	driverRoleName = "Driver"
	driverRole     = role.Role{
		Key:         driverKey,
		Name:        driverRoleName,
		Description: "For racks running the Synnax Driver. Full access to hardware and task configuration.",
		Internal:    true,
	}
	driverPolicies = []policy.Policy{
		{
			Key:  uuid.MustParse("c81e109f-97cc-4f02-af38-5ea2b269e97f"),
			Role: driverKey,
			Name: "Driver Edit Access",
			Objects: slices.Concat(
				[]resource.ID{{Type: resource.TypeRange}},
				hardwareObjects,
				[]resource.ID{
					{Type: resource.TypeTask},
					{Type: resource.TypeArc},
					{Type: resource.TypeStatus},
				},
			),
			Actions:  access.AllActions,
			Internal: true,
		},
		{
			Key:      uuid.MustParse("10df62a7-23f0-4222-93ed-9618a8382e1a"),
			Role:     driverKey,
			Name:     "Driver Rack Access",
			Objects:  []resource.ID{{Type: resource.TypeRack}},
			Actions:  []access.Action{access.ActionRetrieve, access.ActionUpdate},
			Internal: true,
		},
		{
			Key:      uuid.MustParse("e5e8ea08-8e23-43ee-bb52-cb90b7ce9a59"),
			Role:     driverKey,
			Name:     "Driver Channel View Access",
			Objects:  []resource.ID{{Type: resource.TypeChannel}},
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
		{
			Key:      uuid.MustParse("be46aae8-88db-4dd1-ac5d-fafda2c8cf2b"),
			Role:     driverKey,
			Name:     "Driver ICD View Access",
			Objects:  []resource.ID{{Type: resource.TypeICD}},
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
		{
			Key:      uuid.MustParse("05456004-502b-4cbe-a7aa-54b2160c5ce7"),
			Role:     driverKey,
			Name:     "Driver Enumeration View Access",
			Objects:  []resource.ID{{Type: resource.TypeEnumeration}},
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
		{
			Key:      uuid.MustParse("66e928e3-5398-4f98-aabe-86ddb9b41966"),
			Role:     driverKey,
			Name:     "Driver Scale View Access",
			Objects:  []resource.ID{{Type: resource.TypeScale}},
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
		{
			Key:      uuid.MustParse("fa60df70-3bd5-4621-911c-5c6d436caf0f"),
			Role:     driverKey,
			Name:     "Driver Secret View Access",
			Objects:  []resource.ID{{Type: resource.TypeSecret}},
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
		{
			Key:      uuid.MustParse("bd2190e1-88ed-4e8d-974c-318a268f6fbd"),
			Role:     driverKey,
			Name:     "Driver Calculation View Access",
			Objects:  []resource.ID{{Type: resource.TypeCalculation}},
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
		{
			Key:     uuid.MustParse("0daaeb63-fe1f-4f3f-931a-0d0ab07dc017"),
			Role:    driverKey,
			Name:    "Driver Certificate Access",
			Objects: []resource.ID{{Type: resource.TypeCertificate}},
			Actions: []access.Action{
				access.ActionCreate,
				access.ActionRetrieve,
			},
			Internal: true,
		},
		{
			Key:     uuid.MustParse("5e0b32e8-5047-4a84-9032-ce43bcb6ae7a"),
			Role:    driverKey,
			Name:    "Driver Framer Access",
			Objects: []resource.ID{{Type: resource.TypeFramer}},
			Actions: []access.Action{
				access.ActionCreate,
				access.ActionRetrieve,
			},
			Internal: true,
		},
	}
)

var (
	operatorRoleName = "Operator"
	operatorRole     = role.Role{
		Key:         operatorKey,
		Name:        operatorRoleName,
		Description: "Can view projects and visualizations, control hardware and data acquisition tasks. Cannot modify system configuration.",
		Internal:    true,
	}
	operatorPolicies = []policy.Policy{
		{
			Key:  uuid.MustParse("16cf831c-43f3-4d95-9e49-3329c978a8e8"),
			Role: operatorKey,
			Name: "Operator Edit Access",
			Objects: []resource.ID{
				{Type: resource.TypeFramer},
				{Type: resource.TypeRange},
			},
			Actions:  access.AllActions,
			Internal: true,
		},
		{
			Key:      uuid.MustParse("af0e9f64-e6a6-4249-96af-bb64db99799d"),
			Role:     operatorKey,
			Name:     "Operator View Access",
			Objects:  allObjects,
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
		{
			Key:      uuid.MustParse("94f8b900-83f0-46d2-8dc7-4c3921423a0c"),
			Role:     operatorKey,
			Name:     "Operator Link View Access",
			Objects:  linkObjects,
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
	}
)

var (
	viewerRoleName = "Viewer"
	viewerRole     = role.Role{
		Key:         viewerKey,
		Name:        viewerRoleName,
		Description: "View access to all resources.",
		Internal:    true,
	}
	viewerPolicies = []policy.Policy{
		{
			Key:      uuid.MustParse("c3ec4ebe-6d14-4170-9c91-41e76aab7fee"),
			Role:     viewerKey,
			Name:     viewerRoleName,
			Objects:  allObjects,
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
		{
			Key:      uuid.MustParse("34d1a8b2-23a3-4d4b-acdc-0b9f233d1ce2"),
			Role:     viewerKey,
			Name:     "Viewer Link View Access",
			Objects:  linkObjects,
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		},
	}
)

// withBackups returns the policies of a role with the rights of base and the right to
// make backups of this Core. A backup holds every password hash, so that right is in no
// base but Owner. A policy belongs to one role, so each one is a copy, with the key at
// its place in keys. The last key is for the backups, so a new policy of a base goes to
// its end, and its key before the last one here.
func withBackups(
	r role.Role,
	base []policy.Policy,
	keys ...policy.Key,
) []policy.Policy {
	policies := make([]policy.Policy, 0, len(base)+1)
	for i, p := range base {
		p.Key, p.Role, p.Name = keys[i], r.Key, r.Name+": "+p.Name
		policies = append(policies, p)
	}
	return append(policies, policy.Policy{
		Key:  keys[len(base)],
		Role: r.Key,
		Name: r.Name + ": Backup Access",
		Objects: []resource.ID{
			{Type: resource.TypeBuiltin, Key: core.BackupResourceKey},
		},
		Actions:  []access.Action{access.ActionCreate},
		Internal: true,
	})
}

var (
	viewerBackupsRole = role.Role{
		Key:         viewerBackupsKey,
		Name:        "Viewer with backups",
		Description: "For the user of a linked Core that only views this one. View access to all resources, and can make backups of this Core.",
		Internal:    true,
	}
	viewerBackupsPolicies = withBackups(
		viewerBackupsRole,
		viewerPolicies,
		uuid.MustParse("5c9197b8-8acc-4eb9-a795-cfc5f5a42c03"),
		uuid.MustParse("5231b30f-8f06-4ed0-8d26-2de13e858668"),
		uuid.MustParse("2dca4987-2d33-4073-a883-76f9f2e96304"),
	)
	managingBackupsRole = role.Role{
		Key:         managingBackupsKey,
		Name:        "Managing Core with backups",
		Description: "For the user of a linked Core that manages this one. Full access to system configuration, except for user management, and can make backups of this Core.",
		Internal:    true,
	}
	managingBackupsPolicies = withBackups(
		managingBackupsRole,
		engineerPolicies,
		uuid.MustParse("d1b5f882-e07e-4c93-93b8-f51fe777b760"),
		uuid.MustParse("16684d16-af55-4e4f-9d4e-96600da5f211"),
		uuid.MustParse("09a4433b-fdad-45d7-b3ea-d44695a05f9a"),
		uuid.MustParse("89ff7bb6-e8c7-4817-bf1a-e455a02c5eab"),
		uuid.MustParse("73464ec0-c70c-44eb-a9f0-2e229018ac80"),
	)
)

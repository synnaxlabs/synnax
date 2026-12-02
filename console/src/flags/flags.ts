// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Static build-time flags that hide unfinished work in the Console build. Vite replaces
// the build constants statically, so dark code tree-shakes out of the Console build. A
// flag is on only where its expression says. Use `IS_DEV` for dev builds and
// `import.meta.env.VITE_FLAGS_ENABLED === "true"` for the integration build and specs,
// or `import.meta.env.MODE === "test"` for specs alone, while the integration tests
// still drive the old path. Release builds leave a flag off, except that a Desktop
// release turns on a flag whose expression is true when `DESKTOP` is. Each entry names
// its owner, its Linear umbrella issue, and the release that removes it.
//
// Keep each flag its own `export const`: the bundler folds `FLAGS.breaks` to a literal,
// but not a property of an object.

// Owner: Emiliano Bonilla. Umbrella: SY-6601. On in Desktop. Removed in 0.64.
export const breaks =
  IS_DEV || DESKTOP || import.meta.env.VITE_FLAGS_ENABLED === "true";
// Owner: Emiliano Bonilla. Umbrella: SY-3942. On in Desktop. Removed in 0.64.
export const compare =
  IS_DEV || DESKTOP || import.meta.env.VITE_FLAGS_ENABLED === "true";
// Owner: Patrick Dotson. Umbrella: SY-5127. Removed in 0.63. Reads NI devices from
// their typed tables. Turns on when the Driver writes them.
export const typedNIDevices = false;
// Owner: Patrick Dotson. Umbrella: SY-5127. Removed in 0.63. Reads and writes OPC UA
// servers in their typed table. Turns on when the Driver reads them and the device tree
// lists them, since an edit from the tree opens the typed form.
export const typedOPCUAServers = false;
// Owner: Patrick Dotson. Umbrella: SY-5127. Removed in 0.63. Reads MQTT brokers from
// their typed table. Turns on when the Console switches MQTT over.
export const typedMQTTBrokers = false;
// Owner: Patrick Dotson. Umbrella: SY-5127. Removed in 0.63. Reads Kafka clusters from
// their typed table. Turns on when the Console switches Kafka over.
export const typedKafkaClusters = false;
// Owner: Patrick Dotson. Umbrella: SY-5127. Removed in 0.63. Reads Sift environments
// from their typed table. Turns on when the Console switches Sift over.
export const typedSiftEnvironments = false;
// Owner: Patrick Dotson. Umbrella: SY-5127. Removed in 0.63. Reads and writes HTTP
// servers in their typed table. Turns on when the Driver reads them.
export const typedHTTPServers = false;
// Owner: Patrick Dotson. Umbrella: SY-5127. Removed in 0.63. Reads EtherCAT masters and
// slaves from their typed tables. Turns on when the Driver writes them.
export const typedEtherCATDevices = false;
// Owner: Patrick Dotson. Umbrella: SY-5127. Removed in 0.63. Reads LabJack devices
// from their typed table. Turns on when the Console switches LabJack over.
export const typedLabJackDevices = false;
// Owner: Patrick Dotson. Umbrella: SY-5127. Removed in 0.63. Reads and writes Modbus
// servers in their typed table. Turns on when the Driver reads them.
export const typedModbusServers = false;
// Owner: Emiliano Bonilla. Umbrella: SY-6757. Removed in 0.64.
export const symbolMotion = IS_DEV || import.meta.env.VITE_FLAGS_ENABLED === "true";
// Owner: Emiliano Bonilla. Umbrella: SY-6323. Removed in 0.64.
export const bus = IS_DEV || import.meta.env.VITE_FLAGS_ENABLED === "true";

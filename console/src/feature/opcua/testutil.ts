// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { opcua, rack, Synnax, task } from "@synnaxlabs/client";
import { deep, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";

import { Device } from "@/feature/opcua/device";
import { createRunningRack } from "@/platform/device/testutil";
import { dragOnto } from "@/testutil";

/** A real self-signed certificate, with the details a Driver reports for it. */
export const SERVER_CERTIFICATE: Device.CertificateInfo = {
  pem: `-----BEGIN CERTIFICATE-----
MIIBbjCCARSgAwIBAgIUbAC1w3Ys7iTmtmRuMq9Yc9mWGIYwCgYIKoZIzj0EAwIw
HTEbMBkGA1UEAwwSVGVzdCBPUEMgVUEgU2VydmVyMB4XDTI2MTAyODAzMjYwNFoX
DTI5MTAyNzAzMjYwNFowHTEbMBkGA1UEAwwSVGVzdCBPUEMgVUEgU2VydmVyMFkw
EwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEdYv3TM93q9WM57JxVZXJrPZo/ZbJhbTL
G1+3vlX0+Pegd7JQU3IUR1xGqU/Ru61WW2wvZ4+udIzz18RUlh3VI6MyMDAwHQYD
VR0OBBYEFNp4E77F1OoaPcOBxy4GgjjSHCTfMA8GA1UdEwEB/wQFMAMBAf8wCgYI
KoZIzj0EAwIDSAAwRQIgLX31Bclin170gZ3T2k2Qs7vbnbzDTBnjS4LJ7Cu84TAC
IQDyvwdbi7qXLS7bkjYtMlxZ94PTGKApVOsBgqdDntq6EA==
-----END CERTIFICATE-----
`,
  thumbprint: "FF6516FCE022F97F23B6F679179DB7FE68CB2D9C",
  subject: "CN=Test OPC UA Server",
  notAfter: "2029-10-27T03:26:04Z",
};

export interface CreateOPCDeviceOptions {
  configured?: boolean;
  properties?: Partial<Device.Properties>;
  /** The rack of the device. A new rack when absent. */
  rack?: rack.Key;
  /** The key of the device and its typed server. A new key when absent. */
  key?: string;
}

/**
 * Creates a configured OPC UA server device on the live Core, and the typed server
 * under the same key that task configs reference.
 */
export const createOPCDevice = async (
  client: Synnax,
  {
    configured = true,
    properties,
    rack,
    key = uuid.create(),
  }: CreateOPCDeviceOptions = {},
): Promise<Device.Device> => {
  const rackKey = rack ?? (await client.racks.create({ name: uniqueName("rack") })).key;
  const name = uniqueName("opc_server");
  await client.opcua.servers.create({
    key,
    rack: rackKey,
    name,
    connection: { endpoint: "opc.tcp://localhost:4840" },
  });
  return await client.devices.create(
    {
      key,
      name,
      rack: rackKey,
      location: "opc.tcp://localhost:4840",
      make: Device.MAKE,
      model: "OPC UA server",
      configured,
      properties: { ...deep.copy(Device.ZERO_PROPERTIES), ...properties },
    },
    Device.SCHEMAS,
  );
};

/**
 * Creates a variable node with a unique name, as the browser lists it. A structure node
 * has no data type.
 */
export const createVariableNode = (dataType: string = ""): Device.ScannedNode => {
  const name = uniqueName("Node").replace(/_/g, "");
  return {
    key: `ns=1;s=${name}`,
    nodeId: `ns=1;s=${name}`,
    name,
    nodeClass: "Variable",
    dataType,
    isArray: false,
    field: "",
  };
};

/** Creates an OPC UA server, with a legacy device under the same key. */
export const createOPCServer = async (
  client: Synnax,
  options?: CreateOPCDeviceOptions,
): Promise<opcua.server.Server> =>
  await client.opcua.servers.retrieve({
    key: (await createOPCDevice(client, options)).key,
  });

/**
 * Creates a rack that reports as running until the test ends, with an OPC UA scan task
 * and a server on that rack.
 */
export const createScannedDevice = async (
  client: Synnax,
): Promise<{ scan: task.Task; device: opcua.server.Server }> => {
  const rack = await createRunningRack(client, "opc");
  const scan = await rack.createTask({
    name: uniqueName("opcua_scan"),
    type: Device.SCAN_TYPE,
    config: {},
  });
  return { scan, device: await createOPCServer(client, { rack: rack.key }) };
};

/** Creates the member at field of a structure node, as the browser lists it. */
export const createMember = (
  node: Device.ScannedNode,
  field: string,
  dataType: string,
): Device.ScannedNode => ({
  ...node,
  key: `${node.nodeId}/${field}`,
  name: field,
  dataType,
  field,
});

/**
 * Drags the browser node with the name onto the task channel row whose node line shows
 * the node name and ID of target.
 */
export const dragNode = async (
  name: string,
  { nodeName, nodeId }: { nodeName: string; nodeId: string },
): Promise<void> =>
  dragOnto(
    await screen.findByText(name),
    await screen.findByText(`${nodeName} ${nodeId}`),
  );

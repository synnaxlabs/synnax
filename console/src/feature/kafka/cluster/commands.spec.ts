// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { kafka, rack } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Access } from "@synnaxlabs/pluto";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Kafka } from "@/feature/kafka";
import {
  createTestClientWithGrants,
  type Grants,
  renderHookWithConsole,
} from "@/testutil";

const client = createTestClient();

const renderGate = async (grants: Grants) => {
  const gate = Kafka.Cluster.CONNECT_COMMAND.useVisible;
  assertDefined(gate);
  return await renderHookWithConsole(
    () => ({
      visible: gate(),
      loaded: Access.useRetrieveGranted(rack.TYPE_RESOURCE_ID),
    }),
    { client: await createTestClientWithGrants(client, grants) },
  );
};

describe("Kafka cluster commands", () => {
  it("should offer the connect command to a subject who may create clusters", async () => {
    const { result } = await renderGate({
      retrieve: [rack.TYPE_RESOURCE_ID],
      create: [kafka.cluster.TYPE_RESOURCE_ID],
    });
    await waitFor(() => expect(result.current.visible).toBe(true));
  });

  it("should withhold the connect command from a subject who cannot create clusters", async () => {
    const { result } = await renderGate({ retrieve: [rack.TYPE_RESOURCE_ID] });
    await waitFor(() => expect(result.current.loaded).toBe(true));
    expect(result.current.visible).toBe(false);
  });
});

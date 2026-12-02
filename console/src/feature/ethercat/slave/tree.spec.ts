// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";
import { stubClipboardWrite } from "@synnaxlabs/lyra/testutil";
import { strings, uuid } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { Link } from "@/platform/link";
import { createResource, renderCopyContextMenuItem } from "@/platform/tree/testutil";
import { createCore, createCoreState } from "@/session/core/testutil";

const CORE = createCore("Alpha", { clusterKey: "cluster-9" });

describe("EtherCAT slave tree item", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("should copy a deep link to the slave", async () => {
    const key = uuid.create();
    const write = stubClipboardWrite();
    await renderCopyContextMenuItem({
      resources: [createResource(ethercat.slave.resourceID(key), "Inlet")],
      items: EtherCAT.Slave.TREE_ITEMS,
      preloadedState: createCoreState([CORE], CORE.key),
    });
    fireEvent.click(screen.getByText("Copy"));
    await waitFor(() => expect(write).toHaveBeenCalledTimes(1));
    const [item] = write.mock.calls[0][0];
    expect(await item.data["text/html"].text()).toBe(
      `<a href="${strings.escapeHTML(Link.createWeb(window.location.href, "cluster-9", { type: "ethercat_slave", key }))}">Inlet</a>`,
    );
  });
});

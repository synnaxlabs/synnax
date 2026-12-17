// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { connection, Synnax as Client, SynnaxParams } from "@synnaxlabs/client";
import { render } from "@testing-library/react";
import { useLayoutEffect } from "react";
import { describe, expect, it, vi } from "vitest";

import { Status } from "@/status";
import { status } from "@/status/aether";
import { Synnax } from "@/synnax";
import { synnax } from "@/synnax/aether";
import { createAetherProvider } from "@/testutil";

vi.mock("@synnaxlabs/client", async (importOriginal) => {
  const actual = await importOriginal<{ connection: typeof connection }>();
  class PageClient {
    connection = {
      status: actual.connection.DEFAULT_STATUS,
      onChange: () => () => {},
    };
    close = async () => {};
  }
  return { ...actual, Synnax: PageClient };
});

const AetherProvider = createAetherProvider({
  ...synnax.REGISTRY,
  ...status.REGISTRY,
});

describe("Synnax.useCurrent", () => {
  it("should withhold the previous client until the selected Core owns the page", () => {
    const seen = vi.fn<(page: Client | null, current: Client | null) => void>();
    const Probe = () => {
      const page = Synnax.use();
      const current = Synnax.useCurrent();
      useLayoutEffect(() => seen(page, current));
      return null;
    };
    const tree = (connParams?: SynnaxParams) => (
      <AetherProvider>
        <Status.Aggregator log={() => {}}>
          <Synnax.Provider connParams={connParams}>
            <Probe />
          </Synnax.Provider>
        </Status.Aggregator>
      </AetherProvider>
    );
    const first = { host: "first.invalid", port: 1234 };
    const { rerender } = render(tree(first));
    const a = seen.mock.lastCall?.[0];
    expect(a).toBeDefined();
    expect(a).not.toBeNull();
    expect(seen.mock.lastCall?.[1]).toBe(a);
    seen.mockClear();
    rerender(tree({ ...first }));
    expect(seen.mock.lastCall?.[1]).toBe(a);
    seen.mockClear();
    rerender(tree({ ...first, host: "second.invalid" }));
    expect(seen.mock.calls[0][0]).toBe(a);
    expect(seen.mock.calls[0][1]).toBeNull();
    const b = seen.mock.lastCall?.[0];
    expect(b).toBeDefined();
    expect(b).not.toBeNull();
    expect(b).not.toBe(a);
    expect(seen.mock.lastCall?.[1]).toBe(b);
    seen.mockClear();
    rerender(tree());
    expect(seen.mock.calls[0][0]).toBe(b);
    expect(seen.mock.calls[0][1]).toBeNull();
    expect(seen.mock.lastCall).toEqual([null, null]);
  });
});

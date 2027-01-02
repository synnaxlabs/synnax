// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { CoreLink } from "@/platform/core-link";
import { createIdleLink, deleteMade } from "@/platform/core-link/testutil";
import { renderHookWithConsole } from "@/testutil";

const creator = createTestClient();
const names: string[] = [];

describe("CoreLink.useLinkedClient", () => {
  afterEach(async () => {
    vi.useRealTimers();
    await deleteMade(creator, names.splice(0));
  });

  it("should try again after a failure to open the client", async () => {
    const name = uniqueName("Central");
    names.push(name);
    const { key } = await createIdleLink(creator, name);
    let isCut = true;
    const client = createTestClient({
      middleware: [
        async (ctx, next) => {
          if (isCut && ctx.target.includes("link")) throw new Unreachable();
          return await next(ctx);
        },
      ],
    });
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
    const { result } = await renderHookWithConsole(
      () => CoreLink.useLinkedClient(key, true),
      { client },
    );
    await waitFor(() => expect(Unreachable.matches(result.current.error)).toBe(true));
    isCut = false;
    act(() => void vi.advanceTimersByTime(TimeSpan.seconds(5).milliseconds));
    await waitFor(() => expect(result.current.client).not.toBeNull());
    expect(result.current.error).toBeNull();
  });
});

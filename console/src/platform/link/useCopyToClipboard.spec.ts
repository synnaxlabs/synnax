// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Status } from "@synnaxlabs/lyra/status";
import { stubClipboardWriteText } from "@synnaxlabs/lyra/testutil";
import { act, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, type Mock } from "vitest";

import { Link } from "@/platform/link";
import { createCore } from "@/session/core/testutil";
import { renderHookWithConsole } from "@/testutil";

const CORE = createCore("My Core");

describe("Link.useCopyToClipboard", () => {
  let writeText: Mock;
  beforeEach(() => {
    writeText = stubClipboardWriteText();
  });

  it("copies the Console's address when no resource ID is given", async () => {
    const { result } = await renderHookWithConsole(() => Link.useCopyToClipboard());
    act(() => result.current({ core: CORE, name: "My Core" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(Link.create(CORE)));
  });

  it("appends the resource type and key when an ID is given", async () => {
    const { result } = await renderHookWithConsole(() => Link.useCopyToClipboard());
    act(() =>
      result.current({
        core: CORE,
        name: "My Range",
        resourceID: { type: "range", key: "r1" },
      }),
    );
    await waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(
        Link.create(CORE, { type: "range", key: "r1" }),
      ),
    );
  });

  it("copies nothing without a Core", async () => {
    const { result } = await renderHookWithConsole(() => ({
      copy: Link.useCopyToClipboard(),
      notifications: Status.useNotifications(),
    }));
    act(() => result.current.copy({ core: undefined, name: "My Range" }));
    await waitFor(() =>
      expect(
        result.current.notifications.statuses.map(({ variant, name, message }) => ({
          variant,
          name,
          message,
        })),
      ).toEqual([
        { variant: "error", name: "My Range", message: "Failed to copy link" },
      ]),
    );
    expect(writeText).not.toHaveBeenCalled();
  });
});

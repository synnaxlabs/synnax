// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  type connection,
  resource,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { act, render } from "@testing-library/react";
import { useLayoutEffect } from "react";
import { describe, expect, it, vi } from "vitest";

import { Channel } from "@/channel";
import { Status } from "@/status";
import { status } from "@/status/aether";
import { Synnax } from "@/synnax";
import { synnax } from "@/synnax/aether";
import { createAetherProvider } from "@/testutil";

type Handle = ReturnType<Client["forPluto"]["inspectChannel"]>;
type Result = Exclude<Handle["current"], Error | undefined>;

const target: channel.Use = {
  id: { type: "calculation", key: "8" },
  direction: "read",
  points: [],
};

const used = (name: string, use = target): Result => ({
  key: 1,
  variant: "used",
  rows: [
    {
      resource: resource.resourceZ.parse({ id: use.id, name }),
      direction: use.direction,
    },
  ],
});

const createVisit = (key: channel.Key, notify: () => void) => {
  let current: Handle["current"];
  const publish = (value: Handle["current"]) => {
    current = value;
    notify();
  };
  const refresh = vi.fn<Handle["refresh"]>();
  return {
    key,
    get current() {
      return current;
    },
    publish,
    refresh,
    reply: (next: Result | undefined) =>
      refresh.mockImplementationOnce(async () => {
        publish(next);
        return next;
      }),
    close: vi.fn(),
  };
};

const inspectChannel = vi.hoisted(() => vi.fn<typeof createVisit>());

vi.mock("@synnaxlabs/client", async (importOriginal) => {
  const actual = await importOriginal<{ connection: typeof connection }>();
  class PageClient {
    connection = {
      status: actual.connection.DEFAULT_STATUS,
      onChange: () => () => {},
    };
    forPluto = { inspectChannel };
    close = async () => {};
  }
  return { ...actual, Synnax: PageClient };
});

const AetherProvider = createAetherProvider({
  ...synnax.REGISTRY,
  ...status.REGISTRY,
});

const mount = () => {
  inspectChannel.mockReset().mockImplementation(createVisit);
  const seen = vi.fn<(value: ReturnType<typeof Channel.useInspector>) => void>();
  const Probe = ({ id, selected }: { id: channel.Key; selected: () => boolean }) => {
    const value = Channel.useInspector(id, selected);
    useLayoutEffect(() => seen(value));
    return null;
  };
  const page = (id = 1, host = "first.invalid", selected = () => true) => (
    <AetherProvider>
      <Status.Aggregator log={() => {}}>
        <Synnax.Provider connParams={{ host, port: 1234 }}>
          <Probe id={id} selected={selected} />
        </Synnax.Provider>
      </Status.Aggregator>
    </AetherProvider>
  );
  const { rerender, unmount } = render(page());
  return {
    get inspector() {
      const value = seen.mock.lastCall?.[0];
      assertDefined(value);
      return value;
    },
    get visit() {
      const result = inspectChannel.mock.results.at(-1);
      if (result?.type !== "return") throw new Error("Expected an open visit");
      return result.value;
    },
    show: (...args: Parameters<typeof page>) => rerender(page(...args)),
    unmount,
  };
};

describe("Channel.useInspector", () => {
  it("should retry a failed read and ignore actions from an old snapshot", async () => {
    const view = mount();
    const { visit } = view;
    expect(view.inspector.current).toBeUndefined();
    const error = new Error("Read failed");
    act(() => visit.publish(error));
    const failed = view.inspector;
    expect(failed.current).toBe(error);
    const dispatch = vi.fn();
    await failed.activate(target, dispatch);
    expect(visit.refresh).not.toHaveBeenCalled();
    visit.reply(undefined);
    act(() => failed.refresh());
    expect(view.inspector.current).toBeUndefined();
    const next = used("Pump");
    act(() => visit.publish(next));
    expect(view.inspector.current).toBe(next);
    failed.refresh();
    expect(visit.refresh).toHaveBeenCalledExactlyOnceWith();
    expect(dispatch).not.toHaveBeenCalled();
  });

  it("should focus before dispatching the refreshed record and output", async () => {
    const view = mount();
    const { visit } = view;
    act(() => visit.publish(used("Pump")));
    const next = { ...used("Flow"), output: 23 };
    visit.reply(next);
    const focus = vi.fn();
    const dispatch = vi.fn();
    await act(() => view.inspector.activate(target, dispatch, focus));
    expect(visit.refresh).toHaveBeenCalledExactlyOnceWith(target);
    expect(focus).toHaveBeenCalledBefore(dispatch);
    expect(dispatch).toHaveBeenCalledExactlyOnceWith(next.rows[0].resource, 23);
  });

  it.each<[string, Result | undefined]>([
    ["revoked result", undefined],
    ["different channel", { ...used("Pump"), key: 2 }],
    ["removed use", { key: 1, variant: "unused", rows: [] }],
    ["different direction", used("Pump", { ...target, direction: "write" })],
    ["different type", used("Pump", { ...target, id: { type: "task", key: "8" } })],
    [
      "different key",
      used("Pump", { ...target, id: { type: "calculation", key: "9" } }),
    ],
  ])("should skip focus and dispatch after a %s", async (_, next) => {
    const view = mount();
    const { visit } = view;
    act(() => visit.publish(used("Pump")));
    visit.reply(next);
    const focus = vi.fn();
    const dispatch = vi.fn();
    await act(() => view.inspector.activate(target, dispatch, focus));
    expect(visit.refresh).toHaveBeenCalledExactlyOnceWith(target);
    expect(focus).not.toHaveBeenCalled();
    expect(dispatch).not.toHaveBeenCalled();
  });

  it.each(["selection", "snapshot"])(
    "should recheck the %s after focus",
    async (change) => {
      const view = mount();
      const { visit } = view;
      const next = used("Flow");
      act(() => visit.publish(used("Pump")));
      visit.reply(next);
      const selected = vi.fn(() => true);
      view.show(1, "first.invalid", selected);
      const focus = vi.fn(() => {
        if (change === "selection") selected.mockReturnValue(false);
        else visit.publish({ ...next });
      });
      const dispatch = vi.fn();
      await act(() => view.inspector.activate(target, dispatch, focus));
      expect(focus).toHaveBeenCalledOnce();
      expect(dispatch).not.toHaveBeenCalled();
    },
  );

  it.each(["changing channels", "changing clients", "unmounting"])(
    "should discard a held reply after %s",
    async (change) => {
      const view = mount();
      const { visit } = view;
      const row = used("Pump");
      act(() => visit.publish(row));
      const pending = Promise.withResolvers<Result>();
      visit.refresh.mockReturnValueOnce(pending.promise);
      const dispatch = vi.fn();
      const opening = view.inspector.activate(target, dispatch);
      expect(visit.refresh).toHaveBeenCalledExactlyOnceWith(target);
      if (change === "unmounting") view.unmount();
      else if (change === "changing clients") view.show(1, "second.invalid");
      else view.show(2);
      expect(visit.close).toHaveBeenCalledOnce();
      if (change !== "unmounting") {
        expect(view.visit.key).toBe(change === "changing clients" ? 1 : 2);
        expect(view.inspector.current).toBeUndefined();
        const replacement = { ...used("Flow"), key: view.visit.key };
        act(() => view.visit.publish(replacement));
        act(() => visit.publish(row));
        expect(view.inspector.current).toBe(replacement);
      }
      pending.resolve(row);
      await opening;
      expect(dispatch).not.toHaveBeenCalled();
    },
  );
});

// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, type Synnax as Client } from "@synnaxlabs/client";
import {
  createEmptyRole,
  createTestClient,
  createTestUser,
  TEST_CREDENTIALS,
  testCoreAddress,
} from "@synnaxlabs/client/testutil";
import { Synnax } from "@synnaxlabs/pluto";
import { id } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { useSelector } from "react-redux";
import { beforeEach, describe, expect, it } from "vitest";

import { Session } from "@/session";
import { createSessionConsoleWrapper, renderHookWithConsole } from "@/testutil";

const useProbe = () => ({
  dispatch: Session.useDispatch(),
  selected: useSelector(Session.Core.selectSelectedKey),
  modals: Session.Modals.useStore("context-spec"),
});

describe("Session.Context", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it("provides a live redux store and modals context to children", async () => {
    const { result } = renderHook(useProbe, { wrapper: Session.Context });

    await waitFor(() => {
      if (result.current == null) throw new Error("store has not resolved yet");
    });
    expect(result.current.modals).toBeDefined();
    expect(result.current.selected).toBeUndefined();

    act(() => {
      result.current.dispatch(Session.Core.select("LOCAL"));
    });
    expect(result.current.selected).toBe("LOCAL");
  });
});

const CORE_KEY = "local";

interface Credentials {
  username: string;
  password: string;
}

const ROOT: Credentials = TEST_CREDENTIALS;

const createCoreState = ({
  username,
  password,
}: Credentials): Session.Core.SliceState => ({
  ...Session.Core.ZERO_SLICE_STATE,
  cores: {
    [CORE_KEY]: {
      key: CORE_KEY,
      name: "Local",
      ...testCoreAddress(),
      username,
      password,
      insecure: true,
      cnsa2: false,
    },
  },
  order: [CORE_KEY],
  selected: CORE_KEY,
});

/**
 * Renders useSettled against a live Core under the real synchronizers and
 * waits for the workspace to settle. The settled result is the positive control that
 * unsettling assertions measure against. clients holds every client the hook saw.
 */
const renderSettled = async (credentials: Credentials = ROOT) => {
  const { wrapper: Console, store } = await createSessionConsoleWrapper({
    client: null,
    preloadedState: { [Session.Core.SLICE_NAME]: createCoreState(credentials) },
  });
  const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
    <Console>
      <Session.SettledProvider>{children}</Session.SettledProvider>
    </Console>
  );
  Wrapper.displayName = "SettledWrapper";
  const clients = new Set<Client>();
  const { result } = renderHook(
    () => {
      const client = Synnax.use();
      if (client != null) clients.add(client);
      return Session.useSettled();
    },
    { wrapper: Wrapper },
  );
  await waitFor(() => {
    if (!result.current) throw new Error("workspace never settled");
  });
  return { result, store, clients };
};

/** Creates a user that may do anything but stream changes, which the framer gates. */
const createStreamlessUser = async (): Promise<Credentials> => {
  const root = createTestClient();
  const role = await createEmptyRole(root);
  await root.access.policies.create({
    name: `all but streams ${id.create()}`,
    role: role.key,
    objects: resource.TYPES.filter((type) => type !== "framer").map((type) => ({
      type,
      key: "",
    })),
    actions: ["create", "delete", "retrieve", "update"],
  });
  const { username, password } = await createTestUser(root, { role: role.key });
  await root.close();
  return { username, password };
};

describe("Session.useSettled", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it("should report settled when there is no client to verify against", async () => {
    const { result } = await renderHookWithConsole(() => Session.useSettled());
    expect(result.current).toBe(true);
  });

  it("should keep its client when it caches the cluster key", async () => {
    const { store, clients } = await renderSettled();
    expect(clients.size).toBe(1);
    const [client] = clients;
    expect(Session.Core.selectClusterKey(store.getState())).toBe(
      client.connection.status.details.clusterKey,
    );
  });

  it("should settle when the Core denies the stream of changes", async () => {
    const { clients } = await renderSettled(await createStreamlessUser());
    const [client] = [...clients];
    expect(client.connection.status.details.streamDenied).toBe(true);
    expect(client.connection.status.details.epoch).toEqual(0);
  });

  it("should unsettle while a partition swap is in flight", async () => {
    const { result, store } = await renderSettled();
    act(() => {
      store.dispatch(Session.Persist.beginSwap());
    });
    expect(result.current).toBe(false);
    act(() => {
      store.dispatch(Session.Persist.endSwap());
    });
    expect(result.current).toBe(true);
  });
});

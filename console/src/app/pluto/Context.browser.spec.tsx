// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { Status } from "@synnaxlabs/lyra/status";
import { act, fireEvent, render, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import type { Runtime } from "@/session/runtime";

const mocks = vi.hoisted(
  (): { engine: "web" | "tauri"; tlsProxyError?: Runtime.TLSProxyError } => ({
    engine: "web",
  }),
);

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Pluto } from "@/app/pluto";
import { Session } from "@/session";
import { createCore } from "@/session/core/testutil";
import {
  CaptureStatuses,
  createConsoleWrapper,
  type TestStore,
  TLS_PROXY_DESCRIPTION,
  TLS_PROXY_ERROR,
} from "@/testutil";

const Undo = ({ onRun }: { onRun: () => void }): null => {
  Shortcut.useCommand(Shortcut.UNDO_COMMAND, onRun);
  return null;
};

const renderContext = async (): Promise<{ onRun: () => void; store: TestStore }> => {
  const onRun = vi.fn();
  const { wrapper, store } = await createConsoleWrapper({ client: null });
  render(
    <Pluto.Context>
      <Undo onRun={onRun} />
    </Pluto.Context>,
    { wrapper },
  );
  return { onRun, store };
};

const setUndoKeys = (store: TestStore, keys: string[]): void => {
  act(() => {
    store.dispatch(Session.Shortcut.setKeys({ command: Shortcut.UNDO_COMMAND, keys }));
  });
};

// The context reads the OS of the host, so the keys have no Mod.
const press = (init: KeyboardEventInit): void => {
  act(() => {
    fireEvent.keyDown(document.body, init);
    fireEvent.keyUp(document.body, init);
  });
};

describe("Pluto.Context", () => {
  it("should run a command on the keys a person set for it", async () => {
    const { onRun, store } = await renderContext();
    setUndoKeys(store, ["Alt+F2"]);
    press({ key: "F2", code: "F2", altKey: true });
    expect(onRun).toHaveBeenCalledTimes(1);
  });

  it("should run no single key while single-key shortcuts are off", async () => {
    const { onRun, store } = await renderContext();
    setUndoKeys(store, ["R"]);
    press({ key: "r", code: "KeyR" });
    expect(onRun).toHaveBeenCalledTimes(1);
    act(() => {
      store.dispatch(Session.Shortcut.setSingleKeysDisabled(true));
    });
    press({ key: "r", code: "KeyR" });
    expect(onRun).toHaveBeenCalledTimes(1);
  });

  describe("a Core that the Console cannot reach", () => {
    // Nothing listens on this port.
    const DEAD = {
      host: "localhost",
      port: 9098,
      insecure: false,
      username: "synnax",
      password: "seldon",
    };

    // The vis worker is not built here, and a failed load would replace the page with
    // an error. The connection runs on the page.
    const EMPTY_WORKER_URL = URL.createObjectURL(
      new Blob([], { type: "text/javascript" }),
    );

    const connectTo = async (
      props: Partial<Session.Core.Core>,
    ): Promise<() => Status.NotificationSpec[]> => {
      // The client logs each failed try to open a stream.
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      onTestFinished(() => warn.mockRestore());
      const core = createCore("Dead", { ...DEAD, ...props });
      let statuses: Status.NotificationSpec[] = [];
      const { wrapper } = await createConsoleWrapper({
        client: null,
        preloadedState: {
          [Session.Core.SLICE_NAME]: {
            ...Session.Core.ZERO_SLICE_STATE,
            cores: { [core.key]: core },
            order: [core.key],
            selected: core.key,
          },
        },
      });
      // The client changes its status right after the first render.
      await act(async () => {
        render(
          <Pluto.Context workerURL={EMPTY_WORKER_URL}>
            <CaptureStatuses onStatuses={(next) => (statuses = next)} />
          </Pluto.Context>,
          { wrapper },
        );
      });
      return () => statuses.filter(({ variant }) => variant === "error");
    };

    // The client gives up on a Core after four checks with a growing wait between them.
    const waitForFailure = async (
      failures: () => Status.NotificationSpec[],
    ): Promise<void> =>
      await waitFor(() => expect(failures()).toHaveLength(1), { timeout: 12000 });

    const failProxy = (): void => {
      mocks.tlsProxyError = TLS_PROXY_ERROR;
      onTestFinished(() => {
        mocks.tlsProxyError = undefined;
      });
    };

    it("should name the TLS proxy as the cause when it did not start", async () => {
      failProxy();
      const failures = await connectTo({ cnsa2: true });
      await waitForFailure(failures);
      expect(failures()[0]).toMatchObject({
        message: "CNSA 2.0 proxy not running",
        description: TLS_PROXY_DESCRIPTION,
      });
    });

    it("should not blame the proxy for a Core that needs none", async () => {
      failProxy();
      const failures = await connectTo({});
      await waitForFailure(failures);
      expect(failures()[0]).toMatchObject({ message: "Cannot reach Core" });
    });
  });
});

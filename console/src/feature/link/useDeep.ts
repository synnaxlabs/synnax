// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, type Synnax as Client } from "@synnaxlabs/client";
import { Drift } from "@synnaxlabs/drift";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { strings, sync, TimeSpan } from "@synnaxlabs/x";
import { useLayoutEffect, useRef } from "react";

import { Link } from "@/platform/link";
import { Panel } from "@/platform/panel";
import { Session } from "@/session";

const INCORRECT_FORMAT_ERROR_MESSAGE =
  "A link must name a cluster or a resource type and key.";

const SETTLE_TIMEOUT = TimeSpan.seconds(30);

// A link outlives the renders that turn its preconditions true, so callers park here
// and an effect releases them when met transitions. A timeout rejects parked calls.
const useWaitFor = (
  met: boolean,
  timeout?: TimeSpan,
  timeoutMessage?: string,
): (() => Promise<void>) => {
  const metRef = useRef(met);
  const waitersRef = useRef<(() => void)[]>([]);
  useLayoutEffect(() => {
    metRef.current = met;
    if (!met) return;
    waitersRef.current.forEach((resolve) => resolve());
    waitersRef.current = [];
  }, [met]);
  return async (): Promise<void> => {
    if (metRef.current) return;
    let release: (() => void) | undefined;
    const released = new Promise<void>((resolve) => {
      release = resolve;
      waitersRef.current.push(resolve);
    });
    if (timeout == null) return await released;
    // A release clears every waiter, so only a timeout removes its own.
    await sync.withTimeout(released, timeout, () => {
      waitersRef.current = waitersRef.current.filter((w) => w !== release);
      return new Error(timeoutMessage);
    });
  };
};

export const useDeep = (
  connect: Link.Connect,
  handlers: Record<string, Link.Handler>,
  deps: Link.Deps,
): void => {
  const handleError = Status.useAsyncErrorHandler();
  const dispatch = Session.useDispatch();
  const store = Session.useStore();
  const awaitSettled = useWaitFor(
    Session.useSettled(),
    SETTLE_TIMEOUT,
    "Timed out waiting for the workspace to settle.",
  );
  const waitProject = useWaitFor(Session.Project.useSelectIsAnySelected());
  const awaitProject = async (): Promise<void> => {
    dispatch(Session.Link.beginProjectWait());
    await waitProject();
    dispatch(Session.Link.endProjectWait());
  };
  const awaitPanel = useWaitFor(Session.Panel.useSelectSelected() != null);
  const client = Synnax.use();
  const { authenticated } = Synnax.useConnectionStatus().details;
  // A client exists before a login succeeds, so only an authenticated one counts.
  const awaitLogin = useWaitFor(client != null && authenticated);
  // A parked link outlives the handlers and client of the render that received it.
  // Synced refs resolve both at invoke time.
  const handlersRef = useSyncedRef(handlers);
  const clientRef = useSyncedRef(client);
  const openTabRef = useSyncedRef(Panel.useOpenTab());
  const urlHandler = async (urls: string[]) =>
    await handleError(
      async () => {
        dispatch(Drift.focusWindow({}));

        const target = urls.length === 0 ? null : Link.parse(urls[0]);
        if (target == null) throw new Error(INCORRECT_FORMAT_ERROR_MESSAGE);

        // A web link names no cluster: it opens on the page's Core once logged in.
        let connected: Client | null = null;
        if (target.clusterKey != null) connected = await connect(target.clusterKey);
        else await awaitLogin();
        if (target.resource == null) return;
        const coreKey = Session.Core.selectSelectedKey(store.getState());

        // A link opens only into a ready workspace.
        await awaitSettled();
        await awaitProject();
        await awaitPanel();
        // The workspace fills the panel cache lazily, so a selection the synchronizers
        // repaired can stay cold. Retrieve it before placement.
        const panelKey = Session.Panel.selectSelected(store.getState());
        if (panelKey != null) await clientRef.current?.panels.retrieve(panelKey);
        // A later link that switched Cores supersedes this one. The handler would run
        // against the new Core's session, so drop it.
        if (Session.Core.selectSelectedKey(store.getState()) !== coreKey) return;

        const active = clientRef.current ?? connected;
        if (active == null) throw new Error("Lost the connection to the Core.");
        const { core } = target;
        // A key names a record of one Core only, so a missing link never falls back to
        // this Core.
        if (core != null && core !== active.connection.status.details.clusterKey) {
          const { records } = await active.links
            .watch({ includeStatus: true })
            .retrieve();
          if (!records.some(({ status }) => status?.details.cluster === core))
            throw new Error(
              "The item is on another Core, and this Core has no link to it.",
            );
          openTabRef.current({
            variant: "resource",
            resource: resource.idZ.parse(target.resource),
            core,
          });
          return;
        }

        const { type, key: resourceKey } = target.resource;
        const handle = handlersRef.current[type];
        if (handle == null)
          throw new Error(`Resource type "${type}" is unknown to Synnax.`);
        await handle({ client: active, key: resourceKey });
      },
      {
        message: urls.length > 1 ? "Failed to open links" : "Failed to open link",
        name: strings.naturalLanguageJoin(urls),
      },
    );

  Link.useReceive(urlHandler, deps);
};

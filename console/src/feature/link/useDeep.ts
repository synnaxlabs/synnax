// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Drift } from "@synnaxlabs/drift";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { strings, TimeSpan } from "@synnaxlabs/x";

import { Link } from "@/platform/link";
import { Session } from "@/session";

const INCORRECT_FORMAT_ERROR_MESSAGE =
  "A link must name a cluster, and may name a resource type and key in it.";

const SETTLE_TIMEOUT = TimeSpan.seconds(30);

export const useDeep = (
  connect: Link.Connect,
  handlers: Record<string, Link.Handler>,
  deps: Link.Deps = Link.DEFAULT_DEPS,
): void => {
  const handleError = Status.useAsyncErrorHandler();
  const dispatch = Session.useDispatch();
  const store = Session.useStore();
  const awaitSettled = Link.useWaitFor(
    Session.useSettled(),
    SETTLE_TIMEOUT,
    "Timed out waiting for the workspace to settle.",
  );
  const waitProject = Link.useWaitFor(Session.Project.useSelectIsAnySelected());
  const awaitProject = async (): Promise<void> => {
    dispatch(Session.Link.beginProjectWait());
    await waitProject();
    dispatch(Session.Link.endProjectWait());
  };
  const awaitPanel = Link.useWaitFor(Session.Panel.useSelectSelected() != null);
  // A parked link outlives the handlers and client of the render that received it.
  // Synced refs resolve both at invoke time.
  const handlersRef = useSyncedRef(handlers);
  const clientRef = useSyncedRef(Synnax.use());
  const urlHandler = async (urls: string[]) =>
    await handleError(
      async () => {
        dispatch(Drift.focusWindow({}));

        const target = urls.length === 0 ? null : Link.parse(urls[0]);
        if (target == null) throw new Error(INCORRECT_FORMAT_ERROR_MESSAGE);

        const client = await connect(target.clusterKey);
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

        const { type: resource, key: resourceKey } = target.resource;
        const handle = handlersRef.current[resource];
        if (handle == null)
          throw new Error(`Resource type "${resource}" is unknown to Synnax.`);
        await handle({ client: clientRef.current ?? client, key: resourceKey });
      },
      {
        message: urls.length > 1 ? "Failed to open links" : "Failed to open link",
        name: strings.naturalLanguageJoin(urls),
      },
    );

  Link.useReceive(urlHandler, deps);
};

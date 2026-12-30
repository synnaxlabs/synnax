// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { panel } from "@synnaxlabs/client";
import { Drift } from "@synnaxlabs/drift";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";

import { useOpenTab } from "@/platform/panel/useOpenTab";
import { Session } from "@/session";

/**
 * Opens the resource that waits on a change of project, once the window shows a panel
 * of that project. Mount it once, in the primary window, above the guards that unmount
 * the workspace while a project loads.
 */
export const useOpenPending = (): void => {
  const client = Synnax.useWindow();
  const dispatch = Session.useDispatch();
  const openTab = useOpenTab();
  const handleError = Status.useErrorHandler();
  const pending = Session.Link.useSelectPending();
  const project = Session.Project.useSelectOptionalSelected();
  const selected = Session.Panel.useSelectSelected();
  const settled = Session.useSettled();
  const ready = pending != null && settled && project === pending.project;
  useAsyncEffect(
    async (signal) => {
      if (!ready || client == null) return;
      let records: panel.Panel[];
      try {
        const { key: user } = await client.users.current.retrieve();
        const visible = await client.panels
          .watch({ where: panel.visibleTo(pending.project, user) })
          .retrieve();
        records = visible.records;
      } catch (e) {
        if (signal.aborted) return;
        dispatch(Session.Link.clearPending());
        handleError(e, "Failed to open resource");
        return;
      }
      if (signal.aborted) return;
      // The session still shows a panel of the old project, or has not selected one of
      // the new project yet. When it does, this effect starts again.
      const shown = records.some(({ key }) => key === selected);
      if (!shown && (selected != null || records.length > 0)) return;
      dispatch(Session.Link.clearPending());
      // The click can come from another window, which closes with the old project.
      dispatch(Drift.setWindowMinimized({ value: false }));
      dispatch(Drift.focusWindow({}));
      openTab({ variant: "resource", resource: pending.resource });
      // The change of project already changed the page, so the tab needs no flash.
      dispatch(Session.Panel.endFlash({}));
    },
    [client, pending, ready, selected],
  );
};

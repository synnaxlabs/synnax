// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/App.css";
import "@synnaxlabs/lyra/dist/base.css";

import { Fragment, type ReactElement } from "react";

import { Analytics } from "@/app/analytics";
import { Haul } from "@/app/haul";
import { Panel } from "@/app/panel";
import { Pluto } from "@/app/pluto";
import { Task } from "@/app/task";
import { Tree } from "@/app/tree";
import { Vis } from "@/app/vis";
import { Window } from "@/app/window";
import { CoreLink } from "@/feature/core-link";
import { Embedded } from "@/feature/embedded";
import { Core } from "@/platform/core";
import { CoreScope } from "@/platform/core-scope";
import { Errors } from "@/platform/errors";
import { FileBrowser } from "@/platform/file-browser";
import { Portal } from "@/platform/portal";
import { Runtime } from "@/platform/runtime";
import { Session } from "@/session";

export interface AppProps
  extends Pick<Pluto.ContextProps, "workerURL">, Pick<Session.ContextProps, "invite"> {}

const SideEffect = (): null => {
  Haul.useBlockDefaultDropBehavior();
  Runtime.useExternalLinkHandler();
  return null;
};

const BuildContext = DESKTOP ? Embedded.Provider : Fragment;

const AnalyticsProvider = DESKTOP ? Analytics.Provider : Fragment;

const BEFORE_CLOSE = DESKTOP ? Embedded.beforeClose : undefined;

// `VITE_PORTAL_URL` points a development build at a local portal or a preview
// deployment.
const PORTAL = new Portal.Client({
  url: import.meta.env.VITE_PORTAL_URL ?? "https://portal.synnaxlabs.com",
  fetch: async (input, init) => await fetch(input, init),
});

export const App = ({ workerURL, invite }: AppProps): ReactElement => (
  <>
    <SideEffect />
    <Portal.Provider client={PORTAL}>
      <Errors.OverlayWithoutStore>
        <BuildContext>
          <Session.Context beforeClose={BEFORE_CLOSE} invite={invite}>
            <AnalyticsProvider>
              <Pluto.Context workerURL={workerURL}>
                {DESKTOP ? <Analytics.Watch /> : <Core.TokenKeeper />}
                <Session.SettledProvider>
                  <Errors.OverlayWithStore>
                    <FileBrowser.Provider>
                      <CoreScope.ScopeContext value={CoreLink.Scope}>
                        <CoreLink.Partners>
                          <Panel.Context>
                            <Tree.Context>
                              <Task.Context>
                                <Vis.Canvas>
                                  <Window.Window />
                                </Vis.Canvas>
                              </Task.Context>
                            </Tree.Context>
                          </Panel.Context>
                        </CoreLink.Partners>
                      </CoreScope.ScopeContext>
                    </FileBrowser.Provider>
                  </Errors.OverlayWithStore>
                </Session.SettledProvider>
              </Pluto.Context>
            </AnalyticsProvider>
          </Session.Context>
        </BuildContext>
      </Errors.OverlayWithoutStore>
    </Portal.Provider>
  </>
);

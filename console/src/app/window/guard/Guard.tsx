// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { PropsWithChildren, ReactElement } from "react";

import { Settings } from "@/app/settings";
import { Account } from "@/feature/account";
import { Auth } from "@/feature/auth";
import { Core } from "@/feature/core";
import { Embedded } from "@/feature/embedded";
import { License } from "@/feature/license";
import { Project } from "@/feature/project";
import { Version } from "@/feature/version";
import { Core as PlatformCore } from "@/platform/core";

const ConsoleGuard = ({ children }: PropsWithChildren): ReactElement => {
  // a provider link reloads the page, so its return opens the Settings it left
  const [settingsOpen, setSettingsOpen] = Project.useSettingsOpen(
    PlatformCore.isLinkReturn,
  );
  const openSettings = (): void => setSettingsOpen(true);
  return (
    <Auth.Guard>
      <Version.Guard location={window.location}>
        <License.Guard>
          <Auth.ConnectionGuard>
            <Project.Guard
              Settings={Settings.Splash}
              settingsOpen={settingsOpen}
              onSettingsOpenChange={setSettingsOpen}
              badge={
                <Core.Badge
                  accountItems={<Settings.AccountItems onOpen={openSettings} />}
                  coreItems={<Settings.CoreItems onOpen={openSettings} />}
                />
              }
            >
              {children}
            </Project.Guard>
          </Auth.ConnectionGuard>
        </License.Guard>
      </Version.Guard>
    </Auth.Guard>
  );
};

const DesktopGuard = ({ children }: PropsWithChildren): ReactElement => {
  const [settingsOpen, setSettingsOpen] = Project.useSettingsOpen();
  return (
    <Account.Guard>
      <Embedded.Guard>
        <Project.Guard
          Settings={Settings.Splash}
          settingsOpen={settingsOpen}
          onSettingsOpenChange={setSettingsOpen}
        >
          {children}
        </Project.Guard>
      </Embedded.Guard>
    </Account.Guard>
  );
};

/**
 * Holds the workspace back until the session has a licensed Core on the Console's minor
 * version and a project.
 */
export const Guard = DESKTOP ? DesktopGuard : ConsoleGuard;

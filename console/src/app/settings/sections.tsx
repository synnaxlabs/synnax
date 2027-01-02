// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import type { ReactElement } from "react";

import {
  ABOUT,
  API_KEYS,
  CERTIFICATES,
  DISK_SPACE,
  KEYBOARD,
  LICENSE,
  PROFILE,
  REPLICATION,
  SECRETS,
  SERVICE,
  TOPOLOGY,
  USERS,
} from "@/app/settings/items";
import { Account } from "@/feature/account";
import { Cluster } from "@/feature/cluster";
import { Core } from "@/feature/core";
import { CoreLink } from "@/feature/core-link";
import { Disk } from "@/feature/disk";
import { License } from "@/feature/license";
import { Persist } from "@/feature/persist";
import { Secret } from "@/feature/secret";
import { Theme } from "@/feature/theme";
import { User } from "@/feature/user";
import { Version } from "@/feature/version";
import type { Page } from "@/platform/page";
import { Panel } from "@/platform/panel";
import { Session } from "@/session";

const Secrets = (): ReactElement => {
  const dispatch = Session.useDispatch();
  return (
    <Secret.Secrets
      onSelectCertificate={(item) =>
        dispatch(
          Session.Nav.selectSection({
            page: "settings",
            section: CERTIFICATES.key,
            item,
          }),
        )
      }
    />
  );
};

const Certificates = (): ReactElement => {
  const dispatch = Session.useDispatch();
  return (
    <Secret.Certificates
      selected={Session.Nav.useSelectItem("settings")}
      onShowSelected={() =>
        dispatch(
          Session.Nav.selectSection({
            page: "settings",
            section: CERTIFICATES.key,
          }),
        )
      }
    />
  );
};

const About = (): ReactElement => (
  <>
    <Core.Settings />
    <CoreLink.Cores />
    <Version.Settings />
  </>
);

const CONSOLE: Page.Section[] = [
  {
    key: "appearance",
    name: "Appearance",
    icon: <Icon.DarkMode />,
    Content: Theme.Settings,
  },
  {
    ...KEYBOARD,
    // The page lists every command of the Console, so it loads only when opened.
    Content: Panel.lazyComponent(
      async () => ({ Keyboard: (await import("@/app/command")).Command.Keyboard }),
      "Keyboard",
    ),
  },
  {
    key: "storage",
    name: "Storage",
    icon: <Icon.Database />,
    Content: Persist.Settings,
  },
];

// An embedded Core has one user, so its account is the Synnax account that the machine
// signs in with.
const ACCOUNT: Page.Group = {
  key: "account",
  name: "Account",
  sections: Session.Runtime.CORE_EMBEDDED
    ? [
        {
          key: "usage_data",
          name: "Usage data",
          icon: <Icon.UsageData />,
          Content: Account.UsageDataSettings,
        },
      ]
    : [
        { ...PROFILE, Content: User.ProfileSettings },
        { ...API_KEYS, Content: User.KeySettings },
      ],
};

export const GROUPS: Page.Group[] = [
  ACCOUNT,
  { key: "console", name: "Console", sections: CONSOLE },
  {
    key: "cluster",
    name: "Cluster",
    sections: [
      {
        ...TOPOLOGY,
        Content: Cluster.Topology,
        Actions: Cluster.TopologyActions,
        fills: true,
      },
      { ...REPLICATION, Content: Cluster.Replication.Policies },
    ],
  },
  {
    key: "core",
    name: "Core",
    sections: [
      { ...ABOUT, Content: About },
      { ...SERVICE, Content: Core.Service },
      { ...DISK_SPACE, Content: Disk.Settings },
      ...(Session.Runtime.CORE_EMBEDDED ? [] : [{ ...USERS, Content: User.Members }]),
      { ...SECRETS, Content: Secrets },
      { ...CERTIFICATES, Content: Certificates },
      { ...LICENSE, Content: License.Info },
    ],
  },
];

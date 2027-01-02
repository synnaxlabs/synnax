// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  certificate,
  framer,
  installation,
  license,
  link,
  replication,
  secret,
  user,
} from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Installation } from "@synnaxlabs/pluto";

import {
  DISK_SPACE_SECTION,
  KEYBOARD_SECTION,
  LICENSE_SECTION,
  SERVICE_SECTION,
} from "@/app/settings/tab";
import type { Page } from "@/platform/page";

/** A section without its content, so a menu can name it before Settings loads. */
export interface Item extends Omit<Page.Section, "Content"> {}

export const PROFILE: Item = { key: "profile", name: "Profile", icon: <Icon.User /> };

export const API_KEYS: Item = {
  key: "api_keys",
  name: "API keys",
  icon: <Icon.APIKey />,
};

export const KEYBOARD: Item = {
  key: KEYBOARD_SECTION,
  name: "Keyboard shortcuts",
  icon: <Icon.Keyboard.Command />,
};

export const ABOUT: Item = { key: "about", name: "About", icon: <Icon.About /> };

// Only an administrator sees the service of the Core, and only when there is one.
const useServiceVisible = (): boolean => {
  const granted = Access.useUpdateGranted(installation.RESOURCE_ID);
  return Installation.useResult(granted ? {} : null).data != null;
};

export const SERVICE: Item = {
  key: SERVICE_SECTION,
  name: "Core",
  icon: <Icon.Core />,
  useVisible: useServiceVisible,
};

/** Reports whether the user can see how much space the samples use. */
export const useDiskSpaceVisible = (): boolean =>
  Access.useRetrieveGranted(framer.TYPE_RESOURCE_ID);

export const DISK_SPACE: Item = {
  key: DISK_SPACE_SECTION,
  name: "Disk space",
  icon: <Icon.Database />,
  useVisible: useDiskSpaceVisible,
};

export const USERS: Item = {
  key: "users",
  name: "Users",
  icon: <Icon.User />,
  useVisible: () => Access.useUpdateGranted(user.TYPE_RESOURCE_ID),
};

export const SECRETS: Item = {
  key: "secrets",
  name: "Secrets",
  icon: <Icon.Secret />,
  useVisible: () => Access.useRetrieveGranted(secret.TYPE_RESOURCE_ID),
};

export const CERTIFICATES: Item = {
  key: "certificates",
  name: "Certificates",
  icon: <Icon.Certificate />,
  useVisible: () => Access.useRetrieveGranted(certificate.TYPE_RESOURCE_ID),
};

export const LICENSE: Item = {
  key: LICENSE_SECTION,
  name: "License",
  icon: <Icon.License />,
  useVisible: () => Access.useRetrieveGranted(license.RESOURCE_ID),
};

export const TOPOLOGY: Item = {
  key: "topology",
  name: "Topology",
  icon: <Icon.Topology />,
  useVisible: () => Access.useRetrieveGranted(link.TYPE_RESOURCE_ID),
};

/** The policies that say what each Core keeps a copy of. */
export const REPLICATION: Item = {
  key: "replication",
  name: "Replication",
  icon: <Icon.Sync />,
  useVisible: () =>
    Access.useRetrieveGranted([
      link.TYPE_RESOURCE_ID,
      replication.policy.TYPE_RESOURCE_ID,
    ]),
};

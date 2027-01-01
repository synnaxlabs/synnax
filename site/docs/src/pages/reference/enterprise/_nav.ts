// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Nav } from "@/components/nav";

export const ENTERPRISE_NAV: Nav.PageNavNode = {
  key: "enterprise",
  name: "Enterprise",
  edition: "enterprise",
  children: [
    {
      href: "/reference/enterprise",
      name: "Set up Enterprise",
    },
    {
      href: "/reference/enterprise/requirements",
      name: "Requirements",
    },
    {
      href: "/reference/enterprise/console",
      name: "Connect the Console",
    },
    {
      href: "/reference/enterprise/license",
      name: "Activate a license",
    },
    {
      href: "/reference/enterprise/upgrade",
      name: "Upgrade",
    },
    {
      key: "tls",
      name: "TLS",
      children: [
        {
          href: "/reference/enterprise/tls",
          name: "Set up TLS",
        },
        {
          href: "/reference/enterprise/certificates",
          name: "Install certificates",
        },
        {
          href: "/reference/enterprise/listeners",
          name: "Serve multiple listeners",
        },
        {
          href: "/reference/enterprise/cryptography",
          name: "Cryptography",
        },
      ],
    },
    {
      href: "/reference/enterprise/users",
      name: "Users",
    },
    {
      href: "/reference/enterprise/service",
      name: "Run as a service",
    },
    {
      href: "/reference/enterprise/git",
      name: "Connect a Git repository",
    },
    {
      href: "/reference/enterprise/production-checklist",
      name: "Production checklist",
    },
    {
      key: "driver",
      name: "Standalone Driver",
      children: [
        {
          href: "/reference/enterprise/driver/install",
          name: "Install",
        },
        {
          href: "/reference/enterprise/driver/configuration",
          name: "Configuration",
        },
        {
          href: "/reference/enterprise/driver/container",
          name: "Run in a container",
        },
        {
          href: "/reference/enterprise/driver/core-outages",
          name: "Core outages",
        },
        {
          href: "/reference/enterprise/driver/cli-reference",
          name: "CLI reference",
        },
      ],
    },
    {
      key: "linked-cores",
      name: "Linked Cores",
      children: [
        {
          href: "/reference/enterprise/linked-cores",
          name: "Overview",
        },
        {
          href: "/reference/enterprise/linked-cores/connect",
          name: "Link a Core",
        },
        {
          href: "/reference/enterprise/linked-cores/network",
          name: "Links and network",
        },
        {
          href: "/reference/enterprise/linked-cores/copy-data",
          name: "Copy data to another Core",
        },
        {
          href: "/reference/enterprise/linked-cores/rebuild",
          name: "Bring back a lost Core",
        },
        {
          href: "/reference/enterprise/linked-cores/update",
          name: "Update linked Cores",
        },
      ],
    },
    {
      href: "/reference/enterprise/cli-reference",
      name: "CLI reference",
    },
    {
      href: "/reference/enterprise/troubleshooting",
      name: "Troubleshooting",
    },
  ],
};

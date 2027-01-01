// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { APIRoute } from "astro";

import { POSTS } from "@/util/posts";

export const prerender = true;

const INTRO = `# Synnax

> Synnax is mission control and data review for hardware operations: one platform for
> real-time data acquisition, hardware control, visualization, and analysis.

Synnax has a Core (a time-series database and server), the Console (a desktop app for
live plots, schematics, and tables), the Driver (data acquisition and control for
National Instruments, LabJack, EtherCAT, and HTTP devices, and OPC UA and Modbus
servers), Arc (a reactive language for control sequences, alarms, and calculated
channels), and Python and TypeScript client libraries. Synnax Labs is backed by Y
Combinator.

Synnax Desktop is free for any use, including commercial use, up to 50 channels. It
runs on macOS (Apple silicon) and Windows, and includes a Console, a Core, and a Driver
in one app.

## Docs

- [Docs index](https://docs.synnaxlabs.com/llms.txt): Every docs page, with a Markdown link and a summary.
- [Get started](https://docs.synnaxlabs.com/reference.md): What Synnax is and where to start.
- [Install Synnax Desktop](https://docs.synnaxlabs.com/reference/get-started/install-desktop.md): Download the free desktop app for macOS and Windows.
- [Set up Synnax Enterprise](https://docs.synnaxlabs.com/reference/enterprise.md): Install a Core for a team and connect a Console.

## Company

- [Company](https://www.synnaxlabs.com/company): The team behind Synnax.
- [Contact](https://www.synnaxlabs.com/contact): Talk to an engineer, or ask for pricing.
- [Sponsorships](https://www.synnaxlabs.com/sponsorships): Free licenses for student engineering teams.`;

/** Serves the index of the website for LLMs, as specified at https://llmstxt.org. */
export const GET: APIRoute = ({ site }) => {
  const posts = POSTS.map(({ route, title, description }) => {
    const { href } = new URL(`${route}.md`, site);
    return `- [${title}](${href}): ${description}`;
  });
  return new Response(`${INTRO}\n\n## Blog\n\n${posts.join("\n")}\n`, {
    headers: { "Content-Type": "text/plain; charset=utf-8" },
  });
};

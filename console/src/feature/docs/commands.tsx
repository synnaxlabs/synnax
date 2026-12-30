// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { Command } from "@/platform/command";
import { Docs } from "@/platform/docs";

const ReadCommand = Command.create({
  key: "docs_read",
  name: "Read documentation",
  aliases: ["help", "manual", "guide"],
  icon: <Icon.QuestionMark />,
  useOnSelect: Docs.useOpen,
});

export const COMMANDS = [ReadCommand];

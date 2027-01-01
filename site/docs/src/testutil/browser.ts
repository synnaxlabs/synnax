// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";

import { setupBrowser } from "@synnaxlabs/lyra/styletest";
import { failOnConsoleOutput, reportBigInts } from "@synnaxlabs/x/testutil";

failOnConsoleOutput();
reportBigInts();
setupBrowser();
// The layout of every docs page sets this class on the root.
document.documentElement.classList.add("article-theme");

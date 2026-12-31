// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { checkUnreachable } from "../../../unreachable.mjs";

// Runs checkUnreachable in the Node.js server against the closed port in the query.
export const GET = async (req) => {
  await checkUnreachable(Number(new URL(req.url).searchParams.get("port")));
  return new Response("ok");
};

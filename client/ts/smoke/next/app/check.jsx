// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

"use client";

import { useEffect, useState } from "react";

import { checkUnreachable } from "../unreachable.mjs";

// Runs checkUnreachable in the browser against the closed port in the query string.
export const Check = () => {
  const [result, setResult] = useState("running");
  useEffect(() => {
    const port = Number(new URLSearchParams(location.search).get("port"));
    checkUnreachable(port).then(
      () => setResult("ok"),
      (err) => setResult(String(err)),
    );
  }, []);
  return <p id="client">{result}</p>;
};

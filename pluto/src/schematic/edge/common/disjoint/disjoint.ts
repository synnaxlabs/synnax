// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** Sets is a union-find over string keys. A key that no union joined is its own set. */
export class Sets {
  private readonly parent = new Map<string, string>();

  /** find returns the key that stands for the set that holds k. */
  find(k: string): string {
    const p = this.parent.get(k) ?? k;
    if (p === k) return k;
    const root = this.find(p);
    this.parent.set(k, root);
    return root;
  }

  /** union joins the sets that hold a and b. */
  union(a: string, b: string): void {
    this.parent.set(this.find(a), this.find(b));
  }
}

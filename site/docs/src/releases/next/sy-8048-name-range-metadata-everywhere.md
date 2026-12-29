---
section: breaking
topic: Channels
---

- The Core announces range metadata changes on `sy_range_metadata_set`,
  `sy_range_metadata_delete`, and `sy_range_metadata_action_set`. At its first start, an
  upgraded Core renames the channels `sy_range_kv_set`, `sy_range_kv_delete`, and
  `sy_range_kv_action_set` to these names, and they keep their keys. Update each script
  that streams the old names.

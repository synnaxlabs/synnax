---
section: breaking
topic: Arc
---

- A group of Arcs is a folder in the client libraries, the HTTP API, and access control.
  Before, it was a directory. The Core moves stored folders, Arcs, and policies at the
  upgrade. A script must change these names:
  - `client.arcs.directories` is `client.arcs.folders`, in Python and TypeScript.
  - The `directory` field of an Arc is `folder`, and the `directories` filter of
    `client.arcs.retrieve` is `folders`.
  - The module `synnax.arc.directory` is `synnax.arc.folder`, and its class `Directory`
    is `Folder`. In TypeScript, `arc.directory.Directory` is `arc.folder.Folder`.
  - The action `set_directory` is `set_folder`.
  - The resource type `arc_directory` is `arc_folder`.
  - The routes below `/api/v1/arc/directory/` are below `/api/v1/arc/folder/`.
  - The channels `sy_arc_directory_set`, `sy_arc_directory_delete`, and
    `sy_arc_directory_action_set` are `sy_arc_folder_set`, `sy_arc_folder_delete`, and
    `sy_arc_folder_action_set`. Each keeps its key.

---
section: feature
---

### Watch your hardware beside its data, live and after the fact

Point an IP camera at the test stand, and watch it live in a Console tab next to your
plots and schematics. When a sensor does something you did not expect, go back to that
second and see it. Connect the camera over RTSP, create a read task with the path of its
stream, then right-click its video channel and select **Video**. Each Console that can
reach the Core can watch, and the camera serves only one stream, however many people
look.

- A strip under the picture shows when the camera recorded, with your ranges over it.
  Click a time to play from there, and click **Live** to come back.
- Give a view a saved range, and it opens at the start of that range each time.
- Press **H** to pause, and the arrow keys to step one frame at a time. Play back from a
  quarter of the speed to 8 times.
- The view always gives the time of a recorded picture, and says when a live one is
  late, so you never mistake an old picture for a live one.
- H.264 cameras work, and so do H.265 cameras on a computer that can play H.265.
- The Python and TypeScript clients connect cameras and create read tasks too.

The task saves the video to its channel, unless you turn off **Data saving**.

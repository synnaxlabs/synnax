---
section: feature
---

### Watch your hardware beside its data

Point an IP camera at the test stand, and watch it live in a Console tab next to your
plots and schematics. Connect the camera over RTSP, create a read task with the path of
its stream, and double-click its video channel. Each Console that can reach the Core can
watch, and the camera serves only one stream, however many people look.

- Press **H** to pause on a picture. The sign on the picture says when what you see is
  late, so you never mistake an old picture for a live one.
- H.264 cameras work, and so do H.265 cameras on a computer that can play H.265.
- The Python and TypeScript clients connect cameras and create read tasks too.

The task also saves the video to its channel, unless you turn off **Data saving**. The
Console does not play back saved video yet.

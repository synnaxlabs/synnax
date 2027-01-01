// Clicks the icon of the tool with the mouse, and waits for its menu.
import AppKit
let name = "synnax-manager"
func icon() -> CGRect? {
  let all = CGWindowListCopyWindowInfo([.optionAll], kCGNullWindowID) as? [[String: Any]] ?? []
  for w in all where (w[kCGWindowLayer as String] as? Int) == 25 {
    guard let owner = w[kCGWindowOwnerName as String] as? String, let b = w[kCGWindowBounds as String] as? [String: CGFloat] else { continue }
    print("status window of", owner, b)
    if owner.lowercased().contains("synnax") || owner == name { return CGRect(x: b["X"]!, y: b["Y"]!, width: b["Width"]!, height: b["Height"]!) }
  }
  return nil
}
func post(_ type: CGEventType, _ at: CGPoint) {
  CGEvent(mouseEventSource: nil, mouseType: type, mouseCursorPosition: at, mouseButton: .left)?.post(tap: .cghidEventTap)
}
print("may post events:", CGPreflightPostEventAccess())
let args = CommandLine.arguments
if args.count == 3, args[1] == "type" {
  for c in args[2] + "\r" {
    let code: CGKeyCode = c == "\r" ? 36 : 0
    for down in [true, false] {
      let e = CGEvent(keyboardEventSource: nil, virtualKey: code, keyDown: down)
      if c != "\r" { var u = Array(String(c).utf16); e?.keyboardSetUnicodeString(stringLength: u.count, unicodeString: &u) }
      e?.post(tap: .cghidEventTap); usleep(40_000)
    }
    if c == args[2].last { usleep(500_000) }
  }
  exit(0)
}
if args.count == 3, let x = Double(args[1]), let y = Double(args[2]) {
  let at = CGPoint(x: x, y: y)
  post(.mouseMoved, at); usleep(300_000); post(.leftMouseDown, at); usleep(80_000); post(.leftMouseUp, at); exit(0)
}
guard let r = icon() else { print("no icon"); exit(1) }
let at = CGPoint(x: r.midX, y: r.midY)
print("icon", r)
post(.mouseMoved, at); usleep(300_000)
post(.leftMouseDown, at); usleep(80_000); post(.leftMouseUp, at)

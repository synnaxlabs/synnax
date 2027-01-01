// Clicks the icon of the tool with the mouse, and waits for its menu.
import AppKit
// macOS 26 hosts every icon in a window of Control Center, and a new icon goes to the left.
func icon() -> CGRect? {
  let all = CGWindowListCopyWindowInfo([.optionOnScreenOnly], kCGNullWindowID) as? [[String: Any]] ?? []
  return all.filter { ($0[kCGWindowLayer as String] as? Int) == 25 }
    .compactMap { $0[kCGWindowBounds as String] as? [String: CGFloat] }
    .map { CGRect(x: $0["X"]!, y: $0["Y"]!, width: $0["Width"]!, height: $0["Height"]!) }
    .min { $0.minX < $1.minX }
}
func post(_ type: CGEventType, _ at: CGPoint) {
  CGEvent(mouseEventSource: nil, mouseType: type, mouseCursorPosition: at, mouseButton: .left)?.post(tap: .cghidEventTap)
}
// Presses the button of the tool whose name holds the text.
func find(_ e: AXUIElement, _ text: String, _ depth: Int = 0) -> AXUIElement? {
  func get(_ name: String) -> AnyObject? { var v: AnyObject?; AXUIElementCopyAttributeValue(e, name as CFString, &v); return v }
  let words = ["AXTitle", "AXDescription", "AXValue"].compactMap { get($0) as? String }.joined(separator: " ")
  if (get("AXRole") as? String) == "AXButton", words.contains(text) { return e }
  for c in (get("AXChildren") as? [AXUIElement] ?? []) where depth < 40 { if let f = find(c, text, depth + 1) { return f } }
  return nil
}
if CommandLine.arguments.count == 4, CommandLine.arguments[1] == "press" {
  let tool = AXUIElementCreateApplication(pid_t(CommandLine.arguments[2])!)
  AXUIElementSetAttributeValue(tool, "AXManualAccessibility" as CFString, true as CFBoolean); AXUIElementSetAttributeValue(tool, "AXEnhancedUserInterface" as CFString, true as CFBoolean); sleep(1)
  guard let b = find(tool, CommandLine.arguments[3]) else { print("no button", CommandLine.arguments[3], AXIsProcessTrusted()); exit(1) }
  print("press", CommandLine.arguments[3], AXUIElementPerformAction(b, "AXPress" as CFString).rawValue); exit(0)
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

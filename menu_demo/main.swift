// A throwaway demo: today's dropdown of Synnax Core Manager as a native macOS menu.
import AppKit

enum Scene: String, CaseIterable {
  case recording = "Running, 3 recordings"
  case quiet = "Running, nothing recording"
  case update = "Running, update out"
  case updating = "Updating"
  case stopping = "Stopping"
  case stopped = "Stopped"
  case failed = "Can't start"
}

struct Recording { let name: String; let since: String }
let recordings = [
  Recording(name: "Hot fire 12 read", since: "2h 3min"),
  Recording(name: "Tank pressures", since: "48min"),
  Recording(name: "Facility weather", since: "6d 4h"),
]

func symbol(_ name: String, _ color: NSColor? = nil) -> NSImage? {
  let image = NSImage(systemSymbolName: name, accessibilityDescription: nil)
  guard let color else { return image }
  return image?.withSymbolConfiguration(.init(paletteColors: [color]))
}

func label(_ text: String, size: CGFloat = 13, weight: NSFont.Weight = .regular,
           color: NSColor = .labelColor) -> NSTextField {
  let field = NSTextField(labelWithString: text)
  // Equal digit widths keep a running time from moving.
  field.font = .monospacedDigitSystemFont(ofSize: size, weight: weight)
  field.textColor = color
  field.lineBreakMode = .byTruncatingTail
  return field
}

final class Dot: NSView {
  let color: NSColor
  init(_ color: NSColor) { self.color = color; super.init(frame: .zero) }
  required init?(coder: NSCoder) { fatalError() }
  override var intrinsicContentSize: NSSize { NSSize(width: 8, height: 8) }
  override func draw(_ rect: NSRect) { color.setFill(); NSBezierPath(ovalIn: bounds).fill() }
}

/// One line of a menu that only informs: text at the left, a detail at the right.
func line(_ left: [NSView], _ right: [NSView]) -> NSStackView {
  let gap = NSView()
  gap.setContentHuggingPriority(.init(1), for: .horizontal)
  let stack = NSStackView(views: left + [gap] + right)
  stack.spacing = 6
  return stack
}

func info(_ lines: [NSView], top: CGFloat = 4, bottom: CGFloat = 4) -> NSMenuItem {
  let stack = NSStackView(views: lines)
  stack.orientation = .vertical
  stack.alignment = .leading
  stack.spacing = 2
  stack.edgeInsets = NSEdgeInsets(top: top, left: 14, bottom: bottom, right: 14)
  stack.translatesAutoresizingMaskIntoConstraints = false
  for view in lines { view.widthAnchor.constraint(equalTo: stack.widthAnchor, constant: -28).isActive = true }
  let box = NSView(frame: NSRect(x: 0, y: 0, width: 264, height: 10))
  box.addSubview(stack)
  NSLayoutConstraint.activate([
    stack.leadingAnchor.constraint(equalTo: box.leadingAnchor),
    stack.trailingAnchor.constraint(equalTo: box.trailingAnchor),
    stack.topAnchor.constraint(equalTo: box.topAnchor),
    stack.bottomAnchor.constraint(equalTo: box.bottomAnchor),
  ])
  box.setFrameSize(NSSize(width: 264, height: stack.fittingSize.height))
  box.autoresizingMask = .width
  let item = NSMenuItem()
  item.view = box
  return item
}

final class Demo: NSObject, NSApplicationDelegate, NSMenuDelegate {
  var scene = Scene.recording
  var icons = false
  let core = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
  let control = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
  let sheet = NSImage(contentsOf: Bundle.main.bundleURL.appendingPathComponent("tray-macos.png"))!
    .cgImage(forProposedRect: nil, context: nil, hints: nil)!

  func applicationDidFinishLaunching(_: Notification) {
    for (item, name) in [(core, "core"), (control, "control")] {
      let menu = NSMenu(title: name)
      menu.delegate = self
      menu.autoenablesItems = false
      item.menu = menu
    }
    control.button?.title = "Demo"
    show()
    if let look = ProcessInfo.processInfo.environment["SHOOT"] { shoot(look) }
  }

  func show() {
    let frame: Int
    switch scene {
    case .recording, .quiet: frame = 0
    case .updating, .stopping: frame = 1
    case .stopped: frame = 4
    case .failed: frame = 5
    case .update: frame = 7
    }
    let size = sheet.width / 8
    let cut = sheet.cropping(to: CGRect(x: frame * size, y: 0, width: size, height: size))!
    let image = NSImage(cgImage: cut, size: NSSize(width: 18, height: 18))
    image.isTemplate = true
    core.button?.image = image
  }

  func menuNeedsUpdate(_ menu: NSMenu) {
    menu.removeAllItems()
    if menu.title == "core" { fillCore(menu) } else { fillControl(menu) }
  }

  @discardableResult
  func add(_ menu: NSMenu, _ title: String, _ icon: String, _ action: Selector?,
           note: String? = nil, color: NSColor? = nil) -> NSMenuItem {
    let item = NSMenuItem(title: title, action: action, keyEquivalent: "")
    item.target = self
    item.isEnabled = action != nil
    if let note, #available(macOS 14.4, *) { item.subtitle = note }
    if icons {
      item.image = symbol(icon, color)
      if item.responds(to: Selector(("setPreferredImageVisibility:"))) {
        item.setValue(1, forKey: "preferredImageVisibility")
      }
    }
    menu.addItem(item)
    return item
  }

  func fillCore(_ menu: NSMenu) {
    let states: [Scene: (String, NSColor)] = [
      .recording: ("Running", .systemGreen), .quiet: ("Running", .systemGreen),
      .update: ("Running", .systemGreen), .updating: ("Updating", .systemBlue),
      .stopping: ("Stopping", .systemOrange), .stopped: ("Stopped", .systemGray),
      .failed: ("Can't start", .systemRed),
    ]
    let (word, color) = states[scene]!
    let running = [.recording, .quiet, .update].contains(scene)
    var lines: [NSView] = [
      line([label("Synnax Core", weight: .semibold)],
           [Dot(color), label(word, color: .secondaryLabelColor)])
    ]
    func second(_ left: String, _ right: String = "") {
      lines.append(line([label(left, size: 11, color: .secondaryLabelColor)],
                        [label(right, size: 11, color: .secondaryLabelColor)]))
    }
    switch scene {
    case .recording, .quiet, .update: second("Version 0.63.0", "2h 14min")
    case .updating:
      second("Installing 0.64.0", "Step 2 of 4")
      let bar = NSProgressIndicator()
      bar.isIndeterminate = false
      bar.doubleValue = 45
      bar.controlSize = .small
      lines.append(bar)
    case .stopping: second("Version 0.63.0")
    case .stopped: second("You stopped it at 11:49 AM")
    case .failed: second("Another program uses port 9090")
    }
    menu.addItem(info(lines, top: 5, bottom: 5))
    menu.addItem(.separator())
    if running {
      if scene == .recording {
        menu.addItem(.sectionHeader(title: "Recording"))
        for recording in recordings {
          menu.addItem(info([line([label(recording.name)],
            [label(recording.since, color: .secondaryLabelColor)])], top: 3, bottom: 3))
        }
        menu.addItem(.separator())
      }
      add(menu, "Open Console", "macwindow", #selector(pretend))
      add(menu, "Copy Address", "doc.on.doc", #selector(copyAddress), note: "localhost:9090")
      if scene == .update {
        add(menu, "Update to 0.64.0…", "arrow.down.circle", #selector(pretend), color: .systemBlue)
      }
      menu.addItem(.separator())
      let note = scene == .recording ? "Interrupts 3 recordings" : nil
      add(menu, "Restart Core", "arrow.clockwise", #selector(restart), note: note)
      add(menu, "Stop Core", "stop.fill", #selector(stop), note: note, color: .systemRed)
      menu.addItem(.separator())
    }
    if scene == .stopped { add(menu, "Start Core", "play.fill", #selector(start)); menu.addItem(.separator()) }
    if scene == .failed {
      add(menu, "See How to Fix It", "wrench.and.screwdriver", #selector(pretend))
      add(menu, "Try Again", "arrow.clockwise", #selector(start))
      menu.addItem(.separator())
    }
    add(menu, "Open Core Manager", "slider.horizontal.3", #selector(pretend))
    add(menu, "Remove from Menu Bar", "eye.slash", #selector(pretend))
  }

  func fillControl(_ menu: NSMenu) {
    menu.addItem(.sectionHeader(title: "Look"))
    for (title, on) in [("Plain, like macOS 27", false), ("With icons", true)] {
      let item = NSMenuItem(title: title, action: #selector(pickLook), keyEquivalent: "")
      item.target = self
      item.state = icons == on ? .on : .off
      item.representedObject = on
      menu.addItem(item)
    }
    menu.addItem(.sectionHeader(title: "What the Core does"))
    for each in Scene.allCases {
      let item = NSMenuItem(title: each.rawValue, action: #selector(pickScene), keyEquivalent: "")
      item.target = self
      item.state = scene == each ? .on : .off
      item.representedObject = each.rawValue
      menu.addItem(item)
    }
    menu.addItem(.separator())
    menu.addItem(NSMenuItem(title: "Quit Demo", action: #selector(NSApplication.terminate), keyEquivalent: ""))
  }

  @objc func pickLook(_ item: NSMenuItem) { icons = item.representedObject as! Bool }
  @objc func pickScene(_ item: NSMenuItem) {
    scene = Scene(rawValue: item.representedObject as! String)!
    show()
  }
  @objc func copyAddress() {
    NSPasteboard.general.clearContents()
    NSPasteboard.general.setString("localhost:9090", forType: .string)
  }
  @objc func pretend(_ item: NSMenuItem) { tell("The demo does not do this.", "“\(item.title)” works as it does today.") }
  @objc func start() { move(.quiet) }
  @objc func stop() {
    // Stands in for the prompt of macOS, which the real tool gets from the system.
    if ask("macOS asks for your password here", "Then the Core stops. No other window opens.", "Enter Password") {
      move(.stopping, then: .stopped)
    }
  }
  @objc func restart() {
    if scene == .recording, !ask("Interrupt 3 recordings to restart the Core?",
      "They start again when the Core is back.", "Restart") { return }
    move(.stopping, then: .quiet)
  }

  func move(_ next: Scene, then last: Scene? = nil) {
    scene = next
    show()
    guard let last else { return }
    DispatchQueue.main.asyncAfter(deadline: .now() + 2) { self.scene = last; self.show() }
  }

  func tell(_ title: String, _ text: String) { _ = alert(title, text).runModal() }
  func ask(_ title: String, _ text: String, _ yes: String) -> Bool {
    let alert = alert(title, text)
    alert.addButton(withTitle: yes)
    alert.addButton(withTitle: "Cancel")
    return alert.runModal() == .alertFirstButtonReturn
  }
  func alert(_ title: String, _ text: String) -> NSAlert {
    let alert = NSAlert()
    alert.messageText = title
    alert.informativeText = text
    NSApp.activate(ignoringOtherApps: true)
    return alert
  }

  /// Only for a hosted machine: opens each menu, and takes a picture of the screen.
  func shoot(_ look: String) {
    icons = look == "icons"
    var left = Scene.allCases
    func next() {
      guard !left.isEmpty else { return NSApp.terminate(nil) }
      scene = left.removeFirst()
      show()
      let name = "\(look)-\(Scene.allCases.firstIndex(of: scene)!).png"
      let timer = Timer(timeInterval: 1.2, repeats: false) { _ in
        let shot = Process()
        shot.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture")
        shot.arguments = ["-x", name]
        try? shot.run()
        shot.waitUntilExit()
        self.core.menu?.cancelTracking()
      }
      RunLoop.main.add(timer, forMode: .common)
      core.button?.performClick(nil)
      DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { next() }
    }
    DispatchQueue.main.asyncAfter(deadline: .now() + 2) { next() }
  }
}

let demo = Demo()
NSApplication.shared.setActivationPolicy(.accessory)
NSApplication.shared.delegate = demo
NSApplication.shared.run()

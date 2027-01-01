// Writes the state of a pretend Core: state <folder> <process> <scene>
import Foundation
let args = CommandLine.arguments
let (dir, pid, scene) = (args[1], Int32(args[2])!, args[3])
var info = kinfo_proc(); var size = MemoryLayout<kinfo_proc>.stride
var name: [Int32] = [CTL_KERN, KERN_PROC, KERN_PROC_PID, pid]
guard sysctl(&name, 4, &info, &size, nil, 0) == 0, size > 0 else { print("no process"); exit(1) }
let at = info.kp_proc.p_starttime
let started = (Int64(at.tv_sec) * 1000 + Int64(at.tv_usec) / 1000) * 1_000_000
let now = Int64(Date().timeIntervalSince1970 * 1000) * 1_000_000
let minute: Int64 = 60_000_000_000
func task(_ n: String, _ m: Int64, _ auto: Bool) -> [String: Any] { ["type": "task", "name": n, "started": String(now - m * minute), "auto_start": auto] }
var acts: [[String: Any]] = [task("Tank pressures", 102, true), task("Load cells", 102, false), ["type": "writer", "name": "Valve control", "started": String(now - 12 * minute)]]
if scene == "busy" { acts = (1...24).map { task("Thermocouple rack \($0) in the north test cell", Int64($0) * 7, $0 % 3 != 0) } }
if scene == "idle" || scene == "stopped" || scene == "failed" { acts = [] }
var core: [String: Any] = ["version": "0.63.0", "data": "/Library/Application Support/synnax-core/data", "phase": "running", "step": "serve", "process": pid, "started": String(started), "updated": String(now), "addresses": [["host": "localhost", "network_host": "test-cell-2", "port": 9090, "secure": true, "loopback": false, "plain_loopback": true]], "activities": acts]
if scene == "full" { core["disk_full"] = true }
if scene == "stopped" { core["phase"] = "stopped"; core["started"] = String(started - 1_000_000_000); core["addresses"] = [] }
if scene == "failed" { core["phase"] = "failed"; core["step"] = "port"; core["started"] = String(started - 1_000_000_000); core["addresses"] = []; core["cause"] = ["type": "port_in_use", "message": "listen tcp :9090: bind: address already in use", "port": 9090, "program": "nginx"] }
func write(_ v: Any, _ f: String) { try! JSONSerialization.data(withJSONObject: v).write(to: URL(fileURLWithPath: dir + "/" + f), options: .atomic) }
write(core, "core.json")
try? FileManager.default.removeItem(atPath: dir + "/move.json")
if scene == "move" {
  write(["from": "/Library/Application Support/synnax-core/data", "to": "/Volumes/Data/Synnax Core", "phase": "copying", "copied": 12_000_000_000, "total": 48_000_000_000, "process": pid, "started": String(started), "updated": String(now)] as [String: Any], "move.json")
}

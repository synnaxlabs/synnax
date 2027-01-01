#!/bin/bash
# Pictures the menu of the real tool on a pretend Core.
cd "$(dirname "$0")" || exit 1
swiftc -Onone shoot.swift -o shoot; swiftc -Onone state.swift -o state
mkdir -p shots pretend; export SYNNAX_MANAGER_STATE=$PWD/pretend
sleep 3600 & CORE=$!
./state pretend $CORE recording; cat pretend/core.json
"$1" --background > shots/tool.log 2>&1 & TOOL=$!
sleep 6
theme() { osascript -e "tell application \"System Events\" to tell appearance preferences to set dark mode to $1"; sleep 2; }
snap() { screencapture -x "shots/$1.png"; }
close() { osascript -e 'tell application "System Events" to key code 53'; sleep 0.7; }
for dark in ${THEMES:-true false}; do
  theme $dark; T=$([ $dark = true ] && echo dark || echo light)
  for scene in recording idle busy full move stopped failed; do
    ./state pretend $CORE $scene; sleep 2.2
    ./shoot; sleep 1; snap "$T-$scene"
    if [ $scene = recording ]; then sleep 3; snap "$T-$scene-3s-later"; fi
    close
  done
done
theme true
./state pretend $CORE recording; sleep 2.2
./shoot; sleep 1; echo "VoiceOver speaks:"
osascript -e 'tell application "System Events" to tell process "synnax-manager" to get {name, description, enabled} of every menu item of menu 1 of menu bar item 1 of menu bar 2' 2>&1 | cut -c1-900; close
./shoot; sleep 1; ./shoot; sleep 1; snap second-click; close
./shoot; sleep 1; ./shoot type Restart; sleep 2; snap ask-restart; close
./shoot; sleep 1; snap after-cancel; close
./shoot; sleep 1; ./shoot type Stop; sleep 2.5; snap tell-stop
osascript -e 'tell application "System Events" to key code 36'; sleep 1
./shoot; sleep 1; snap after-failure; ./shoot type Copy; sleep 1; echo "clipboard: $(pbpaste)"
./shoot; sleep 1; ./shoot type "Open Core"; sleep 4; snap window
osascript -e 'tell application "System Events" to keystroke "w" using command down'; sleep 1
./shoot; sleep 1; ./shoot type Remove; sleep 1.5; snap icon-gone
"$1" > /dev/null 2>&1 & sleep 3; snap icon-gone-window
./shoot 642 593; sleep 2; snap icon-added; ./shoot; sleep 1; snap icon-back; close
./shoot; sleep 1; ./shoot type Restart; sleep 2; snap icon-back-restart; close
# The same process hides its icon and shows it again, twice.
for n in 1 2; do
  ./shoot; sleep 1; ./shoot type Remove; sleep 1.5; snap same-gone-$n
  ./shoot 642 593; sleep 2; snap same-added-$n; ./shoot; sleep 1; snap same-back-$n; close
done
echo "tools: $(pgrep -x synnax-manager | wc -l)"
./state pretend $CORE idle; sleep 2.5
osascript -e 'tell application "Finder" to activate'; sleep 1
./shoot; sleep 1; ./shoot type Stop; sleep 2.5; snap fail-behind
osascript -e 'tell application "System Events" to key code 36'; sleep 1
./shoot 512 690; sleep 1; ./shoot 405 276; sleep 2.5; snap fail-in-front
kill -0 $TOOL && echo "the tool still works"; ps -o rss,command -p $TOOL
if [ -n "$LONG" ]; then
  osascript -e 'tell application "System Events" to keystroke "w" using command down'
  sleep 420; ./state pretend $CORE stopped; sleep 3; ./shoot; sleep 1; snap after-7-minutes; close
fi
cat shots/tool.log; kill $TOOL $CORE; ls -la shots

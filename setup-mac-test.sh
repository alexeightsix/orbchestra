#!/usr/bin/env bash
# Runs the Mac steps of setup.sh against stand-ins, in a container with bash 3.2, which is
# the bash of a Mac. Nothing on this computer changes. Usage: bash setup-mac-test.sh
set -eu

if [ "${1:-}" != inside ]; then
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT
  mkdir "$work/home" "$work/apps" "$work/nix"
  printf 'root:x:0:0::/root:/bin/sh\nt:x:%s:%s::/home/t:/bin/sh\n' "$(id -u)" "$(id -g)" >"$work/passwd"
  docker run --rm -u "$(id -u):$(id -g)" -e HOME=/home/t \
    -v "$work/passwd:/etc/passwd:ro" -v "$work/home:/home/t" -v "$work/apps:/Applications" \
    -v "$work/nix:/nix" -v "$PWD:/repo:ro" bash:3.2 bash /repo/setup-mac-test.sh inside
  exit
fi

# --- The stand-ins: one file, which every command name links to, and which logs what it got.

export FAKE=/tmp/fake
mkdir -p $FAKE/bin
cat >$FAKE/fake <<'END'
#!/usr/bin/env bash
name=${FAKE_AS:-$(basename "$0")}
echo "$name $*" >>"$FAKE/log"
case $name in
uname) case $1 in -s) echo Darwin ;; -m) echo arm64 ;; *) /bin/uname "$@" ;; esac ;;
sw_vers) echo 15.2 ;;
sysctl) echo 1 ;;
sudo) exec "$@" ;;
ditto) cp -R "$1" "$2" ;;
hdiutil)
  [ "$1" = attach ] || exit 0
  for dmg; do :; done
  while [ $# -gt 0 ]; do [ "$1" != -mountpoint ] || mountpoint=$2; shift; done
  mkdir -p "$mountpoint/$(basename "$dmg" .dmg).app"
  ;;
launchctl)
  mkdir -p $FAKE/loaded
  case $1 in
  bootstrap) touch "$FAKE/loaded/$(basename "$3" .plist)" ;;
  bootout) rm -f "$FAKE/loaded/${2##*/}" ;;
  print) [ -e "$FAKE/loaded/${2##*/}" ] ;;
  esac
  ;;
open)
  case $2 in
  OrbStack) mkdir -p ~/.orbstack/bin && ln -sf $FAKE/fake ~/.orbstack/bin/orb ;;
  Rex)
    rex="/Applications/Rex.app/Contents/Helpers/Rex Server.rex/Contents/MacOS"
    mkdir -p "$rex" && ln -sf $FAKE/fake "$rex/rex"
    ;;
  esac
  ;;
orb) [ "${FAKE_ORB_UP:-}" != 1 ] || echo Running ;;
orbs) [ "$1" != ls ] || [ -z "${FAKE_ORBS:-}" ] || case $2 in -q) echo "${FAKE_ORBS%% *}" ;; *) echo "$FAKE_ORBS" ;; esac ;;
installer) mkdir /Applications/Tailscale.app ;;
curl)
  for url; do :; done
  while [ $# -gt 0 ]; do [ "$1" != -o ] || file=$2; shift; done
  case $url in
  *nix-installer*) kind=nix_aarch64_darwin ;;
  *OrbStack*) kind=orbstack_sha ;;
  *Rex*) kind=rexapp_sha ;;
  *Tailscale*) kind=tailscale_sha ;;
  esac
  printf '#!/bin/sh\n# %s\nFAKE_AS=nix-installer exec %s/fake "$@"\n' $kind $FAKE >"$file"
  ;;
sha256sum)
  # What setup.sh expects, unless this one is to be wrong. Other files get their real sum.
  kind=$(sed -n '2s/^# //p' "$1")
  case $kind in
  nix_aarch64_darwin | orbstack_sha | rexapp_sha | tailscale_sha)
    sum=$(sed -n "s/^$kind=//p" /repo/setup.sh)
    [ "${FAKE_BAD_SUM:-}" != "$kind" ] || sum=0000
    echo "$sum  $1"
    ;;
  *) busybox sha256sum "$@" ;;
  esac
  ;;
nix)
  [ "$1" != --extra-experimental-features ] || shift 2
  case "$1 $2" in
  "profile add")
    case $3 in *superlogical*) command=rex ;; *) command=orbs ;; esac
    mkdir -p "$FAKE/store/$command/bin" ~/.nix-profile/bin
    cp $FAKE/fake "$FAKE/store/$command/bin/$command"
    ln -sf "$FAKE/store/$command/bin/$command" ~/.nix-profile/bin/$command
    ;;
  "profile list")
    for command in orbs rex; do
      [ ! -e "$FAKE/store/$command" ] || printf 'Name: %s\nStore paths: %s/store/%s\n' $command $FAKE $command
    done
    ;;
  "profile remove") rm -f ~/.nix-profile/bin/orbs ~/.nix-profile/bin/rex ;;
  "eval --raw") echo $FAKE/flake ;;
  esac
  ;;
nix-installer)
  bin=/nix/var/nix/profiles/default/bin
  case $1 in
  install)
    mkdir -p $bin
    printf '#!/bin/sh\nFAKE_AS=nix-installer exec %s/fake "$@"\n' $FAKE >/nix/nix-installer
    chmod +x /nix/nix-installer
    ln -sf $FAKE/fake $bin/nix
    ;;
  uninstall) rm -rf /nix/nix-installer /nix/var ;;
  esac
  ;;
esac
END
chmod +x $FAKE/fake
for command in uname sw_vers sysctl hdiutil ditto launchctl open osascript installer sudo curl sha256sum nix orb rex; do
  ln -sf $FAKE/fake $FAKE/bin/$command
done
# Only the ones that setup.sh must not find before it has put them there.
rm $FAKE/bin/nix $FAKE/bin/orb $FAKE/bin/rex
mkdir -p $FAKE/flake
cp /repo/config.example.toml $FAKE/flake/
export PATH=$FAKE/bin:$PATH

# --- The checks

failed=''
t() { # t WHAT COMMAND...
  local what=$1
  shift
  if "$@"; then echo "ok    $what"; else echo "FAIL  $what"; failed=1; fi
}
reset() {
  rm -rf "${HOME:?}"/* "$HOME"/.[!.]* /Applications/* /nix/* "$FAKE/log" "$FAKE/loaded" "$FAKE/store"
  mkdir -p "$HOME/.Trash"
  unset FAKE_BAD_SUM FAKE_ORBS
  export FAKE_ORB_UP=1
}
# run ARGUMENTS...: with what is in $input on its stdin; the output is in $FAKE/out.
run() {
  local code=0
  printf '%b' "${input:-}" | timeout 120 bash /repo/setup.sh "$@" >$FAKE/out 2>&1 || code=$?
  return $code
}
said() { grep -q -- "$1" $FAKE/out; }
used() { grep -q -- "$1" $FAKE/log; }
lines() { grep -c -- "$1" $FAKE/log || true; }
not() { ! "$@"; }
exists() { local f; for f; do [ -e "$f" ] || [ -L "$f" ] || return 1; done; }
gone() { local f; for f; do [ ! -e "$f" ] && [ ! -L "$f" ] || return 1; done; }
all_yes='y\ny\ny\ny\ny\ny\ny\ny\n'

reset
t "install" run --yes
t "OrbStack, Rex and Tailscale are in /Applications" \
  exists /Applications/OrbStack.app /Applications/Rex.app /Applications/Tailscale.app
t "the agents are loaded" exists $FAKE/loaded/dev.orbs.daemon $FAKE/loaded/dev.orbs.rex
t "the plugin line is in init.lua" grep -q 'orbs.lua' ~/.config/rex/init.lua
t "the config has no machine of its own" not grep -q '^machine = "incus' ~/.config/orbs/config.toml
attaches=$(lines '^hdiutil attach')
t "install again: all is there" run --yes
t "nothing is left to do" not said 'to do'
t "nothing was downloaded again" test "$(lines '^hdiutil attach')" = "$attaches"
t "the plugin line is there once" test "$(grep -c 'orbs.lua' ~/.config/rex/init.lua)" = 1

for kind in nix_aarch64_darwin:'nix-installer install' orbstack_sha:'hdiutil attach.*OrbStack' \
  rexapp_sha:'hdiutil attach.*Rex' tailscale_sha:'^installer'; do
  reset
  export FAKE_BAD_SUM=${kind%%:*}
  t "a wrong checksum of ${kind%%:*} stops it" not run --yes
  t "  and says so" said "wasn't used"
  t "  and the file was not used" not used "${kind#*:}"
done

reset
unset FAKE_ORB_UP
input='s\n' t "s at the OrbStack question goes on" run --yes
t "  and says that OrbStack waits" said 'waits      OrbStack'
reset
unset FAKE_ORB_UP
input='' t "end of input at the OrbStack question goes on" run --yes
t "  and says that OrbStack waits" said 'waits      OrbStack'

reset
t "--without-rex" run --yes --without-rex
t "  has no Rex" gone /Applications/Rex.app
t "  has no init.lua" gone ~/.config/rex/init.lua
t "  has no tabs agent" gone ~/Library/LaunchAgents/dev.orbs.rex.plist

reset
mkdir -p ~/.config/rex /tmp/managed
echo '-- mine' >/tmp/managed/init.lua
ln -s /tmp/managed/init.lua ~/.config/rex/init.lua
t "init.lua as a symlink" run --yes
t "  is still a symlink" test -L ~/.config/rex/init.lua
t "  is not changed" test "$(cat /tmp/managed/init.lua)" = '-- mine'
t "  tells what to add" said 'Add this line'

reset
run --yes
t "update" run --update --yes
t "  upgrades orbs" used '^nix.* profile upgrade orbs --refresh'
t "  restarts the daemon" used '^launchctl kickstart'
t "  checks the daemon" said 'works      The daemon'
: >$FAKE/log
FAKE_ORBS='t-two creating' t "update while an orb is made" run --update --yes
t "  does not restart the daemon" not used '^launchctl kickstart'

reset
run --yes
export FAKE_ORBS='t-one running'
input='y\nn\nn\nn\nn\nn\n' t "uninstall, with no" run --uninstall
t "  keeps the orbs" not used '^orbs rm'
t "  keeps the apps" exists /Applications/OrbStack.app /Applications/Rex.app /Applications/Tailscale.app
t "  keeps Nix" exists /nix/nix-installer
t "  removes the agents" gone ~/Library/LaunchAgents/dev.orbs.daemon.plist
t "  removes the plugin line" not grep -qs 'orbs.lua' ~/.config/rex/init.lua

reset
run --yes
export FAKE_ORBS='t-one running'
input=$all_yes t "uninstall, with yes" run --uninstall
t "  destroys the orbs" used '^orbs rm -f t-one'
t "  moves the apps to the Trash" gone /Applications/OrbStack.app /Applications/Rex.app /Applications/Tailscale.app
t "  has them in the Trash" test "$(find ~/.Trash -type d -name "*.app" | wc -l)" = 3
t "  removes Nix" gone /nix/nix-installer
t "  forgets everything" gone ~/.local/state/orbs/setup

[ -z "$failed" ] || { echo "Something failed."; exit 1; }
echo "All is well."

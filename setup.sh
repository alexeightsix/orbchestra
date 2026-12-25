#!/usr/bin/env bash
# Sets up a computer for Orbchestra: Nix, what runs the machines (OrbStack on a Mac, Incus on
# Linux), orbs and its daemon, Rex with the tabs for the orbs, and Tailscale. It shows its
# plan and asks before it changes anything. What is there already is left alone, so it can
# be run again at any time. Everything that it downloads itself is pinned here, by checksum.
# shellcheck disable=SC2034 # the titles are used by name
set -eEuo pipefail

flake=github:alexeightsix/orbchestra

# To take a new version, change its lines and the checksum.
nix_version=2.35.4
nix_url=https://github.com/NixOS/nix-installer/releases/download/$nix_version/nix-installer
nix_aarch64_darwin=42cb8b257ace0bce5a5ee0d5bc36af47a6887004c00e8801940112c6e37beca3
nix_aarch64_linux=4f02039533e0912cb5e6f819a2abcac87d78e19b76e377c2ee98e5ec10402341
nix_x86_64_linux=60f39200fc2690bcf4da7ba3f8b2e4dee0118f487bc9f41cd4e153d1a02dce77
orbstack_version=2.3.1
orbstack_url=https://cdn-updates.orbstack.dev/arm64/OrbStack_v2.3.1_25406_arm64.dmg
orbstack_sha=1180974169df185c8af93ced8eb50cd934657dd3c26c00d141bf1d6c12db2303
rexapp_version=1.0.2
rexapp_url=https://blob.superlogical.com/public/rex-app/stable-arm64/Rex-1.0.2-2522.dmg
rexapp_sha=cf0828390391bf631e5b3624ac1f8e7a3936a741164aa8d5bada913a9cec36d4
rex_version=1.0.1
rex_flake="https://pkgs.superlogical.com/rex/nix/stable/1.0.1.tar.gz?narHash=sha256-XsMHbwTwIsvGv53ffvOh1uXjt6u3FiDJWQxrCCQEXO0="
tailscale_version=1.106.7
tailscale_url=https://pkgs.tailscale.com/stable/Tailscale-1.106.7-macos.pkg
tailscale_sha=f780fb344d96867fea5ba880237c632748454b100d13ac0fe8785d7fedb6859d
tailscale_key_sha=3e03dacf222698c60b8e2f990b809ca1b3e104de127767864284e6c228f1fb39 # of its apt repository

usage="usage: setup.sh [OPTIONS]

  --dry-run            show the plan and stop
  --yes                don't ask whether to go on
  --without-rex        leave Rex out
  --without-tailscale  leave Tailscale out
  --flake REF          take Orbchestra from here ($flake)
  --update             upgrade Orbchestra, and what else this script installed with Nix
  --uninstall          remove what this script added, and ask before anything with data"

dry='' yes='' with_rex=1 with_tailscale=1 uninstall='' update=''
while [ $# -gt 0 ]; do
  case $1 in
  --dry-run) dry=1 ;;
  --yes) yes=1 ;;
  --without-rex) with_rex='' ;;
  --without-tailscale) with_tailscale='' ;;
  --update) update=1 ;;
  --uninstall) uninstall=1 ;;
  --flake)
    [ $# -gt 1 ] || { echo "$usage" >&2; exit 2; }
    flake=$2
    shift
    ;;
  -h | --help) echo "$usage"; exit ;;
  *) echo "$usage" >&2; exit 2 ;;
  esac
  shift
done
[ -z "$update" ] || [ -z "$uninstall" ] || { echo "$usage" >&2; exit 2; }

# --- Small things that the steps use

stop() { # stop WHAT NEXT
  trap - ERR
  printf '\nStopped: %s\n' "$1" >&2
  [ -z "${2:-}" ] || printf 'Next: %s\n' "$2" >&2
  exit 1
}

have() { command -v "$1" >/dev/null 2>&1; }

# ask QUESTION: yes or no. No answer is no.
ask() {
  local answer=''
  printf '%s [y/N] ' "$1"
  read -r answer || echo
  case $answer in [yY] | [yY][eE][sS]) return 0 ;; esac
  return 1
}

# What was added, one "KIND VALUE" a line, for --uninstall.
state=$HOME/.local/state/orbs
record=$state/setup
recorded() { [ -f "$record" ] && grep -qxF -- "$1 $2" "$record"; }
remember() {
  if recorded "$1" "$2"; then return; fi
  (umask 077 && mkdir -p "$state")
  echo "$1 $2" >>"$record"
}
forget() {
  grep -vxF -- "$1 $2" "$record" >"$record.new" || true
  mv "$record.new" "$record"
}
values() { [ ! -f "$record" ] || sed -n "s/^$1 //p" "$record"; }

sum() { if have sha256sum; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1; }

tmp=''
mounted=''
cleanup() {
  [ -z "$mounted" ] || hdiutil detach -quiet "$mounted" || true
  [ -z "$tmp" ] || rm -rf "$tmp"
}
trap cleanup EXIT

# fetch URL SHA256 FILE: nothing is used before its checksum is right.
fetch() {
  echo "Downloading $1"
  curl -fsSL --proto '=https' --retry 3 -o "$3" "$1" ||
    stop "the download failed." "check the connection, then run this again."
  [ "$(sum "$3")" = "$2" ] ||
    stop "the download isn't the file that this script expects, so it wasn't used." \
      "get the newest setup.sh. If it still happens, report it."
}

# quietly COMMAND...: the end of its output, and only if it fails.
quietly() {
  "$@" >"$tmp/output" 2>&1 </dev/null || { tail -n 30 "$tmp/output" >&2; return 1; }
}

# write FILE: a new file from stdin, recorded for --uninstall.
write() {
  mkdir -p "$(dirname "$1")"
  remember file "$1"
  cat >"$1"
}
write_root() {
  remember root-file "$1"
  sudo mkdir -p "$(dirname "$1")"
  sudo tee "$1" >/dev/null
  sudo chmod 644 "$1"
}

flakes() { nix --extra-experimental-features 'nix-command flakes' "$@"; }

group_has() { id -nG "$@" | tr ' ' '\n' | grep -qx incus-admin; }
# What the user's services run with, Rex's server too. With lingering, only a restart renews it.
services_have_group() {
  local gid pid
  gid=$(getent group incus-admin | cut -d: -f3)
  pid=$(systemctl show -p MainPID --value "user@$(id -u).service")
  [ "$pid" = 0 ] || grep -qE "^Groups:.*\b$gid\b" "/proc/$pid/status"
}
# in_group COMMAND...: with the group incus-admin, which this shell may not have yet.
in_group() { if group_has; then "$@"; else sg incus-admin -c "$*"; fi; }

# until_works SECONDS COMMAND...
until_works() {
  local tries=$1
  shift
  until "$@" >/dev/null 2>&1; do
    tries=$((tries - 1))
    [ "$tries" -gt 0 ] || return 1
    sleep 1
  done
}

bad=''
# check WHAT WHERE-TO-LOOK COMMAND...: for all the checks, in the end, `bad` says if one failed.
check() {
  local what=$1 where=$2
  shift 2
  if until_works 20 "$@"; then
    echo "  works      $what"
  else
    echo "  DOESN'T    $what. $where"
    bad=1
  fi
}

# --- What this computer is

case ${BASH_SOURCE[0]:-} in
'' | /dev/fd/* | /dev/stdin) stop "this can't be piped into a shell: it asks questions." "save it as a file, read it, then run: bash setup.sh" ;;
esac
[ "$(id -u)" != 0 ] || stop "run this as yourself, not as root or with sudo." "it asks for your password where it needs it."
me=$(id -un)

arch=$(uname -m)
[ "$arch" != arm64 ] || arch=aarch64
distro=''
case $(uname -s) in
Darwin)
  os=mac
  name="macOS $(sw_vers -productVersion)"
  # An Intel shell on Apple silicon says x86_64.
  [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" != 1 ] || arch=aarch64
  [ "$arch" = aarch64 ] || stop "Orbchestra needs a Mac with Apple silicon."
  [ "$(sw_vers -productVersion | cut -d. -f1)" -ge 15 ] || stop "OrbStack and Rex need macOS 15 or newer." "update macOS first."
  ;;
Linux)
  os=linux
  ! grep -qi microsoft /proc/version || stop "Orbchestra doesn't work in WSL." "use a Mac, or a computer that runs Linux itself."
  # shellcheck source=/dev/null
  . /etc/os-release
  name=${PRETTY_NAME:-Linux} distro=${ID:-}
  release=${VERSION_ID:-0}
  release=${release%%.*}
  case $arch in aarch64 | x86_64) ;; *) stop "Orbchestra needs an ARM64 or x86-64 processor, not $arch." ;; esac
  [ -d /run/systemd/system ] || stop "this needs systemd, which doesn't run here."
  case $distro in
  nixos) os=nixos ;;
  # The first ones with Incus among their own packages.
  ubuntu) [ "$release" -ge 24 ] || stop "$name has no package for Incus." "update to Ubuntu 24.04 or newer." ;;
  debian) [ "$release" -ge 13 ] || stop "$name has no package for Incus." "update to Debian 13 or newer." ;;
  fedora) ;;
  *) stop "this script knows Ubuntu, Debian, Fedora, NixOS and macOS, not $name." \
    "install Nix and Incus by hand, then follow the documentation." ;;
  esac
  ;;
*) stop "this script is for macOS and Linux." ;;
esac

# As a new shell has it after this. The app's own folder is for before its first start.
profile=$HOME/.nix-profile
paths=$profile/bin:/nix/var/nix/profiles/default/bin:$HOME/.local/bin
if [ $os = mac ]; then
  paths=/opt/homebrew/bin:/usr/local/bin:$HOME/.orbstack/bin:/etc/profiles/per-user/$me/bin:/run/current-system/sw/bin:$paths:/usr/bin:/bin:/usr/sbin:/sbin:/Applications/OrbStack.app/Contents/MacOS/bin
else
  paths=$paths:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
fi
[ $os = nixos ] || export PATH="$PATH:$paths"
if [ $os = mac ]; then daemon_hint="See $state/logs/daemon.log"; else daemon_hint="See: journalctl -u orbs"; fi

config=$HOME/.config/orbs/config.toml
init=${XDG_CONFIG_HOME:-$HOME/.config}/rex/init.lua
agents=$HOME/Library/LaunchAgents
units=$HOME/.config/systemd/user
rexcli="/Applications/Rex.app/Contents/Helpers/Rex Server.rex/Contents/MacOS/rex"
mark='-- added by setup.sh of Orbchestra'

# On Linux: install_packages NAME...
install_packages() {
  local p missing=''
  for p; do
    if [ "$distro" = fedora ]; then
      rpm -q "$p" >/dev/null 2>&1 || missing="$missing $p"
    else
      dpkg-query -W -f '${Status}\n' "$p" 2>/dev/null | grep -qx 'install ok installed' || missing="$missing $p"
    fi
  done
  [ -n "$missing" ] || return 0
  echo "Installing$missing"
  # shellcheck disable=SC2086 # a list
  if [ "$distro" = fedora ]; then
    quietly sudo dnf -y -q install $missing
  else
    quietly sudo apt-get -qq update
    quietly sudo DEBIAN_FRONTEND=noninteractive apt-get -qq -y install $missing
  fi
  for p in $missing; do remember package "$p"; done
}

# --- The steps. NAME_done says that there is nothing to do, NAME_plan what it would do,
# and install_NAME does it.

line() { printf '             %s\n' "$@"; }
admin=''
needs_admin() { admin="$admin  - $1
"; }
left='' # for the person to do
later() { left="$left  - $1
"; }

nix_title="Nix, which brings the rest"
nix_done() { have nix; }
nix_plan() {
  line "The NixOS project's own installer, $nix_version, from github.com/NixOS/nix-installer."
  needs_admin "Nix: makes /nix, its build users and its service"
}
install_nix() {
  local sha=$nix_x86_64_linux system=x86_64-linux
  [ $os != linux ] || install_packages curl ca-certificates
  if [ $os = mac ]; then
    sha=$nix_aarch64_darwin system=aarch64-darwin
  elif [ "$arch" = aarch64 ]; then
    sha=$nix_aarch64_linux system=aarch64-linux
  fi
  fetch "$nix_url-$system" $sha "$tmp/nix-installer"
  chmod +x "$tmp/nix-installer"
  quietly sudo "$tmp/nix-installer" install --enable-flakes --no-confirm
  remember nix /nix/nix-installer
}

# mac_app NAME URL SHA256: from a disk image to /Applications.
mac_app() {
  [ -w /Applications ] || stop "$me may not add apps to /Applications." "run this as an administrator of this Mac."
  fetch "$2" "$3" "$tmp/$1.dmg"
  mkdir "$tmp/$1"
  mounted=$tmp/$1
  hdiutil attach -quiet -nobrowse -readonly -mountpoint "$tmp/$1" "$tmp/$1.dmg"
  # Under another name until it is whole.
  rm -rf "/Applications/.$1.new"
  ditto "$tmp/$1/$1.app" "/Applications/.$1.new"
  mv "/Applications/.$1.new" "/Applications/$1.app"
  remember app "/Applications/$1.app"
  hdiutil detach -quiet "$mounted"
  mounted=''
}

orbstack_title="OrbStack, which runs the machines"
orbstack_done() { [ -d /Applications/OrbStack.app ] || have orb; }
orbstack_plan() {
  line "The app, $orbstack_version, from orbstack.dev, to /Applications." \
    "You open it and accept its terms yourself. It is free for personal use only."
}
orb_up() { [ "$(orb status 2>/dev/null || true)" = Running ]; }
install_orbstack() {
  local answer
  mac_app OrbStack $orbstack_url $orbstack_sha
  echo "OrbStack opens now. Accept its terms and finish its first screens."
  open -a OrbStack || true
  while ! orb_up; do
    printf 'Press Enter when it is running, or type s to do that later: '
    read -r answer || { echo; break; }
    [ "$answer" != s ] || break
  done
}

incus_title="Incus, which runs the machines"
incus_done() { have incus && group_has "$me" && incus_ready; }
# The default profile has a disk and a network.
incus_ready() {
  local shown
  shown=$(in_group incus profile show default 2>/dev/null) || return 1
  case $shown in *"type: disk"*) ;; *) return 1 ;; esac
  case $shown in *"type: nic"*) ;; *) return 1 ;; esac
}
incus_plan() {
  line "The package of $name, with btrfs-progs, git and ssh." \
    "A network for the orbs (incusbr0, 10.213.7.0/24) and a storage pool." \
    "$me joins the group incus-admin, which is as good as root on this computer."
  needs_admin "Incus: installs packages, makes its network and storage, adds you to its group"
}
install_incus() {
  local shown
  if [ "$distro" = fedora ]; then
    install_packages incus btrfs-progs git-core openssh-clients procps-ng
  else
    install_packages incus btrfs-progs git openssh-client procps
  fi
  # The user IDs for its machines. Fedora's package doesn't set them.
  if ! grep -q '^root:' /etc/subuid || ! grep -q '^root:' /etc/subgid; then
    sudo usermod --add-subuids 1000000-1000999999 --add-subgids 1000000-1000999999 root
    sudo systemctl try-restart incus.service
  fi
  sudo systemctl enable --now incus.socket
  sudo incus admin waitready --timeout 60

  if ! group_has "$me"; then
    sudo usermod -aG incus-admin "$me"
    remember group incus-admin
  fi

  if [ -z "$(sudo incus storage list -f csv)" ]; then
    incus_pool
    remember incus-pool default
  fi
  if ! sudo incus network show incusbr0 >/dev/null 2>&1; then
    sudo incus network create incusbr0 ipv4.address=10.213.7.1/24 ipv4.nat=true ipv6.address=none
    remember incus-network incusbr0
  fi
  shown=$(sudo incus profile show default)
  case $shown in
  *"type: disk"*) ;;
  *)
    sudo incus storage show default >/dev/null 2>&1 ||
      stop "Incus was set up before, without a disk in its default profile." \
        "add one: incus profile device add default root disk path=/ pool=YOUR-POOL"
    sudo incus profile device add default root disk path=/ pool=default
    ;;
  esac
  case $shown in
  *"type: nic"*) ;;
  *) sudo incus profile device add default eth0 nic name=eth0 network=incusbr0 ;;
  esac
}
# With btrfs a new orb is a copy in an instant.
incus_pool() {
  local free size
  if [ "$(sudo stat -f -c %T /var/lib/incus)" = btrfs ] &&
    sudo incus storage create default btrfs source=/var/lib/incus/storage-pools/default 2>/dev/null; then
    return
  fi
  # In a file that grows up to this size, and never fills the disk.
  free=$(sudo df -Pk /var/lib/incus | awk 'NR == 2 { print int($4 / 1048576) }')
  size=$((free * 3 / 4))
  [ $size -le 100 ] || size=100
  if [ $size -ge 5 ] && sudo incus storage create default btrfs size=${size}GiB 2>/dev/null; then return; fi
  echo "btrfs doesn't work here, so orbs are plain folders: a new one takes longer and more space."
  sudo incus storage create default dir
}

firewall_title="The firewall, so that orbs reach the internet"
docker_here() { [ -n "$(systemctl list-unit-files --no-legend docker.service 2>/dev/null || true)" ]; }
ufw_here() { grep -qsi '^ENABLED=yes' /etc/ufw/ufw.conf; }
firewalld_here() { systemctl is-active -q firewalld; }
docker_done() { ! docker_here || recorded root-file /etc/systemd/system/orbs-docker.service; }
ufw_done() { ! ufw_here || recorded firewall ufw; }
firewalld_done() { ! firewalld_here || recorded firewall firewalld; }
firewall_done() { docker_done && ufw_done && firewalld_done; }
firewall_plan() {
  local f found=''
  for f in docker ufw firewalld; do ! ${f}_here || found="$found $f"; done
  line "Rules for the orbs' network only, in what is here:$found." \
    "On this computer itself, orbs may only ask for an address and for names."
  needs_admin "The firewall: adds the rules"
}
install_firewall() {
  local rule fw='sudo firewall-cmd -q --permanent'
  if ! docker_done; then
    # Docker drops what it doesn't forward itself. This chain is for exceptions.
    write_root /etc/systemd/system/orbs-docker.service <<'END'
[Unit]
Description=Let the orbs' network through Docker's firewall
After=docker.service
PartOf=docker.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'allow() { iptables -C DOCKER-USER "$@" 2>/dev/null || iptables -I DOCKER-USER "$@"; }; allow -i incusbr0 -j ACCEPT; allow -o incusbr0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT'
ExecStop=-/bin/sh -c 'iptables -D DOCKER-USER -i incusbr0 -j ACCEPT; iptables -D DOCKER-USER -o incusbr0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT'

[Install]
WantedBy=docker.service
END
    sudo systemctl daemon-reload
    sudo systemctl enable orbs-docker.service
    if systemctl is-active -q docker; then sudo systemctl start orbs-docker.service; fi
  fi
  if ! ufw_done; then
    remember firewall ufw
    ufw_rules | while read -r rule; do
      # shellcheck disable=SC2086 # words
      sudo ufw $rule </dev/null
    done
  fi
  if ! firewalld_done; then
    remember firewall firewalld
    $fw --new-zone=orbs
    $fw --zone=orbs --add-interface=incusbr0
    $fw --zone=orbs --add-service=dhcp --add-service=dns
    $fw --new-policy=orbs-out
    $fw --policy=orbs-out --add-ingress-zone=orbs
    $fw --policy=orbs-out --add-egress-zone=ANY
    $fw --policy=orbs-out --set-target=ACCEPT
    sudo firewall-cmd -q --reload
  fi
}
ufw_rules() {
  echo 'allow in on incusbr0 to any port 53'
  echo 'allow in on incusbr0 to any port 67 proto udp'
  echo 'route allow in on incusbr0'
}

orbs_title="Orbchestra, with the command orbs"
orbs_done() { have orbs; }
orbs_plan() { line "With Nix, from $flake, in your own profile."; }
install_orbs() {
  echo "This takes a minute or two."
  quietly flakes profile add "$flake"
  remember profile orbs
}

config_title="Settings: $config"
config_done() { [ -e "$config" ]; }
config_plan() { line "The example, with every setting at its default."; }
install_config() {
  local source
  source=$(flakes eval --raw --impure --expr "(builtins.getFlake \"$flake\").outPath")
  sed -e "s|^flake = .*|flake = \"$flake\"|" "$source/config.example.toml" >"$tmp/config"
  write "$config" <"$tmp/config"
  remember config "$(sum "$config")"
}

# agent NAME COMMAND: a launchd agent for this user, kept running.
agent() {
  local label=dev.orbs.$1 logs=$state/logs
  write "$agents/$label.plist" <<END
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$label</string>
  <key>ProgramArguments</key>
  <array>
    <string>/bin/sh</string>
    <string>-c</string>
    <string>umask 077; mkdir -p "$logs"; /bin/wait4path /nix/store; exec $2 &gt;&gt;"$logs/$1.log" 2&gt;&amp;1</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict><key>PATH</key><string>$paths</string></dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>10</integer>
</dict>
</plist>
END
  launchctl bootout "gui/$(id -u)/$label" 2>/dev/null || true
  launchctl bootstrap "gui/$(id -u)" "$agents/$label.plist"
}
# agent_loaded NAME NAME-IN-NIX-DARWIN
agent_loaded() {
  launchctl print "gui/$(id -u)/dev.orbs.$1" >/dev/null 2>&1 || launchctl print "gui/$(id -u)/org.nixos.$2" >/dev/null 2>&1
}

daemon_title="Its daemon, always on"
daemon_done() {
  if [ $os = mac ]; then agent_loaded daemon orbs; else systemctl is-enabled -q orbs.service 2>/dev/null; fi
}
daemon_plan() {
  if [ $os = mac ]; then
    line "$agents/dev.orbs.daemon.plist, from your login on."
  else
    line "/etc/systemd/system/orbs.service, as $me, from boot on."
    needs_admin "The daemon: adds a system service, which runs as you"
  fi
}
install_daemon() {
  if [ $os = mac ]; then
    agent daemon "orbs serve"
    return
  fi
  # Through env, which SELinux knows as one of the system's programs.
  write_root /etc/systemd/system/orbs.service <<END
[Unit]
Description=Orbs
Wants=network-online.target
After=network-online.target incus.service incus-startup.service

[Service]
ExecStart=/usr/bin/env orbs serve
Environment=PATH=$paths
User=$me
SupplementaryGroups=incus-admin
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
END
  sudo systemctl daemon-reload
  sudo systemctl enable --now orbs.service
}

rex_title="Rex"
rex_done() { if [ $os = mac ]; then [ -d /Applications/Rex.app ]; else have rex; fi; }
rex_plan() {
  if [ $os = mac ]; then
    line "The app, $rexapp_version, from superlogical.com, to /Applications. It runs the server too." \
      "Its command: $HOME/.local/bin/rex"
  else
    line "The server and the command, $rex_version, with Nix, from Rex's own flake at pkgs.superlogical.com." \
      "$HOME/.local/bin/rex, where Rex on another computer looks for it."
  fi
  line "Rex isn't open source: its own terms apply."
}
install_rex() {
  local command=$profile/bin/rex
  if [ $os = mac ]; then
    mac_app Rex $rexapp_url $rexapp_sha
    command=$rexcli
    open -a Rex || true
  else
    quietly flakes profile add "$rex_flake"
    remember profile rex
  fi
  if [ ! -e "$HOME/.local/bin/rex" ]; then
    mkdir -p "$HOME/.local/bin"
    ln -sfn "$command" "$HOME/.local/bin/rex"
    remember file "$HOME/.local/bin/rex"
  fi
}

rexserver_title="Rex's server, always on"
rexunit_on() { systemctl --user is-enabled -q rex.socket 2>/dev/null || systemctl --user is-enabled -q rex.service 2>/dev/null; }
lingers() { [ -e "/var/lib/systemd/linger/$me" ]; }
# The service has the full path of the Rex that wrote it, which an update of Rex leaves behind.
rexunit_old() { recorded rexserver rex && ! grep -qF "$(readlink -f "$(command -v rex)")" "$units/rex.service"; }
rexserver_done() { lingers && rexunit_on && ! rexunit_old; }
rexserver_plan() {
  line "Rex's own \`rex server install\`: services in $units." \
    "They run from boot on, also while you are logged out (lingering)."
  lingers || needs_admin "Rex's server: turns on lingering for $me"
}
install_rexserver() {
  if ! lingers; then
    sudo loginctl enable-linger "$me"
    remember linger "$me"
    until_works 20 systemctl --user show-environment || true
  fi
  if ! rexunit_on || rexunit_old; then
    # Where its own terminals, and the plugin, find orbs. Before the server starts.
    [ $os = nixos ] || write "$units/rex.service.d/orbs.conf" <<END
[Service]
Environment=PATH=$paths
END
    rex server install
    remember rexserver rex
  fi
}

plugin_title="The orbs in Rex's command palette"
plugin_done() { grep -qs 'orbs\.lua' "$init"; }
# The folder with the plugin: in the profile, unless orbs came in another way.
plugin_dir() {
  local bin
  if ! recorded profile orbs && bin=$(command -v orbs) && [ -e "${bin%/bin/orbs}/share/orbs/rex" ]; then
    echo "${bin%/bin/orbs}/share/orbs/rex"
  else
    echo "$profile/share/orbs/rex"
  fi
}
plugin_line() { echo "dofile(\"$(plugin_dir)/orbs.lua\") $mark"; }
# Kept by something else, such as home-manager.
init_managed() { [ -L "$init" ] || { [ -e "$init" ] && [ ! -w "$init" ]; }; }
plugin_plan() {
  if init_managed; then
    line "Something else manages $init, so you add this line there:" "$(plugin_line)"
  else
    line "One line at the end of $init"
  fi
}
install_plugin() {
  if init_managed; then
    later "Add this line to what $init is made from: $(plugin_line)"
    return
  fi
  if [ ! -e "$init" ]; then
    mkdir -p "$(dirname "$init")"
    : >"$init"
    remember empty-file "$init"
  fi
  # A last line without an end would swallow this one.
  [ -z "$(tail -c 1 "$init")" ] || echo >>"$init"
  remember line "$init"
  plugin_line >>"$init"
  rex config reload >/dev/null 2>&1 || true # its server may not run yet
}

watcher_title="A tab in Rex for each orb"
watcher_done() {
  if [ $os = mac ]; then agent_loaded rex orbs-rex; else systemctl --user is-enabled -q orbs-rex.service 2>/dev/null; fi
}
watcher_plan() {
  if [ $os = mac ]; then line "$agents/dev.orbs.rex.plist"; else line "$units/orbs-rex.service"; fi
}
install_watcher() {
  local watch
  watch="do --autostart=false $(plugin_dir)/watch.lua --all"
  if [ $os = mac ]; then
    agent rex "rex $watch"
    return
  fi
  write "$units/orbs-rex.service" <<END
[Unit]
Description=Tabs in Rex for the orbs
After=rex.service
StartLimitIntervalSec=0

[Service]
ExecStart=$(command -v rex) $watch
Restart=always
RestartSec=10

[Install]
WantedBy=default.target
END
  systemctl --user daemon-reload
  systemctl --user enable --now orbs-rex.service
}

tailscale_title="Tailscale"
tailscale_done() { have tailscale || { [ $os = mac ] && [ -d /Applications/Tailscale.app ]; }; }
tailscale_plan() {
  if [ $os = mac ]; then
    line "The app, $tailscale_version, from pkgs.tailscale.com."
  elif [ "$distro" = fedora ]; then
    line "Fedora's own package."
  else
    line "The package from pkgs.tailscale.com, which becomes one of your package sources."
  fi
  line "You sign in yourself."
  needs_admin "Tailscale: installs its package and its service"
}
install_tailscale() {
  local key=/usr/share/keyrings/tailscale-archive-keyring.gpg
  if [ $os = mac ]; then
    fetch $tailscale_url $tailscale_sha "$tmp/tailscale.pkg"
    sudo installer -pkg "$tmp/tailscale.pkg" -target /
    remember root-app /Applications/Tailscale.app
    return
  fi
  if [ "$distro" != fedora ]; then
    install_packages curl ca-certificates
    fetch "https://pkgs.tailscale.com/stable/$distro/$VERSION_CODENAME.noarmor.gpg" $tailscale_key_sha "$tmp/key"
    write_root $key <"$tmp/key"
    echo "deb [signed-by=$key] https://pkgs.tailscale.com/stable/$distro $VERSION_CODENAME main" |
      write_root /etc/apt/sources.list.d/tailscale.list
  fi
  install_packages tailscale
  sudo systemctl enable --now tailscaled
}

# --- Removing it again

# drop_profile NAME: by its path, since its name in the profile depends on the flake.
drop_profile() {
  local path
  path=$(readlink -f "$profile/bin/$1" 2>/dev/null || true)
  [ -z "$path" ] || quietly flakes profile remove "${path%/bin/*}"
  forget profile "$1"
}

to_trash() { # to_trash APP [sudo]
  local app
  app=$(basename "$1" .app)
  osascript -e "tell application \"$app\" to quit" >/dev/null 2>&1 || true
  [ ! -d "$1" ] || ${2:-} mv "$1" "$HOME/.Trash/$app $(date +%Y-%m-%d-%H%M%S).app"
}

remove_package() {
  if [ "$distro" = fedora ]; then
    quietly sudo dnf -y -q remove "$1"
  else
    quietly sudo DEBIAN_FRONTEND=noninteractive apt-get -qq -y purge "$1"
  fi
  forget package "$1"
}

undo() {
  [ -s "$record" ] || { echo "There is nothing that this script added."; exit; }
  echo "This was added by setup.sh, on $name:"
  echo
  sed 's/^/  /' "$record"
  echo
  echo "Services, settings and links go. It asks first about orbs, Incus, Rex, Tailscale, apps and Nix."
  [ $os = mac ] || echo "It needs admin rights for what is in the system."
  [ -z "$dry" ] || exit 0
  [ -n "$yes" ] || ask "Go on?" || { echo "Nothing changed."; exit; }

  undo_orbs # first, while the daemon can still do it
  undo_services
  undo_plugin
  [ -z "$(values rexserver)" ] || undo_rexserver
  undo_files
  undo_firewall
  if recorded package tailscale; then undo_tailscale; fi
  undo_root_files
  if recorded package incus; then undo_incus; fi
  if recorded profile orbs; then drop_profile orbs; fi
  if recorded profile rex && [ -z "$(values rexserver)" ]; then drop_profile rex; fi
  [ $os != mac ] || undo_apps
  if recorded nix /nix/nix-installer; then undo_nix; fi

  # git, ssh and the like may serve others by now.
  local kept
  kept=$(values package | sed -e '/^incus$/d' -e '/^tailscale$/d' | tr '\n' ' ')
  echo
  [ -z "$kept" ] || echo "These packages stay: $kept"
  for kept in $(values package); do case $kept in incus | tailscale) ;; *) forget package "$kept" ;; esac; done
  if [ -s "$record" ]; then
    echo "Done. What you kept is still in $record, for another --uninstall."
  else
    rm -f "$record"
    echo "Done."
  fi
  for kept in "$HOME/.config/orbs" "$state"; do
    rmdir "$kept" 2>/dev/null || [ ! -d "$kept" ] || echo "Your files in $kept are still there."
  done
}

undo_orbs() {
  local all orbs o
  have orbs || return 0
  all=$(orbs list 2>/dev/null) || return 0
  orbs=$(printf '%s\n' "$all" | awk 'NF { print $1 }')
  [ -n "$orbs" ] || return 0
  echo
  echo "These orbs exist, with all that is in them:"
  printf '%s\n' "$orbs" | sed 's/^/  /'
  ask "Delete them for ever?" || return 0
  for o in $orbs; do orbs destroy "$o"; done
}

undo_services() {
  local s
  if [ $os = mac ]; then
    for s in rex daemon; do launchctl bootout "gui/$(id -u)/dev.orbs.$s" 2>/dev/null || true; done
    return
  fi
  if recorded file "$units/orbs-rex.service"; then systemctl --user disable --now orbs-rex.service; fi
  for s in orbs-docker orbs; do
    if recorded root-file /etc/systemd/system/$s.service; then sudo systemctl disable --now $s.service; fi
  done
}

undo_plugin() {
  recorded line "$init" || return 0
  if [ -f "$init" ]; then
    grep -vF -- "$mark" "$init" >"$tmp/init" || true
    cat "$tmp/init" >"$init"
    if recorded empty-file "$init" && [ ! -s "$init" ]; then rm "$init"; fi
  fi
  forget line "$init"
  forget empty-file "$init"
  rex config reload >/dev/null 2>&1 || true
}

undo_rexserver() {
  echo
  ask "Remove Rex's server? This ends every program in its terminals." || return 0
  rex server uninstall
  forget rexserver rex
  if recorded linger "$me"; then
    sudo loginctl disable-linger "$me"
    forget linger "$me"
  fi
}

undo_files() {
  local f hash
  hash=$(values config)
  values file >"$tmp/files"
  while IFS= read -r f <&3; do
    if [ "$f" = "$HOME/.local/bin/rex" ] || [ "$f" = "$units/rex.service.d/orbs.conf" ]; then
      # These go with Rex.
      if [ $os = mac ] || [ -n "$(values rexserver)" ]; then continue; fi
    fi
    if [ "$f" = "$config" ] && [ -f "$f" ] && [ "$(sum "$f")" != "$hash" ]; then
      echo "Kept, because you changed it: $f"
    else
      rm -f "$f"
      rmdir "$(dirname "$f")" 2>/dev/null || true
    fi
    forget file "$f"
  done 3<"$tmp/files"
  [ -z "$hash" ] || forget config "$hash"
  if [ $os != mac ]; then systemctl --user daemon-reload 2>/dev/null || true; fi
}

undo_firewall() {
  local rule fw='sudo firewall-cmd -q --permanent'
  if recorded firewall ufw; then
    ufw_rules | while read -r rule; do
      # shellcheck disable=SC2086 # words
      case $rule in
      route*) sudo ufw route delete ${rule#route } </dev/null ;;
      *) sudo ufw delete $rule </dev/null ;;
      esac
    done
    forget firewall ufw
  fi
  if recorded firewall firewalld; then
    $fw --delete-policy=orbs-out || true
    $fw --delete-zone=orbs || true
    sudo firewall-cmd -q --reload || true
    forget firewall firewalld
  fi
}

undo_root_files() {
  local f
  [ $os != mac ] || return 0
  for f in $(values root-file); do
    case $f in *tailscale*) if recorded package tailscale; then continue; fi ;; esac
    sudo rm -f "$f"
    forget root-file "$f"
  done
  sudo systemctl daemon-reload
}

undo_tailscale() {
  echo
  ask "Remove Tailscale? This computer leaves your tailnet, and an SSH session over it ends." || return 0
  sudo tailscale logout 2>/dev/null || true
  remove_package tailscale
}

undo_incus() {
  local machines m
  machines=$(sudo incus list --all-projects -f csv -c n)
  echo
  if [ -n "$machines" ]; then
    echo "Incus has these machines. nixos-base is what orbs are copied from."
    printf '%s\n' "$machines" | sed 's/^/  /'
    ask "Remove Incus, and delete all these machines for ever?" || return 0
  else
    ask "Remove Incus? It has no machines." || return 0
  fi
  for m in $machines; do sudo incus delete --force "$m" </dev/null; done
  if recorded incus-pool default || recorded incus-network incusbr0; then
    for m in $(sudo incus image list -f csv -c f); do sudo incus image delete "$m" </dev/null; done
    sudo incus profile device remove default eth0 || true
    sudo incus profile device remove default root || true
  fi
  if recorded incus-network incusbr0; then
    sudo incus network delete incusbr0
    forget incus-network incusbr0
  fi
  if recorded incus-pool default; then
    sudo incus storage delete default
    forget incus-pool default
  fi
  # The next base is a new one.
  rm -f "$state/base"
  sudo systemctl disable --now incus.socket incus.service 2>/dev/null || true
  remove_package incus
  if recorded group incus-admin; then
    sudo gpasswd -d "$me" incus-admin >/dev/null || true
    forget group incus-admin
  fi
}

undo_apps() {
  if recorded app /Applications/OrbStack.app; then
    echo
    if ask "Move OrbStack to the Trash? Its machines stay on the disk, but nothing runs them."; then
      to_trash /Applications/OrbStack.app
      forget app /Applications/OrbStack.app
    fi
  fi
  if recorded app /Applications/Rex.app; then
    echo
    if ask "Move Rex to the Trash? This ends every program in its terminals."; then
      to_trash /Applications/Rex.app
      forget app /Applications/Rex.app
      if recorded file "$HOME/.local/bin/rex"; then
        rm -f "$HOME/.local/bin/rex"
        forget file "$HOME/.local/bin/rex"
      fi
    fi
  fi
  if recorded root-app /Applications/Tailscale.app; then
    echo
    if ask "Move Tailscale to the Trash? This Mac leaves your tailnet."; then
      to_trash /Applications/Tailscale.app sudo
      forget root-app /Applications/Tailscale.app
    fi
  fi
}

undo_nix() {
  echo
  if [ -n "$(values profile)" ]; then
    echo "Nix stays, because Rex's server runs from it."
  elif ask "Remove Nix, with everything that anyone installed with it?"; then
    quietly sudo /nix/nix-installer uninstall --no-confirm
    forget nix /nix/nix-installer
    # Now they point nowhere.
    if [ -L "$profile" ] && [ ! -e "$profile" ]; then rm "$profile"; fi
  fi
}

# --- Updating it

# profile_name COMMAND: how the profile calls what has this command.
profile_name() {
  local store
  store=$(readlink -f "$profile/bin/$1")
  flakes profile list | awk -v store="${store%/bin/*}" '/^Name:/ { name = $2 } /^Store paths:/ && index($0, store) { print name }'
}

update_orbs() {
  local name
  name=$(profile_name orbs)
  [ -n "$name" ] || stop "orbs isn't in your Nix profile." "update it the way that you installed it."
  quietly flakes profile upgrade "$name" --refresh
}

# Rex is pinned in this script, so a newer one comes with a newer setup.sh. Its running server
# is left alone: it would end every program in its terminals.
update_rex() {
  local wanted
  wanted=$(flakes build --no-link --print-out-paths "$rex_flake" | head -n 1)
  [ "$(readlink -f "$profile/bin/rex")" != "$wanted/bin/rex" ] || return 0
  drop_profile rex
  quietly flakes profile add "$rex_flake"
  remember profile rex
  echo "Rex's server keeps running the old Rex. To change that, run this script without --update."
}

# What the daemon makes in the background is lost with its restart.
orbs_are_busy() {
  local all
  all=$(orbs list 2>/dev/null) || return 1
  printf '%s\n' "$all" | awk '$2 ~ /^(creating|updating|stopping|destroying)$/ { found = 1 } END { exit !found }'
}

restart_daemon() {
  if [ $os = mac ]; then
    launchctl kickstart -k "gui/$(id -u)/dev.orbs.daemon"
  else
    sudo systemctl restart orbs.service
  fi
}

do_update() {
  [ $os != nixos ] || stop "this is NixOS: the system comes from your own configuration." \
    "update the input of your flake, then switch: nix flake update orbs"
  recorded profile orbs || stop "this script didn't install orbs here." "update it the way that you installed it."
  echo "Orbchestra on $name. Nothing has been changed yet."
  echo
  echo "  Upgrades orbs from $flake, in your Nix profile."
  if recorded profile rex; then echo "  Takes the Rex that this script pins, if yours is another."; fi
  echo "  Restarts the daemon, if no orb is being made, stopped or destroyed."
  echo
  [ -z "$dry" ] || exit 0
  [ -n "$yes" ] || ask "Go on?" || { echo "Nothing changed."; exit; }

  now='upgrading orbs'
  update_orbs
  if recorded profile rex; then update_rex; fi
  if orbs_are_busy; then
    echo "Orbs are being made, so the daemon isn't restarted. Run this again when they are ready."
  else
    now='restarting the daemon'
    restart_daemon
  fi

  now='checking that everything answers'
  printf '\n== Check\n'
  check "Nix" "Try: nix --version" nix --version
  check "The daemon" "$daemon_hint" orbs list
  ! have rex || check "Rex's server" "Try: rex server status" rex --autostart=false ls
  [ -z "$bad" ] || stop "something doesn't answer." "look where the line above says."
  echo "Done."
}

# --- Doing it

now='looking at this computer'
trap 'stop "this failed: $now. The reason is above." "put that right, then run this again. It goes on from there."' ERR

tmp=$(mktemp -d)
if [ -n "$uninstall" ]; then
  now='removing what was added'
  undo
  exit
fi

if [ -n "$update" ]; then
  now='updating'
  do_update
  exit
fi

case $os in
mac) steps='nix orbstack orbs config daemon' ;;
linux) steps='nix incus firewall orbs config daemon' ;;
nixos) steps='config' ;;
esac
if [ -n "$with_rex" ]; then
  case $os in
  mac) steps="$steps rex plugin watcher" ;;
  linux) steps="$steps rex rexserver plugin watcher" ;;
  nixos) steps="$steps rexserver plugin" ;;
  esac
fi
if [ -n "$with_tailscale" ] && [ $os != nixos ]; then steps="$steps tailscale"; fi

if [ $os = nixos ] && { ! have orbs || { [ -n "$with_rex" ] && ! have rex; } || { [ -n "$with_tailscale" ] && ! have tailscale; }; }; then
  echo "This is NixOS, so the system comes from your own configuration. Add to your flake:"
  echo
  echo "  inputs.orbs.url = \"$flake\";"
  [ -z "$with_rex" ] || echo "  inputs.rex.url = \"https://pkgs.superlogical.com/rex/nix/stable.tar.gz\";"
  echo
  echo "and to the modules of this computer:"
  echo
  echo "  orbs.nixosModules.host"
  echo "  {"
  echo "    services.orbs.enable = true;"
  echo "    services.orbs.user = \"$me\";"
  if [ -n "$with_rex" ]; then
    echo "    environment.systemPackages = [ rex.packages.$arch-linux.default ];"
    echo "    services.orbs.rex.enable = true;"
    echo "    services.orbs.rex.command = \"/run/current-system/sw/bin/rex\";"
  fi
  [ -z "$with_tailscale" ] || echo "    services.tailscale.enable = true;"
  echo "  }"
  echo
  echo "Then switch, restart the computer, and run this again for the settings in your home."
  exit
fi

todo=''
echo "Orbchestra on $name, $arch. Nothing has been changed yet."
echo
for step in $steps; do
  title=${step}_title
  if "${step}_done"; then
    echo "  is there   ${!title}"
  else
    todo="$todo $step"
    echo "  to do      ${!title}"
    "${step}_plan"
  fi
done
echo
if [ -n "$admin" ]; then
  echo "It needs admin rights, and asks for your password, for:"
  printf '%s\n' "$admin"
elif [ -n "$todo" ]; then
  printf 'It needs no admin rights.\n\n'
fi
[ -z "$dry" ] || exit 0

if [ -n "$todo" ]; then
  [ -n "$yes" ] || ask "Go on?" || { echo "Nothing changed."; exit; }
  for step in $todo; do
    title=${step}_title
    now=${!title}
    printf '\n== %s\n' "$now"
    "install_$step"
  done
fi

now='checking that everything answers'
printf '\n== Check\n'
check "Nix" "Try: nix --version" nix --version
if [ $os = mac ]; then
  if orb_up; then
    echo "  works      OrbStack"
    check "The daemon" "$daemon_hint" orbs list
  else
    echo "  waits      OrbStack and the daemon, for you to open OrbStack"
    later "Open OrbStack once and accept its terms. The daemon then starts by itself."
  fi
else
  check "Incus" "Try: incus list" in_group incus query /1.0
  check "The daemon" "$daemon_hint" orbs list
fi
if [ -n "$with_rex" ]; then
  if [ $os = mac ]; then
    if rex --autostart=false ls >/dev/null 2>&1; then echo "  works      Rex's server"; else
      echo "  waits      Rex, for you to open it"
      later "Open Rex once."
    fi
    later "In Rex, Settings, General, Client Info: turn on Remote Control, so that the Orbs panel can show an orb's tab."
  else
    check "Rex's server" "Try: rex server status" rex ls
    [ $os = nixos ] || check "The tabs in Rex" "See: journalctl --user -u orbs-rex" systemctl --user is-active orbs-rex.service
    later "In Rex on your Mac: Add Remote Host, then ssh://$me@$(uname -n). Your SSH key must work there."
  fi
fi
if [ -n "$with_tailscale" ]; then
  if tailscale status >/dev/null 2>&1; then echo "  works      Tailscale"; else
    echo "  waits      Tailscale, for you to sign in"
    if [ $os = mac ]; then later "Open Tailscale and sign in."; else later "Sign in to Tailscale: sudo tailscale up"; fi
  fi
  if [ ! -e "$HOME/.config/orbs/tailscale-key" ]; then
    echo
    echo "With a key, each orb joins your tailnet by itself. Without one, orbs work, but aren't on it."
    if [ -t 0 ] && [ -z "$bad" ] && ask "Make and save a key now?" && orbs key && orbs config set tailscale true; then
      echo "Each new orb joins your tailnet."
    else
      later "To put orbs on your tailnet: orbs key, then: orbs config set tailscale true"
    fi
  fi
fi
if [ $os != mac ] && ! { group_has && services_have_group; }; then
  left="  - Restart this computer once, so that your programs get the group incus-admin.
$left"
fi

echo
if [ -n "$left" ]; then
  echo "Left for you:"
  printf '%s\n' "$left"
fi
[ -z "$bad" ] || stop "something doesn't answer." "look where the line above says, then run this again."
echo "Then make your first orb, in a new terminal: orbs create test"

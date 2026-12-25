# An orb in OrbStack. The first half is what OrbStack's own /etc/nixos/orbstack.nix does
# (2.2.5).
{ config, lib, ... }:
{
  imports = [ ./machine.nix ];

  # OrbStack's commands in PATH.
  environment.shellInit = ''
    . /opt/orbstack-guest/etc/profile-early
    . /opt/orbstack-guest/etc/profile-late
  '';
  programs.ssh.extraConfig = ''
    Include /opt/orbstack-guest/etc/ssh_config
  '';
  users.groups.orbstack.gid = 67278;
  users.users.${config.orbs.user}.extraGroups = [ "orbstack" ];

  # No watchdogs, as OrbStack has it.
  systemd.services =
    lib.genAttrs
      [
        "systemd-hostnamed"
        "systemd-journald"
        "systemd-journald@"
        "systemd-localed"
        "systemd-logind"
        "systemd-networkd"
        "systemd-oomd"
        "systemd-timedated"
        "systemd-timesyncd"
        "systemd-udevd"
        "systemd-userdbd"
      ]
      (_: {
        serviceConfig.WatchdogSec = 0;
      });

  # It runs Intel programs with Rosetta.
  nix.settings.extra-platforms = [
    "x86_64-linux"
    "i686-linux"
  ];

  # OrbStack's DNS to start with, in a file that Tailscale can change.
  services.resolved.enable = false;
  networking.resolvconf.enable = false;
  environment.etc."resolv.conf".enable = false;
  systemd.tmpfiles.rules = [
    "C /etc/resolv.conf 0644 root root - /opt/orbstack-guest/etc/resolv.conf"
  ];

  networking = {
    dhcpcd.enable = false;
    useDHCP = false;
    useHostResolvConf = false;
  };
  systemd.network = {
    enable = true;
    networks."50-eth0" = {
      matchConfig.Name = "eth0";
      networkConfig = {
        DHCP = "ipv4";
        IPv6AcceptRA = true;
      };
      linkConfig.RequiredForOnline = "routable";
    };
  };
}

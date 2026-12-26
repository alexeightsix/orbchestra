# Runs orbs on NixOS, with Incus. Works with and without flakes.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.orbs;
  bridge = "incusbr0";
  user = config.users.users.${cfg.user};
  gid = config.users.groups.${user.group}.gid;
in
{
  options.services.orbs = {
    enable = lib.mkEnableOption "orbs, disposable NixOS machines for coding agents";
    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.callPackage ./package.nix { };
      defaultText = lib.literalExpression "pkgs.callPackage ./package.nix { }";
      description = "The orbs package.";
    };
    user = lib.mkOption {
      type = lib.types.str;
      example = "you";
      description = "Whose orbs they are: a user that exists. Incus makes them as good as root.";
    };
    rex = {
      enable = lib.mkEnableOption "a tab in Rex for each running orb";
      command = lib.mkOption {
        type = lib.types.str;
        example = "/etc/profiles/per-user/you/bin/rex";
        description = "The full path of Rex's command.";
      };
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];
    environment.pathsToLink = [ "/share/orbs" ];

    virtualisation.incus = {
      enable = true;
      # For another one, set the whole list. Incus never removes what an earlier one made.
      preseed = {
        networks = lib.mkDefault [
          {
            name = bridge;
            type = "bridge";
            config = {
              "ipv4.address" = "10.213.7.1/24";
              "ipv4.nat" = "true";
              "ipv6.address" = "none";
            };
          }
        ];
        # btrfs, so that a new orb is a copy in an instant. A file that grows up to the size.
        storage_pools = lib.mkDefault [
          {
            name = "default";
            driver = "btrfs";
            config.size = "100GiB";
          }
        ];
        profiles = lib.mkDefault [
          {
            name = "default";
            devices = {
              eth0 = {
                name = "eth0";
                network = bridge;
                type = "nic";
              };
              root = {
                path = "/";
                pool = "default";
                type = "disk";
              };
            };
          }
        ];
      };
    };
    users.users.${cfg.user} = {
      extraGroups = [ "incus-admin" ];
      linger = lib.mkIf cfg.rex.enable (lib.mkDefault true); # Rex's server and tabs, always on
    };

    # Shared folders (share in config.toml): the user's IDs are the orb user's in an orb
    # (raw.idmap), which Incus allows only for IDs that root has here. It reads them when it starts.
    assertions = [
      {
        assertion = user.uid != null && gid != null;
        message = "services.orbs: set users.users.${cfg.user}.uid, and the gid of its group, for the shared folders";
      }
    ];
    users.users.root = {
      subUidRanges = [
        {
          startUid = user.uid;
          count = 1;
        }
      ];
      subGidRanges = [
        {
          startGid = gid;
          count = 1;
        }
      ];
    };
    systemd.services.incus.restartTriggers = [ "${toString user.uid}:${toString gid}" ];

    networking.nftables.enable = true; # Incus needs it
    # All that orbs may reach on the host itself: addresses and names.
    networking.firewall.interfaces.${bridge} = {
      allowedTCPPorts = [ 53 ];
      allowedUDPPorts = [
        53
        67
      ];
    };

    systemd.services.orbs = {
      description = "Orbs";
      wantedBy = [ "multi-user.target" ];
      wants = [ "network-online.target" ];
      after = [
        "network-online.target"
        "incus.service"
        "incus-preseed.service"
      ];
      path = [
        config.nix.package
        config.programs.ssh.package
        config.virtualisation.incus.clientPackage
        pkgs.git
        pkgs.procps
      ];
      serviceConfig = {
        ExecStart = "${cfg.package}/bin/orbs system serve";
        User = cfg.user;
        SupplementaryGroups = [ "incus-admin" ];
        Restart = "always";
        RestartSec = 5;
      };
    };

    # A user service, as Rex's own server is.
    systemd.user.services.orbs-rex = lib.mkIf cfg.rex.enable {
      description = "Tabs in Rex for the orbs";
      wantedBy = [ "default.target" ];
      after = [ "rex.service" ];
      unitConfig = {
        ConditionUser = cfg.user;
        StartLimitIntervalSec = 0;
      };
      path = [
        pkgs.bash
        pkgs.procps
      ];
      serviceConfig = {
        ExecStart = "${cfg.rex.command} do --autostart=false ${cfg.package}/share/orbs/rex/watch.lua --all";
        Restart = "always";
        RestartSec = 10;
      };
    };

    # Docker drops what it doesn't forward itself. This chain is for exceptions.
    systemd.services.orbs-docker = lib.mkIf config.virtualisation.docker.enable {
      description = "Let the orbs' network through Docker's firewall";
      wantedBy = [ "docker.service" ];
      partOf = [ "docker.service" ];
      after = [ "docker.service" ];
      path = [ pkgs.iptables ];
      serviceConfig = {
        Type = "oneshot";
        RemainAfterExit = true;
      };
      script = ''
        allow() { iptables -C DOCKER-USER "$@" 2>/dev/null || iptables -I DOCKER-USER "$@"; }
        allow -i ${bridge} -j ACCEPT
        allow -o ${bridge} -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
      '';
    };
  };
}

# What every orb is, under any driver. orbstack.nix and incus.nix import it.
{
  config,
  lib,
  modulesPath,
  pkgs,
  ...
}:
let
  cfg = config.orbs;
in
{
  imports = [
    "${modulesPath}/virtualisation/lxc-container.nix"
    ./prompt.nix
    ./telemetry.nix
  ];

  options.orbs = {
    user = lib.mkOption {
      type = lib.types.str;
      default = "orb";
      description = "Who the shells belong to. The same as `user` in the host's config.toml.";
    };
    uid = lib.mkOption {
      type = lib.types.int;
      default = 501;
      description = "That user's ID. The same as `uid` in the host's config.toml.";
    };
  };

  config = {
    users.users.${cfg.user} = {
      inherit (cfg) uid;
      # A normal user's ID can't be below 1000, and the first one on a Mac is 501.
      isNormalUser = cfg.uid >= 1000;
      isSystemUser = cfg.uid < 1000;
      group = "users";
      extraGroups = [ "wheel" ];
      home = "/home/${cfg.user}";
      createHome = true;
      homeMode = "700";
      useDefaultShell = true;
    };
    security.sudo.wheelNeedsPassword = false;

    # Reached over Tailscale only, unless you open the port.
    services.openssh = {
      enable = true;
      openFirewall = lib.mkDefault false;
      settings = {
        PasswordAuthentication = false;
        KbdInteractiveAuthentication = false;
        PermitRootLogin = "no";
      };
    };
    # The orb's SSH client says which orb it is. On a host where the orb's address looks like
    # loopback (the API log then can't tell who calls), `orbs` reads it: LC_ variables are what
    # most SSH servers accept. It is only what the client says.
    programs.ssh.extraConfig = ''
      Match all
      Include /run/orbs-ssh.conf
    '';
    systemd.services.orbs-ssh-name = {
      wantedBy = [ "multi-user.target" ];
      serviceConfig.Type = "oneshot";
      serviceConfig.RemainAfterExit = true;
      script = ''
        echo "SetEnv LC_ORBS_NAME=$(${pkgs.hostname}/bin/hostname)" > /run/orbs-ssh.conf
      '';
    };
    services.tailscale.enable = true;
    networking.firewall.trustedInterfaces = [ "tailscale0" ];

    # The driver names each machine.
    networking.hostName = lib.mkDefault "";

    environment.systemPackages = [ pkgs.dtach ]; # keeps a shell when its terminal closes
    programs.git.enable = true;

    # Without a ~/.zshrc, zsh asks how to set itself up.
    programs.zsh.shellInit = "zsh-newuser-install() { :; }";

    nix.settings.experimental-features = [
      "nix-command"
      "flakes"
    ];

    systemd.suppressedSystemUnits = [ "sys-kernel-debug.mount" ]; # not allowed in a container

    system.stateVersion = lib.mkDefault "26.11";
  };
}

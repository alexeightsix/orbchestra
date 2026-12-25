# Runs orbs on a Mac, with nix-darwin. Works with and without flakes.
{ config, lib, pkgs, ... }:
let
  cfg = config.services.orbs;

  # In a script, for $HOME.
  agent = log: command: {
    script = ''
      export PATH="/opt/homebrew/bin:/usr/local/bin:$HOME/.orbstack/bin:/etc/profiles/per-user/$USER/bin:/run/current-system/sw/bin:/nix/var/nix/profiles/default/bin:/usr/bin:/bin:/usr/sbin:/sbin"
      logs="$HOME/.local/state/orbs/logs"
      umask 077
      mkdir -p "$logs"
      exec ${command} >>"$logs/${log}.log" 2>&1
    '';
    serviceConfig = {
      RunAtLoad = true;
      KeepAlive = true;
      ThrottleInterval = 10;
    };
  };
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
      default = config.system.primaryUser;
      defaultText = lib.literalExpression "config.system.primaryUser";
      description = "Whose orbs they are. On a Mac, always the primary user.";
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
    assertions = [
      {
        assertion = cfg.user == config.system.primaryUser;
        message = "services.orbs.user must be system.primaryUser: nix-darwin only starts agents for that user.";
      }
    ];
    environment.systemPackages = [ cfg.package ];
    environment.pathsToLink = [ "/share/orbs" ];
    launchd.user.agents = {
      orbs = agent "daemon" "${cfg.package}/bin/orbs system serve";
      orbs-rex = lib.mkIf cfg.rex.enable (
        agent "rex" "${lib.escapeShellArg cfg.rex.command} do --autostart=false ${cfg.package}/share/orbs/rex/watch.lua --all"
      );
    };
  };
}

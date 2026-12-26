# What coding agents in an orb are told, on top of the user's own instructions. The daemon
# writes the owner's texts to /var/lib/orbs and then runs orbs-prompt. Without them, those of
# the options here are used.
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.orbs;
  host = "/var/lib/orbs";
  made = "/run/orbs/prompt"; # what orbs-prompt makes; /etc only points there

  # Each agent with a documented file for the whole machine that adds to the user's own.
  # `write` turns the text into ${made}/NAME, and `etc` is how the agent finds that.
  providers = {
    claude = {
      write = "cat";
      etc."claude-code/CLAUDE.md".source = "${made}/claude";
    };
    codex = {
      # A string in JSON is one in TOML too.
      write = "{ jq -Rrs '\"developer_instructions = \" + tojson'; cat /run/orbs/telemetry/codex.toml 2>/dev/null || true; }"; # telemetry.nix
      etc."codex/config.toml".source = "${made}/codex";
    };
    opencode = {
      write = "cat";
      etc."opencode/opencode.json".text = builtins.toJSON { instructions = [ "${made}/opencode" ]; };
    };
  };

  file = name: text: "${pkgs.writeText "orbs-${name}.md" text}";
  command = pkgs.writeShellApplication {
    name = "orbs-prompt";
    excludeShellChecks = [ "SC1003" ]; # sed's $a\ is no quoting mistake
    runtimeInputs = [
      pkgs.coreutils
      pkgs.gnused
      pkgs.jq
    ];
    text = ''
      umask 022
      mkdir -p ${made}
      new=$(mktemp -d ${made}/.new-XXXXXX)
      trap 'rm -r "$new"' EXIT

      # The owner's text if there is one, even an empty one.
      either() { if [ -e "$1" ]; then echo "$1"; else echo "$2"; fi; }
      # The texts that aren't empty, with an empty line between them.
      join() {
        local file between=
        for file; do
          [ -s "$file" ] || continue
          printf %s "$between"
          sed '$a\' "$file"
          between=$'\n'
        done
      }
      # At once, so that no agent reads half of it.
      put() { cat >"$new/$1"; mv "$new/$1" "${made}/$1"; }

      base=$(either ${host}/prompt.md ${file "prompt" cfg.prompt})
      extra=${file "extra-prompt" cfg.extraPrompt}
      join "$base" "$extra" | put all
    ''
    + lib.concatStrings (
      lib.mapAttrsToList (name: provider: ''
        own=$(either ${host}/prompt.d/${name}.md ${file "${name}-prompt" cfg.providerPrompts.${name}})
        join "$base" "$extra" "$own" | ${provider.write} | put ${name}
      '') providers
    );
  };
in
{
  options.orbs = {
    prompt = lib.mkOption {
      type = lib.types.lines;
      default = builtins.readFile ./prompt.md;
      defaultText = lib.literalMD "the text of `nix/prompt.md`";
      description = "What every agent is told, unless the host's settings have a text for it. Empty for nothing.";
    };
    extraPrompt = lib.mkOption {
      type = lib.types.lines;
      default = "";
      description = "Always added after that: what is special about your machines.";
    };
    providerPrompts = lib.mapAttrs (
      name: _:
      lib.mkOption {
        type = lib.types.lines;
        default = "";
        description = "Added last, for ${name} only, unless the host's settings have a text for it.";
      }
    ) providers;
  };

  config = {
    environment.systemPackages = [ command ];
    environment.etc = lib.mkMerge (
      [ { "orbs/prompt.md".source = "${made}/all"; } ]
      ++ lib.mapAttrsToList (_: provider: provider.etc) providers
    );
    # At boot, before anyone can log in, and at each switch.
    system.activationScripts.orbs-prompt.text = "${lib.getExe command}";
  };
}

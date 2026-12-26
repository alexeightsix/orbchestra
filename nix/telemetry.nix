# Sets up the coding agents to send what they use to the OpenTelemetry receiver that the host's
# setting telemetry.endpoint names. The daemon writes it to /var/lib/orbs/telemetry.json and
# then runs orbs-telemetry. Without that file, nothing is sent.
#
# What people write and what agents answer stays out, unless telemetry.prompts is on.
{ lib, pkgs, ... }:
let
  made = "/run/orbs/telemetry"; # what orbs-telemetry makes; /etc only points there

  # Claude Code, in its own settings. It keeps them from the programs that it runs.
  claude = ''
    {env: ({
      CLAUDE_CODE_ENABLE_TELEMETRY: "1", CLAUDE_CODE_ENHANCED_TELEMETRY_BETA: "1",
      OTEL_METRICS_EXPORTER: "otlp", OTEL_LOGS_EXPORTER: "otlp", OTEL_TRACES_EXPORTER: "otlp",
      OTEL_EXPORTER_OTLP_PROTOCOL: "http/protobuf", OTEL_EXPORTER_OTLP_ENDPOINT: .endpoint,
      OTEL_RESOURCE_ATTRIBUTES: "orb.name=\(.orb),orb.host=\(.host)",
      OTEL_METRICS_INCLUDE_REPOSITORY: "true",
      OTEL_METRIC_EXPORT_INTERVAL: "10000",
      OTEL_LOG_USER_PROMPTS: (if .prompts then "1" else "0" end)
    })}'';
  # Codex, in its settings for the machine: prompt.nix puts this after the prompt.
  codex = ''
    def to(path): "endpoint = \(.endpoint + path | tojson)\nprotocol = \"binary\"";
    "[otel]\nlog_user_prompt = \(.prompts)
    [otel.exporter.otlp-http]\n\(to("/v1/logs"))
    [otel.trace_exporter.otlp-http]\n\(to("/v1/traces"))
    [otel.metrics_exporter.otlp-http]\n\(to("/v1/metrics"))"'';
  # Codex takes the labels from the environment. OpenCode takes all from there, so it gets it for
  # itself: with the endpoint in every shell, your own programs would send there too. Its log has
  # the command line in it, and so the prompt of `opencode run`.
  shell = ''
    "export OTEL_RESOURCE_ATTRIBUTES=\("orb.name=\(.orb),orb.host=\(.host)" | @sh)
    opencode() {
      OTEL_EXPORTER_OTLP_ENDPOINT=\(.endpoint | @sh) OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf \\
        \(if .prompts then "" else "OPENCODE_LOG_LEVEL=ERROR " end)command opencode \"$@\"
    }"'';

  command = pkgs.writeShellApplication {
    name = "orbs-telemetry";
    runtimeInputs = [
      pkgs.coreutils
      pkgs.jq
    ];
    text = ''
      umask 022
      mkdir -p ${made}
      new=$(mktemp -d ${made}/.new-XXXXXX)
      trap 'rm -r "$new"' EXIT
      file=/var/lib/orbs/telemetry.json
      # At once, so that no agent reads half of it.
      put() {
        if [ -s $file ]; then jq -r "$2" $file; else printf %s "$3"; fi >"$new/$1"
        mv "$new/$1" "${made}/$1"
      }
      put claude.json ${lib.escapeShellArg claude} '{}'
      put codex.toml ${lib.escapeShellArg codex} ""
      put shell ${lib.escapeShellArg shell} ""
      ! command -v orbs-prompt >/dev/null || orbs-prompt
    '';
  };
in
{
  environment.systemPackages = [ command ];
  environment.etc."claude-code/managed-settings.d/50-orbs-telemetry.json".source =
    "${made}/claude.json";
  environment.shellInit = "if [ -r ${made}/shell ]; then . ${made}/shell; fi";
  # At boot, before anyone can log in, and at each switch. Before the prompt, which reads it.
  system.activationScripts.orbs-telemetry = "${lib.getExe command}";
  system.activationScripts.orbs-prompt.deps = [ "orbs-telemetry" ];
}

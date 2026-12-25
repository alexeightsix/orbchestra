{
  buildGoModule,
  installShellFiles,
  lib,
}:
let
  version = "0.1.0";
in
buildGoModule {
  pname = "orbs";
  inherit version;
  ldflags = [ "-X main.version=${version}" ];
  nativeBuildInputs = [ installShellFiles ];

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ../go.mod
      ../go.sum
      ../guide.md
      ../docs/openapi.json
      ./prompt.md
      ../rex
      (lib.fileset.difference (lib.fileset.fileFilter (file: file.hasExt "go") ../.) ../examples) # a module of its own
    ];
  };
  vendorHash = "sha256-n58Qmiv3gik1qkuXQFbQ+soeOQtUz1dUocEAJepqp/E=";

  # Without C, the daemon needs about 15 MB less on Linux: with it, each thread that calls C
  # gets a memory arena of its own, and they stay.
  env.CGO_ENABLED = 0;

  # The Rex plugin runs orbs by its full path.
  postInstall = ''
    mv $out/bin/orbchestra $out/bin/orbs # Go names it after the project
    installShellCompletion --cmd orbs \
      --bash <($out/bin/orbs completion bash) \
      --zsh <($out/bin/orbs completion zsh) \
      --fish <($out/bin/orbs completion fish)
    mkdir -p $out/share/orbs
    cp -r rex $out/share/orbs/rex
    grep -rl @orbs@ $out/share/orbs/rex | while read -r file; do
      substituteInPlace "$file" --replace-fail @orbs@ $out/bin/orbs
    done
  '';

  meta = {
    description = "Disposable NixOS machines for coding agents";
    homepage = "https://github.com/alexeightsix/orbchestra";
    license = lib.licenses.mit;
    mainProgram = "orbs";
    platforms = lib.platforms.unix;
  };
}

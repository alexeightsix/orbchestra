{
  description = "Disposable NixOS machines for coding agents";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.11";

  outputs =
    { self, nixpkgs }:
    let
      inherit (nixpkgs) lib;

      machine =
        system: module:
        lib.nixosSystem {
          modules = [
            module
            { nixpkgs.hostPlatform = system; }
          ];
        };

      host = module: {
        imports = [
          module
          (
            { pkgs, ... }:
            {
              services.orbs.package = lib.mkDefault self.packages.${pkgs.stdenv.hostPlatform.system}.default;
            }
          )
        ];
      };
    in
    {
      packages = lib.genAttrs [ "aarch64-darwin" "aarch64-linux" "x86_64-linux" ] (system: {
        default = nixpkgs.legacyPackages.${system}.callPackage ./nix/package.nix { };
      });
      overlays.default = final: _: { orbs = final.callPackage ./nix/package.nix { }; };

      # For a flake of your own: what makes a machine an orb.
      nixosModules.orbstack = ./nix/orbstack.nix;
      nixosModules.incus = ./nix/incus.nix;

      # For the host: runs the daemon.
      nixosModules.host = host ./nix/host-nixos.nix;
      darwinModules.host = host ./nix/host-darwin.nix;

      # Ready to use, with nothing added.
      nixosConfigurations = {
        orbstack = machine "aarch64-linux" ./nix/orbstack.nix;
        incus = machine "x86_64-linux" ./nix/incus.nix;
        incus-aarch64 = machine "aarch64-linux" ./nix/incus.nix;
      };
    };
}

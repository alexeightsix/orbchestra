# For those without flakes: nix-env -f . -i, or import it.
{
  pkgs ? import <nixpkgs> { },
}:
pkgs.callPackage ./nix/package.nix { }

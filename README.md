# orbs

Disposable NixOS machines for coding agents, in OrbStack on a Mac or Incus on Linux. They are
copies of one machine from a Nix flake, and share one pool of CPU and memory.

[Documentation](https://alexeightsix.github.io/orbs/)

## Install

Add to your system flake:

```nix
inputs.orbs.url = "github:alexeightsix/orbs";
```

**Mac:** install [OrbStack](https://orbstack.dev), open it once, and add these modules to your
[nix-darwin](https://github.com/nix-darwin/nix-darwin) configuration:

```nix
orbs.darwinModules.host
{ services.orbs.enable = true; }
```

**NixOS:** the module sets up Incus.

```nix
orbs.nixosModules.host
{ services.orbs.enable = true; services.orbs.user = "you"; }
```

Then switch: `sudo darwin-rebuild switch --flake .` or `sudo nixos-rebuild switch --flake .`
On NixOS, log out and in again.

## First orb

```sh
orbs create fix-login    # the first one takes a few minutes
orbs shell fix-login
orbs destroy fix-login   # deletes it and everything in it
```

`orbs` alone shows all of it on one screen. `orbs guide` teaches a coding agent to use it.

## Your own machine

1. Make a flake with your tools: [example](https://alexeightsix.github.io/orbs/#machine).
2. Copy [config.example.toml](config.example.toml) to `~/.config/orbs/config.toml`.
3. Set `flake` in it.

## Before you copy a login into an orb

Read [Security](https://alexeightsix.github.io/orbs/#security).

MIT

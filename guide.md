# Orbs, for coding agents

An orb is a disposable NixOS machine. You can install and break anything in it, and the host
stays as it was. Its name is `orb-` and a word; the commands take the word alone too.

## Make one and use it

    orbs create demo                      # returns when it can be used
    orbs run demo uname -a                # one command, as the orb's user, in its home
    orbs run demo sh -c 'cd app && make'  # sh for anything with cd, &&, | or >
    orbs list --json
    orbs destroy demo                     # deletes it and everything in it, without asking

`create` fails with the reason, and leaves no machine. The first one ever takes minutes, later
ones seconds. `orbs run` starts a stopped orb. `orbs shell` needs a terminal: use `run`.

## Files

    tar -cf - app | orbs run demo tar -xf -            # a folder into the orb's home
    orbs run demo cat app/result.txt > result.txt      # a file out

Get code out with `git push` from the orb, or a file at a time as above. **What is neither
pushed nor copied out is lost when the orb is destroyed.**

## Give the agent in it a task

If Claude Code is installed and logged in there, this runs one task without a terminal, and
returns when it is done:

    orbs run demo claude -p "Run the tests in ~/app and fix what fails"

It has none of your context: say everything it needs. Someone who opens `orbs shell demo` gets
what the setting `open` says (`orbs config get open`).

## States and logs

    orbs list                             # each orb and its state
    orbs wait demo                        # until it can be used
    orbs logs demo                        # how it was made and updated, also when it is gone
    orbs update demo                      # applies the current config to it

- `running`, `stopped`: ready. `login`: ready, but not on Tailscale until the user opens a
  link; go on without it.
- `creating`, `updating`, `stopping`, `destroying`: wait.
- `failed`: it couldn't be made and is already removed. Read the logs, then create it again.

## From a program

The same as JSON. Errors go to stderr, with exit status 1.

    orbs api POST /v1/orbs '{"name":"demo"}'      # answers at once: ask until it isn't "creating"
    orbs api GET /v1/orbs/orb-demo                # state, error, log
    orbs api GET /v1/orbs
    orbs api POST /v1/orbs/orb-demo/stop
    orbs api DELETE /v1/orbs/orb-demo

`orbs schema` prints the whole API as an OpenAPI document. `GET /v1/config` describes the
settings: types, defaults, ranges and what is in effect.

## Tools in every orb

Tools for one orb: `nix shell nixpkgs#NAME` in it. For all of them, the user can have a NixOS
module, such as `{ pkgs, ... }: { environment.systemPackages = [ pkgs.ripgrep ]; }`:

    orbs config set module '~/.config/orbs/orb.nix'   # a .nix file, or a folder with default.nix

New orbs have what is in it, others after `orbs update`. It is the user's: ask before you
change it.

## Cores and memory

    orbs api GET /v1/pool                 # what is shared, used and free, and each orb's limits
    orbs config set orbstack.cpu 8        # cores that all orbs share
    orbs config set orbstack.memory 16384 # MiB

With the driver Incus it is `incus.cpu` and `incus.memory`. Less applies within seconds. More
does too, up to what the driver has: OrbStack itself only grows when it restarts, and `waiting`
in the pool says so. Don't restart it, that stops everything in it: ask the user.

Change this only when your task needs it. Tell the user, leave the host enough to stay usable,
and put it back when you are done: set the `configured` numbers that the pool showed before.
On OrbStack `orbs config unset` does not do that, it keeps the size that was set last.

## Rules

- Destroy only orbs that you made, and do it when you are done with them.
- All orbs share the same cores and memory. Make a few, not dozens.
- Give each a name that says what it is for: small letters, digits and dashes.

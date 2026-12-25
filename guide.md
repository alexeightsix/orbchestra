# Orbchestra, for coding agents

Orbchestra makes orbs, and its command is `orbs`. An orb is a disposable NixOS machine. You can install and break anything in it, and the host
stays as it was. All names start with `orb-`. Every command takes both forms: `helper-1` is the
same as `orb-helper-1`.

## Make one and use it

    orbs create demo                      # shows the progress, returns when it can be used
    orbs create                           # without a name: prints the one it got, orb-velvet-comet
    orbs run demo uname -a                # one command, as the orb's user, in its home
    orbs run demo sh -c 'cd app && make'  # sh for anything with cd, &&, | or >
    orbs list --json
    orbs destroy demo                     # deletes it and everything in it, without asking

`create` waits until the orb is ready: some seconds, but minutes for the first one ever and
after a change of the config. If it fails it says why, and leaves no machine. A command that
changes something prints one line when it is done, such as "Deleted orb-demo." `orbs run`
starts a stopped orb. `orbs shell` needs a terminal: use `run`.

In a script: `name=$(orbs create)`, or `orbs create --pattern 'fix-{noun}'`. The setting
`names.pattern` is for all of them.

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

## Move or clone a coding session

    orbs move --from-host demo           # the session of the folder you are in, from the host into an orb
    orbs clone demo try-again            # another orb goes on with the newest session in demo; demo goes on too
    orbs move demo new-home              # the same, then the agent in demo ends and demo stops

The new orb gets the conversation and the project folder, with git history, branch and changes
that are not committed, and the agent goes on in its shell. What git ignores is left out: the
log of the new orb names files like `.env` that were. A clone has a git branch of its own.
`--session ID`, `--folder DIR`, `--agent claude|codex`, `--count N` and `--to HOST` (over ssh)
choose more; the options of `create` work too. Only Claude Code and Codex are supported.

## States and logs

    orbs list                             # each orb and its state
    orbs wait demo                        # until it can be used
    orbs logs demo                        # how it was made and updated, also when it is gone
    orbs update demo                      # applies the current config to it

- `running`, `stopped`: ready. `login`: ready, but not on Tailscale until the user opens a
  link; go on without it.
- `creating`, `updating`, `stopping`, `destroying`: wait.
- `failed`: it couldn't be made and is already removed. Read the logs, then create it again.

## Who did what

    orbs logs --api                       # every call that changed something or failed
    orbs logs --api --orb demo --since 2h # also --by claude, --failed, --all (reads too), -f

It has the commands that were run, with what looks like a secret hidden. Still, give secrets on
stdin or in a file, not in a command. It can't see who uses `orb` or `incus` directly, nor what
happens inside an orb. The machine, the pane and the client's name are what the caller says of
itself, not a proof.

## Destroy it later

    orbs gc demo --in 2h                  # destroyed then; an hour without --in
    orbs gc demo --cancel                 # keep it

The user gets a notification of both. It waits until no terminal in the orb was used for 10
minutes; a tab that is only open doesn't count, and neither does an `orbs run` without a
terminal. Mark an orb when its work is done.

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

Beside other busy orbs, one with a high priority gets twice the part of a normal one, and one
with a low priority half. What the others don't use is there for each of them.

    orbs priority demo high --for 30m     # then normal again
    orbs priority demo                    # shows it
    orbs priority demo normal             # done earlier

Use high only for work that really needs it, always with `--for`, and set it back when you are
done. `orbs create` takes `--priority` and `--for` too, from when the orb is ready. In an orb,
if the user gave you SSH to the host: `ssh HOST orbs priority $(hostname) high --for 30m`.

Change the size of the pool only when your task needs it. Tell the user, leave the host enough to stay usable,
and put it back when you are done: set the `configured` numbers that the pool showed before.
On OrbStack `orbs config unset` does not do that, it keeps the size that was set last.

## Rules

- Destroy only orbs that you made, and do it when you are done with them.
- All orbs share the same cores and memory. Make a few, not dozens.
- Give each a name that says what it is for: small letters, digits and dashes.

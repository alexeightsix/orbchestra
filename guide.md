# Orbchestra, for coding agents

Orbchestra makes orbs, and its command is `orbs`. An orb is a disposable NixOS machine. You can install and break anything in it, and the host
stays as it was. All names start with `orb-`. Every command takes both forms: `helper-1` is the
same as `orb-helper-1`.

## Make one and use it

    orbs create demo                      # shows the progress, returns when it can be used
    orbs create                           # without a name: prints the one it got, orb-velvet-comet
    orbs exec demo uname -a               # one command, as the orb's user, in its home
    orbs exec demo sh -c 'cd app && make' # sh for anything with cd, &&, | or >
    orbs run --rm uname -a                # makes an orb, runs the command in it, deletes the orb
    orbs ls --format json
    orbs rm demo                          # deletes it and everything in it, without asking
    orbs rm $(orbs ls -q)                 # all of them; an orb that runs needs -f

`create` waits until the orb is ready: some seconds, but minutes for the first one ever and
after a change of the config. If it fails it says why, and leaves no machine. A command that
changes something prints the name of what it changed, and nothing else. `orbs exec` starts a
stopped orb. `orbs shell` needs a terminal: use `exec`. Several names at once work for most
commands: `orbs stop a b c`.

`exec` and `run` end with the command's own exit status. 125 is orbs itself that failed, 126 a
program that can't be run, 127 one that isn't found.

In a script: `name=$(orbs create)`, or `orbs create --pattern 'fix-{noun}'`. The setting
`names.pattern` is for all of them.

## Files

    orbs cp app demo:                      # a folder into the orb's home
    orbs cp demo:app/result.txt .          # a file out, into this folder
    orbs exec demo cat app/result.txt > result.txt     # the same, through a command

Folders in the setting `share` (`orbs config get share`) are the host's own, live in every
orb: what you change there changes on the host. Everything else in the orb is its own.

Get code out with `git push` from the orb, or a file at a time as above. **What is neither
pushed nor copied out is lost when the orb is destroyed.**

## SSH

    orbs ssh demo                         # a shell, as the orb's user
    orbs ssh demo -L 8080:localhost:8080  # ssh's own flags go on: here a port of the orb on this one
    orbs ssh demo ls -l                   # everything after the name goes to ssh
    orbs ssh --config >> ~/.ssh/config    # then `ssh orb-demo`, scp, rsync and editors work too

Orbs can't open SSH to each other, unless you turn that on. It applies to all orbs in seconds:

    orbs config set ssh_between_orbs true    # false: off again, and open connections end
    orbs config set ssh_from '["laptop"]'    # while it is off, who may besides this host

It reaches the orb at the address that the driver gives it, or over Tailscale. The host key
is the one that the daemon read in the orb itself.

## Give the agent in it a task

If Claude Code is installed and logged in there, this runs one task without a terminal, and
returns when it is done:

    orbs exec demo claude -p "Run the tests in ~/app and fix what fails"

It has none of your context: say everything it needs. Someone who opens `orbs shell demo` gets
what the setting `open` says (`orbs config get open`).

## Move or clone a coding session

    orbs move --from-host demo           # the session of the folder you are in, from the host into an orb
    orbs clone demo try-again            # another orb goes on with the newest session in demo; demo goes on too
    orbs move demo new-home              # the same, then the agent in demo ends and demo stops
    orbs session ls demo                 # the sessions that there are

The new orb gets the conversation and the project folder, with git history, branch and changes
that are not committed, and the agent goes on in its shell. What git ignores is left out: the
log of the new orb names files like `.env` that were. A clone has a git branch of its own.
`--session ID`, `--folder DIR`, `--agent claude|codex`, `--count N` and `--to HOST` (over ssh)
choose more; the options of `create` work too. Only Claude Code and Codex are supported.

## States and logs

    orbs ls                               # each orb and its state
    orbs wait demo                        # until it can be used
    orbs logs demo                        # how it was made and updated, also when it is gone
    orbs logs -f --since 10m demo         # goes on with each new line; also -n 50 for the last 50
    orbs rebuild demo                     # applies the current config to it
    orbs restart demo                     # stops it and starts it again; it keeps its name and priority

- `running`, `stopped`: ready. `login`: ready, but not on Tailscale until the user opens a
  link; go on without it.
- `creating`, `updating`, `stopping`, `restarting`, `destroying`: wait.
- `failed`: it couldn't be made and is already removed. Read the logs, then create it again.

## Who did what

    orbs events                           # every call that changed something or failed
    orbs events --filter orb=demo --since 2h   # also --filter by=claude, --filter failed=true, -a (reads too), -f

It has the commands that were run, with what looks like a secret hidden. Still, give secrets on
stdin or in a file, not in a command. It can't see who uses `orb` or `incus` directly, nor what
happens inside an orb. The machine, the pane and the client's name are what the caller says of
itself, not a proof.

## Destroy it later

    orbs gc demo --in 2h                  # destroyed then; an hour without --in
    orbs gc demo --cancel                 # keep it

The user gets a notification of both. It waits until no terminal in the orb was used for 10
minutes; a tab that is only open doesn't count, and neither does an `orbs exec` without a
terminal. Mark an orb when its work is done.

## From a program

The same as JSON. Errors go to stderr, with exit status 1.

    orbs api POST /v1/orbs '{"name":"demo"}'      # answers at once: ask until it isn't "creating"
    orbs api GET /v1/orbs/orb-demo                # state, error, log
    orbs api GET '/v1/orbs/orb-demo/logs?follow=true'   # the log as a stream, until you close it
    orbs api GET /v1/orbs
    orbs api POST /v1/orbs/orb-demo/stop
    orbs api DELETE /v1/orbs/orb-demo

`orbs system schema` prints the whole API as an OpenAPI document. `GET /v1/config` describes the
settings: types, defaults, ranges and what is in effect.

## Tools in every orb

Tools for one orb: `nix shell nixpkgs#NAME` in it. For all of them, the user can have a NixOS
module, such as `{ pkgs, ... }: { environment.systemPackages = [ pkgs.ripgrep ]; }`:

    orbs config set module '~/.config/orbs/orb.nix'   # a .nix file, or a folder with default.nix

New orbs have what is in it, others after `orbs rebuild`. It is the user's: ask before you
change it.

## Cores and memory

    orbs pool inspect                     # what is shared, used and free, and each orb's limits
    orbs stats                            # what each orb uses and may use
    orbs pool set --cores 8 --memory 16384   # cores and MiB that all orbs share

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
On OrbStack `orbs config unset orbstack.cpu` does not do that, it keeps the size that was set last.

## Rules

- Destroy only orbs that you made, and do it when you are done with them.
- All orbs share the same cores and memory. Make a few, not dozens.
- Give each a name that says what it is for: small letters, digits and dashes.

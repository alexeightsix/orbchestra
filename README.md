# How I run coding agents in machines I can throw away

A coding agent is most useful when it can run commands without asking. On my own computer, that means it can also delete
my files, change the system and use every login I have. And when several agents build at once, they take all the CPU and
memory, and I wait.

So I give each agent a machine of its own. I make it for one task, and destroy it when the task is done. I wrote a small
tool for that, Orbchestra. Its machines are called orbs, and the command is `orbs`.

## What it looks like in Rex

[Rex](https://www.superlogical.com/rex) is a new terminal from the team behind Ghostty. Its sessions keep running when I
disconnect, any of my devices can pick them up, and programs can drive it. Its makers want it to grow into "the multiplexer for
all work", for people and agents on any machine. I see orbs as the machines behind that: a place to work that appears when an
agent needs one. Next I want to [set what each orb may reach and do](V2.md).

I live in Rex, so the orbs live there too. I open a new
tab in the session called Orbs, and it becomes an orb with an agent in it. When the orb goes away, so does its tab. The first tab
always shows what every orb uses, and the total:

<img src="docs/images/rex-resources.png" width="730" alt="The Resources tab in Rex: the total CPU, memory and load, and a card with graphs for each orb">

When I hover over a tab, I see the same numbers for that orb. From the command palette I can make an orb, go to one, move
a coding session into one, or have one destroyed later. And
[my own hooks](https://alexeightsix.github.io/orbchestra/#rexhooks) can run when something happens to an orb: give the agent
its first task when the machine is ready, or play a sound when making it failed.
[How to turn it on](https://alexeightsix.github.io/orbchestra/#rexinstall) is in the docs.

Rex is optional. The same orbs are on one screen in any terminal, with the command `orbs`:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/ui-dark.png">
  <img src="docs/images/ui-light.png" width="730" alt="The orbs command: the pool and each orb, with its state, priority, cores and memory">
</picture>

## One task, one machine

I create an orb, let an agent loose in it, and delete it with everything in it when the work is done.

The [first one](https://alexeightsix.github.io/orbchestra/#first) takes a few minutes. After that it takes seconds,
because each new orb is a copy of a finished one.

An orb is a full NixOS machine, in OrbStack on a Mac or Incus on Linux. The agent can install packages, start databases
and break things. If it does, I make another. The work leaves through Git: the agent pushes a branch before I delete
the orb. If I forget which orbs are done, I can tell one to
[delete itself later](https://alexeightsix.github.io/orbchestra/#later).

## The machine is a text file

What is in an orb is [written down in Nix](https://alexeightsix.github.io/orbchestra/#machine): the tools, the services
and the user.

When an agent misses a tool, I add a line, and every new orb has it. Nobody has to remember how a machine was set up, and
the ones on my Mac and on my server have the same tools.

## Many agents, one computer

All orbs share [one pool of CPU and memory](https://alexeightsix.github.io/orbchestra/#pool). An agent that works alone may
use every core. When others get busy, they get equal shares, and one that waits for me takes almost nothing. If something
is urgent, I give it [priority](https://alexeightsix.github.io/orbchestra/#priority) for a while.

The pool can also shrink while [an app I choose](https://alexeightsix.github.io/orbchestra/#key-busy_app) is open. That is meant for
music software like Ableton Live, which can't wait for a core.

## Changing my mind halfway

Sometimes a task starts on my own computer, and only then turns out to be a job for an orb.
I can [move the coding session](https://alexeightsix.github.io/orbchestra/#session) into one: the conversation, the branch,
and the changes I haven't committed. I can also clone a session, to try a second idea from the same point.

## What it does not protect

An orb doesn't see my files, unless I [share a folder](https://alexeightsix.github.io/orbchestra/#shared), and it can't run
commands on my computer. That is good protection against mistakes. It is not protection against hostile code:

- Orbs are containers, and share a kernel.
- They have the internet. They can also reach each other, though
  [SSH between them](https://alexeightsix.github.io/orbchestra/#key-ssh_between_orbs) is off unless I turn it on.
- Any login I copy into an orb can be read by whatever runs there.

Read [Security](https://alexeightsix.github.io/orbchestra/#security) before you copy a login into one.

## It grew

It began as a shell script tied to one terminal. Now it is a daemon with an
[HTTP API](https://alexeightsix.github.io/orbchestra/#api), and the command is only one of its clients. The
Rex plugin is another.
[An example](https://alexeightsix.github.io/orbchestra/#linear) watches Linear, and starts an agent for each ticket with
the label `orb`. Agents can [make orbs themselves](https://alexeightsix.github.io/orbchestra/#agents), too.

## Try it

It runs on a Mac with Apple silicon, Ubuntu, Debian and Fedora. The [setup script](setup.sh) shows its plan and asks before
it changes anything. If you already use nix-darwin or NixOS, add
[the module](https://alexeightsix.github.io/orbchestra/#install) instead.

The rest is in the [documentation](https://alexeightsix.github.io/orbchestra/):
[commands](https://alexeightsix.github.io/orbchestra/#commands),
[settings](https://alexeightsix.github.io/orbchestra/#config),
[Tailscale](https://alexeightsix.github.io/orbchestra/#tailscale) and
[hooks](https://alexeightsix.github.io/orbchestra/#rexhooks).

## TL;DR: every feature

**Machines**
- Disposable NixOS containers, built from one flake or one NixOS module
- Drivers: OrbStack (macOS), Incus (Linux), behind one Go interface
- Copied from a prebuilt base; `rebuild` applies config changes to orbs that exist
- create, run, start, stop, restart, rename, inspect, wait, prune, rm
- Generated names, from your own pattern and words
- A half-made orb is removed by itself; its log stays

**Pool**
- CPU and memory limits divided again every 5 seconds, by real use
- Priorities, with an optional time limit
- Disk limit: a warning from 80% on, a notification when full, and no new orbs until some are deleted
- `busy_app`: fewer cores for orbs while a chosen host program runs
- CPU, memory and load per orb and in total, live

**Coding sessions**
- Move or clone one between host, orbs and other hosts: conversation, Git history, branch, uncommitted changes
- Claude Code, and Codex in part; files checked by SHA-256
- Shells survive a closed terminal; `open` starts your agent in a new one

**Cleanup**
- `gc`: delete after a set time, or keep after all
- Waits until the orb's terminals are idle; an optional command can veto

**Files and access**
- Shared folders, live and read-write; files copied into each orb's home
- `orbs ssh` through the driver, with no open port; `orbs cp`
- SSH between orbs off by default, enforced in each orb with iptables; allowlist for your other machines
- Optional Tailscale: each orb joins your tailnet, by itself with a key

**API**
- Go daemon, HTTP over a unix socket, OpenAPI document for generating clients
- `exec` with captured stdout, stderr and exit code
- Log of every change: who, what, which orb, how long, how it ended

**Agents**
- `orbs guide` teaches an agent to make and use orbs
- Your own prompt for agents in orbs: for all, or for one agent
- Tokens, cost and models of Claude Code, Codex and OpenCode to one OpenTelemetry receiver, such as OpenLIT; prompts stay out unless you turn them on

**Rex plugin**
- A tab per orb, synced both ways on rename
- Resources tab with graphs; usage when you hover over a tab
- Palette actions, notifications, and Lua hooks for 12 events
- `dev.orbs.orbs` block: the API as methods, for agents

**Interface and setup**
- Full-screen terminal UI; Docker-like CLI; completion for zsh, bash and fish
- Setup script with dry run, update and uninstall; nix-darwin and NixOS modules

**Not there yet**
- Permissions per orb, set in a Rex pane; an MCP server: [planned for v2](V2.md)

MIT license.

# Orbchestra

Orbchestra runs coding agents in orbs: disposable NixOS machines, in OrbStack on a Mac or Incus
on Linux. You describe one machine, every orb is a copy of it, and all of them share one pool of
CPU and memory. The command is `orbs`.

**[Documentation](https://alexeightsix.github.io/orbchestra/)**

## Install

On a Mac with Apple silicon (macOS 15 or newer), Ubuntu (24.04 or newer), Debian (13 or newer)
or Fedora:

```sh
curl -fsSLO https://raw.githubusercontent.com/alexeightsix/orbchestra/main/setup.sh
bash setup.sh
```

It shows its plan and asks before it changes anything. `bash setup.sh --dry-run` only shows it.
On Linux, restart the computer once afterwards.

With your own Nix configuration:

- nix-darwin: [without a flake](https://alexeightsix.github.io/orbchestra/#mac-nix-darwin),
  [with a flake](https://alexeightsix.github.io/orbchestra/#mac-flake)
- NixOS: [without a flake](https://alexeightsix.github.io/orbchestra/#nixos),
  [with a flake](https://alexeightsix.github.io/orbchestra/#nixos-flake)

## First orb

```sh
orbs create fix-login
orbs shell fix-login
```

The first `create` takes a few minutes, later ones seconds.

## Commands

| | |
| --- | --- |
| `orbs` | all of it on one screen |
| `orbs create [NAME]` | make an orb; without a name it gets one, like `orb-velvet-comet` |
| `orbs shell NAME` | open its shell |
| `orbs run NAME CMD...` | run a command in it |
| `orbs list` | the orbs |
| `orbs top` | what each one uses, live |
| `orbs priority NAME high --for 30m` | a bigger part of the pool, for a time |
| `orbs logs NAME` | how it was made, also when it is gone |
| `orbs gc NAME --in 2h` | destroy it later |
| `orbs destroy NAME` | delete it and everything in it, now |

[All commands](https://alexeightsix.github.io/orbchestra/#commands)

## Your own tools

1. Write a NixOS module, for example `~/.config/orbs/orb.nix`:

   ```nix
   { pkgs, ... }:
   {
     environment.systemPackages = [ pkgs.nodejs pkgs.ripgrep ];
   }
   ```

2. `orbs config set module '~/.config/orbs/orb.nix'`

New orbs have it. For one that exists: `orbs update NAME`.
[More, and with a flake](https://alexeightsix.github.io/orbchestra/#machine)

Before you copy a login into an orb, read
[Security](https://alexeightsix.github.io/orbchestra/#security).

## Rex

With the plugin for [Rex](https://www.superlogical.com/rex) you get:

- A tab for each orb. It appears and goes away by itself, and follows renames.
- In the command palette: **New Orb…**, **Go to Orb…**, **Destroy Orb…**,
  **Destroy Orb Later…**, **Orb Priority…**, **Orbs…**, **Orb Usage**, **Orb Prompt…**,
  **Orb Settings…**, **Edit Orb Hooks…** and **Tell Agent About Orbs**.
- A [block for agents](https://alexeightsix.github.io/orbchestra/#byblock) (Rex 1.1 or newer).
- The orbs of [another computer](https://alexeightsix.github.io/orbchestra/#rexremote), in a Rex
  session on it (Rex 1.1 or newer).

The setup script turns it on. Otherwise:

**nix-darwin or NixOS.** Add this, with the path that `which rex` prints, and switch:

```nix
services.orbs.rex.enable = true;
services.orbs.rex.command = "/etc/profiles/per-user/you/bin/rex";
```

Add this to `~/.config/rex/init.lua`, and run `rex config reload`:

```lua
dofile("/run/current-system/sw/share/orbs/rex/orbs.lua")
```

**Nix profile.** Add this to `~/.config/rex/init.lua`, and run `rex config reload`:

```lua
dofile(os.getenv("HOME") .. "/.nix-profile/share/orbs/rex/orbs.lua")
```

Keep this running, only once, beside `orbs serve`:

```sh
rex do ~/.nix-profile/share/orbs/rex/watch.lua --all
```

**Hooks** (optional). Your own Lua runs when something happens to an orb. Open
`~/.config/rex/orbs-hooks.lua` with **Edit Orb Hooks…** in the palette, and save it: it is read again
by itself. Without the file nothing happens.

```lua
local orbs = ...

orbs.on("ready", function(orb)
  orb:tell("Run the tests in ~/app, and fix what fails.")
end)

orbs.on("failed", function(orb, reason)
  rex.exec({ "afplay", "/System/Library/Sounds/Basso.aiff" })
end)
```

| Event | When | Also gets |
| --- | --- | --- |
| `creating` | Someone asked for a new orb. | |
| `ready` | It was made, and can be used. | |
| `failed` | Making or updating it failed. | Why. |
| `login` | It needs its Tailscale link to be opened. | |
| `started` | It was started, or woken by a shell or a command. | |
| `stopped` | It was stopped. | |
| `renamed` | It has a new name. | The old name. |
| `updated` | An update of it ended well. | |
| `destroyed` | It is gone, by hand or after its time. | |
| `marked` | It will be destroyed later. | After how long, if it was said. |
| `kept` | That mark was taken away. | |
| `priority` | Its priority was set, or its time ran out. | The priority now. |
| `any` | Each of these. | The event comes first. |

A hook comes after the event: it can't refuse a step. It gets the orb as `orbs list --json` has it.
`orb:run(...)` runs a command in it, and `orb:tell(text)` gives the agent in it a task. All of Rex's
Lua works. A hook that fails is in the log of the plugin, and the others still run. What a hook runs
or sleeps is ended after 20 seconds, but a loop in Lua itself can't be.

**Let agents in orbs use the host's Rex** (optional). This is plain SSH that you set up:

1. Turn on SSH on the host, with `rex` and `orbs` in the path of an SSH login.
2. Make a key for this, and let it log in to the host:

   ```sh
   ssh-keygen -t ed25519 -N "" -f ~/.ssh/orbs-host
   cat ~/.ssh/orbs-host.pub >> ~/.ssh/authorized_keys
   ```

3. Copy it into orbs, in `~/.config/orbs/config.toml`. New orbs get it, others when their shell is opened.

   ```toml
   [copy]
   "~/.ssh/orbs-host" = ".ssh/id_ed25519"
   ```

4. In an orb, with an address of the host that the orb can reach:

   ```sh
   ssh you@HOST rex list
   ssh you@HOST orbs list
   ```

An agent can then do on the host whatever you can.

## For agents

`orbs guide` prints a short text that teaches a coding agent to make and use orbs. Put this in
its `CLAUDE.md` or `AGENTS.md`:

```text
You can make disposable NixOS machines (orbs) for your work. Run `orbs guide` to see how.
```

[More](https://alexeightsix.github.io/orbchestra/#agents)

## Build on it

Everything goes through an [HTTP API](https://alexeightsix.github.io/orbchestra/#api), and there is a
Go package for it:

```sh
go get github.com/alexeightsix/orbchestra
```

<!-- sdk -->
```go
orbs := client.New()
orb, err := orbs.Create(ctx, "eng-123") // returns when it can be used
output, err := orb.Run(ctx, "uname", "-a")
err = orb.Delete(ctx)
```
<!-- end -->

**Example: Linear.** A ticket with the label `orb` gets an orb with Claude Code working on it. An
hour after the ticket is closed, the orb is deleted. These are the parts that use Orbchestra, from
[examples/linear/main.go](examples/linear/main.go):

<!-- linear -->
```go
func main() {
	ctx := context.Background()
	orbs := client.New()
	for {
		tickets, err := ticketsWithLabel(ctx, "orb")
		if err != nil {
			log.Print("can't read the tickets: ", err)
		}
		for _, ticket := range tickets {
			if err := update(ctx, orbs, ticket); err != nil {
				log.Printf("%s: %v", ticket.Identifier, err)
			}
		}
		time.Sleep(time.Minute)
	}
}

// update makes, marks or keeps the ticket's orb, whichever the ticket needs now.
func update(ctx context.Context, orbs *client.Client, ticket Ticket) error {
	orb, err := orbs.Get(ctx, ticket.orbName())
	if client.IsNotFound(err) {
		if ticket.isClosed() {
			return nil
		}
		return startAgent(ctx, orbs, ticket)
	}
	if err != nil {
		return err
	}

	if ticket.isClosed() && !orb.WillBeDeleted() {
		return orb.DeleteIn(ctx, time.Hour)
	}
	if !ticket.isClosed() && orb.WillBeDeleted() { // it was opened again
		return orb.Keep(ctx)
	}
	return nil
}

// startAgent makes the orb and returns when the agent has begun.
func startAgent(ctx context.Context, orbs *client.Client, ticket Ticket) error {
	log.Printf("%s: making %s", ticket.Identifier, ticket.orbName())
	orb, err := orbs.Create(ctx, ticket.orbName())
	if err != nil {
		return err
	}
	task := fmt.Sprintf(`Work on the ticket below. Commit your work and push it to a new branch:
this machine is deleted when the ticket is closed.

%s: %s
%s

%s`, ticket.Identifier, ticket.Title, ticket.URL, ticket.Description)
	return orb.StartInShell(ctx, "claude", task)
}
```
<!-- end -->

Run it with a personal API key from Linear's settings:

```sh
LINEAR_API_KEY=lin_api_... go run ./examples/linear
```

- It is a sketch. The first lines of the file say what it leaves out.
- Whoever can add the label or edit such a ticket tells the agent what to do, with every login
  that your orbs have.

## License

MIT

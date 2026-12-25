# Orbchestra

Every coding agent gets a machine of its own, and yours stays yours. Orbchestra makes each one an orb: a disposable NixOS
machine for a task, in OrbStack on a Mac or Incus on Linux, made in seconds from one description and thrown away after.
All orbs share one pool of CPU and memory. The command is `orbs`.

**[Documentation](https://alexeightsix.github.io/orbchestra/)**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/ui-dark.png">
  <img src="docs/images/ui-light.png" width="730" alt="The orbs command: the pool and each orb, with its state, priority, cores and memory">
</picture>

## Install

On a Mac with Apple silicon (macOS 15 or newer), Ubuntu (24.04 or newer), Debian (13 or newer)
or Fedora:

```sh
curl -fsSLO https://raw.githubusercontent.com/alexeightsix/orbchestra/main/setup.sh
bash setup.sh
```

It shows its plan and asks before it changes anything. `bash setup.sh --dry-run` only shows it.

What you still do by hand:

- Mac: open OrbStack, Rex and Tailscale once, accept their terms, and sign in to Tailscale.
- Linux: restart the computer once, and sign in to Tailscale with `sudo tailscale up`.

A Mac that is used as a server must be set not to sleep (System Settings, Energy).

Later: `bash setup.sh --update` upgrades Orbchestra, and `bash setup.sh --uninstall` removes what the script added.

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

| Command | What it does |
| --- | --- |
| `orbs` | All of it on one screen |
| `orbs create [NAME]` | Make an orb; without a name it gets one, like `orb-velvet-comet` |
| `orbs shell NAME` | Open its shell |
| `orbs exec NAME CMD...` | Run a command in it |
| `orbs run --rm CMD...` | Make an orb, run a command in it, delete it |
| `orbs ssh NAME` | Open SSH to it |
| `orbs cp app NAME:` | Copy a folder into it; `orbs cp NAME:app .` takes one out |
| `orbs move --from-host [NEW]` | The coding session of this folder goes on in a new orb |
| `orbs clone NAME [NEW]` | Another orb goes on with an orb's coding session |
| `orbs ls` | The orbs |
| `orbs stats -f` | What each one uses, live |
| `orbs priority NAME high --for 30m` | A bigger part of the pool, for a time |
| `orbs logs -f NAME` | How it was made, also when it is gone |
| `orbs gc NAME --in 2h` | Delete it later |
| `orbs rm NAME` | Delete it and everything in it, now (`-f` if it runs) |

Groups have the same verbs: `orbs base ls`, `orbs pool inspect`, `orbs config ls`, `orbs prompt
get`, `orbs session ls`, `orbs system info`. `orbs COMMAND --help` shows each one.
Completion for zsh, bash and fish comes with the Nix package: `orbs completion zsh` makes it by hand.

[All commands](https://alexeightsix.github.io/orbchestra/#commands)

## Move a coding session

1. Go to the project folder on your computer.
2. Run `orbs move --from-host fix-login`.
3. Open the tab `fix-login`: Claude Code goes on there, with the conversation, the branch and the changes that were not committed.

`orbs clone NAME` does the same from an orb, and the original keeps working.
[More](https://alexeightsix.github.io/orbchestra/#session)

## Your own tools

1. Write a NixOS module, for example `~/.config/orbs/orb.nix`:

   ```nix
   { pkgs, ... }:
   {
     environment.systemPackages = [ pkgs.nodejs pkgs.ripgrep ];
   }
   ```

2. `orbs config set module '~/.config/orbs/orb.nix'`

New orbs have it. For one that exists: `orbs rebuild NAME`.
[More, and with a flake](https://alexeightsix.github.io/orbchestra/#machine)

## Shared folders

A folder of the host that is live in every orb, read-write, as with Docker or OrbStack:

```toml
share = ["~/datasets"]                # at the same path in the orb; "/here:/there" for another

[orbstack]
share = ["/Volumes/disk:/mnt/disk"]   # only on the Mac

[incus]
share = ["/mnt/disk"]                 # only with Incus
```

The host user's files are the orb user's there. An orb gets them when it starts, and one that
isn't there then is left out, with a line in the orb's log.
[More](https://alexeightsix.github.io/orbchestra/#shared)

Before you copy a login into an orb, read
[Security](https://alexeightsix.github.io/orbchestra/#security).

## Rex

With the plugin for [Rex](https://www.superlogical.com/rex) you get:

- A tab for each orb. It appears and goes away by itself, and follows renames.
- In the command palette: **New Orb…**, **Go to Orb…**, **Destroy Orb…**,
  **Destroy Orb Later…**, **Move Session…**, **Clone Session…**, **Orb Priority…**, **Orbs…**,
  **Orb Usage**, **Orb Prompt…**, **Orb Settings…**, **Edit Orb Hooks…** and **Tell Agent About Orbs**.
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

Keep this running, only once, beside `orbs system serve`:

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

A hook comes after the event: it can't refuse a step. It gets the orb as `orbs api GET /v1/orbs` has it.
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
   ssh you@HOST orbs ls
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

Everything goes through an [HTTP API](https://alexeightsix.github.io/orbchestra/#api) on a unix
socket. There is no client library: make one for your language from the OpenAPI document.

```sh
orbs system schema > openapi.json    # or download it from the site
```

Give it to a generator, and tell the client's HTTP library to connect to the socket,
`~/.local/state/orbs/api.sock` (or `ORBS_SOCKET`). The documentation has a tested example each
for [Go, TypeScript and Python](https://alexeightsix.github.io/orbchestra/#client-code). For a
daemon on another computer, forward its socket over SSH.

**Example: Linear.** A ticket with the label `orb` gets an orb with Claude Code working on it. An
hour after the ticket is closed, the orb is deleted. These are the parts that use Orbchestra, from
[examples/linear/main.go](examples/linear/main.go):

<!-- linear -->
```go
func main() {
	ctx := context.Background()
	orbs := connectToOrbs()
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
func update(ctx context.Context, orbs *Orbs, ticket Ticket) error {
	orb, err := orbs.get(ctx, ticket.orbName())
	if isNotFound(err) {
		if ticket.isClosed() {
			return nil
		}
		return startAgent(ctx, orbs, ticket)
	}
	if err != nil {
		return err
	}

	willBeDeleted := orb.GcAt != nil
	if ticket.isClosed() && !willBeDeleted {
		return orbs.deleteIn(ctx, orb.Name, time.Hour)
	}
	if !ticket.isClosed() && willBeDeleted { // it was opened again
		return orbs.keep(ctx, orb.Name)
	}
	return nil
}

// startAgent makes the orb and returns when the agent has begun.
func startAgent(ctx context.Context, orbs *Orbs, ticket Ticket) error {
	log.Printf("%s: making %s", ticket.Identifier, ticket.orbName())
	orb, err := orbs.create(ctx, ticket.orbName())
	if err != nil {
		return err
	}
	task := fmt.Sprintf(`Work on the ticket below. Commit your work and push it to a new branch:
this machine is deleted when the ticket is closed.

%s: %s
%s

%s`, ticket.Identifier, ticket.Title, ticket.URL, ticket.Description)
	return orbs.startInShell(ctx, orb.Name, "claude", task)
}
```
<!-- end -->

Run it with a personal API key from Linear's settings:

```sh
cd examples/linear
go generate    # makes its client of the API
LINEAR_API_KEY=lin_api_... go run .
```

- It is a sketch. The first lines of the file say what it leaves out.
- Whoever can add the label or edit such a ticket tells the agent what to do, with every login
  that your orbs have.

## License

MIT

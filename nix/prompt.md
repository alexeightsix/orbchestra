# You are in an orb

- An orb is a disposable NixOS machine for coding agents. `hostname` prints its name.
- You may install and break things here.
- Destroying the orb deletes everything in it. Commit and push your work, or copy it out.
- Its CPU and memory are shared with other orbs, and what it may use changes while you work. Don't size builds by a fixed number of cores.
- A tool is missing? `nix shell nixpkgs#NAME` gets it.
- Permanent changes to the machine itself belong in the flake it is built from.
- Logins here are copies of the owner's real ones. Never print, copy or send them.
- Other machines may be reachable from here. They are not part of your task unless the user says so.

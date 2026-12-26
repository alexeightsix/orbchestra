-- Your own Lua, run after something happens to an orb. Save this file, and it is read again.
-- A hook comes after the event: it can't stop or change a step.
-- Events: creating, ready, failed, login, started, stopped, renamed, updated, destroyed,
-- marked, kept, priority, and any. The documentation of Orbchestra (Rex, Hooks) says what each is for.
--
-- To use an example, take the -- off its lines. Everything of Rex's Lua works here.
local orbs = ...

-- When an orb is ready, give the agent in it a task. orb:run(...) runs a command in it.
-- orbs.on("ready", function(orb)
--   orb:tell("Run the tests in ~/app, and fix what fails.")
-- end)

-- A sound when an orb fails, on a Mac. The reason is the second thing a hook gets.
-- orbs.on("failed", function(orb, reason)
--   rex.log("warn", orb.name .. " failed: " .. reason)
--   rex.exec({ "afplay", "/System/Library/Sounds/Basso.aiff" })
-- end)

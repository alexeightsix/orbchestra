-- Orbs in Rex's command palette. One line in init.lua turns it on:
--
--   dofile("/run/current-system/sw/share/orbs/rex/orbs.lua")
--
-- The actions are for the machine that holds the focused session. The Rex apps run the
-- init.lua of the computer they are on, so to use the orbs of another machine, this has to
-- be loaded here too, with the orbs package but without its daemon.
-- watch.lua opens the tabs, on the machine with the orbs.
local orbs = "@orbs@"
local session = "Orbs" -- also in watch.lua and open

local installed = io.open(orbs)
if not installed then return end
installed:close()

-- block.lua is a block type, which Rex has since 1.1.
if rex.plugin then
  local path = package.path
  package.path = debug.getinfo(1, "S").source:match("^@?(.-)[^/]*$") .. "?.lua;" .. path
  rex.plugin{ name = "dev.orbs", module = "block" }
  package.path = path
end

local function run(ctx, ...)
  local r, err
  if not ctx.server then
    r, err = rex.exec({ orbs, ... }, { timeout = 25 })
  elseif rex.exec.session then
    r, err = rex.exec.session({ "orbs", ... }, { timeout = 25 })
  else
    error("The orbs of another machine need Rex 1.1 on this one.", 0)
  end
  if not r then error(err, 0) end
  if r.timed_out then error("Orbs is still working on it.", 0) end
  if not r.ok then
    local why = r.output or r.stderr
    error((why:gsub("^orbs: ", ""):gsub("%s+$", "")), 0)
  end
  return r.output or r.stdout
end

-- body is JSON text.
local function api(ctx, method, path, body)
  return rex.json.decode(run(ctx, "api", method, path, body))
end

local function find(name)
  local all, err = rex.call("session.list")
  if not all then error(err, 0) end
  for _, s in ipairs(all.sessions or {}) do
    if s.label == session then
      local of = { session_id = s.session_id }
      local found = rex.call("session.list_blocks", of)
      -- Rex 1.0 answers only a client that is attached to the session.
      if not found and rex.call("session.attach", of) then found = rex.call("session.list_blocks", of) end
      for _, b in ipairs(found and found.blocks or {}) do
        if b.label == name and b.window_id then return s.session_id, b.window_id end
      end
    end
  end
end

-- Only watch.lua opens tabs: two programs doing it would open some twice.
local function go(name)
  for _ = 1, 40 do
    local id, window = find(name)
    if id then
      rex.client.queue("session.select", { session_id = id, window_id = window })
      return
    end
    rex.exec{ "sleep", "0.25" }
  end
  error(name .. " got no tab. Is rex/watch.lua running?", 0)
end

local function action(name, title, keywords, fn)
  rex.action{ name = name, title = title, category = "Orbs", keywords = "orb machine vm " .. keywords, run = fn }
end

-- The orb that someone picks.
local function pick(ctx, title)
  local items, found = {}, {}
  for _, o in ipairs(api(ctx, "GET", "/v1/orbs")) do
    items[#items + 1] = { id = o.name, icon = "server", detail = o.state }
    found[o.name] = o
  end
  if #items == 0 then error("There are no orbs. Make one with New Orb…", 0) end
  local name = rex.ui.pick{ title = title, items = items }
  return name and found[name]
end

action("orb_new", "New Orb…", "create", function(ctx)
  local name = rex.ui.input{ title = "New Orb", placeholder = "xyz makes orb-xyz", confirm = "Create" }
  if not name or name == "" then return end
  go(api(ctx, "POST", "/v1/orbs", rex.json.encode{ name = name }).name)
end)

action("orb_open", "Go to Orb…", "connect shell start", function(ctx)
  local orb = pick(ctx, "Go to Orb")
  if not orb then return end
  if orb.state == "failed" and not find(orb.name) then
    error(orb.name .. " failed: " .. orb.error, 0)
  end
  if orb.state == "stopped" then api(ctx, "POST", "/v1/orbs/" .. orb.name .. "/start") end
  go(orb.name)
end)

action("orb_destroy", "Destroy Orb…", "delete remove", function(ctx)
  local orb = pick(ctx, "Destroy Orb")
  if not orb then return end
  local sure = rex.ui.pick{
    title = "Destroy " .. orb.name .. " and everything in it?",
    items = { { id = "no", title = "Keep it" }, { id = "yes", title = "Destroy " .. orb.name } },
  }
  if sure == "yes" then api(ctx, "DELETE", "/v1/orbs/" .. orb.name) end
end)

-- Opens `orbs ...` in a floating panel over the current window, or closes it.
local function panel(ctx, label, bounds, ...)
  local view, err = rex.session.view{}
  if not view then error(err, 0) end
  for _, w in ipairs(view.windows or {}) do
    for _, layer in ipairs(w.window_id == view.active_window_id and w.layers or {}) do
      for _, b in ipairs(layer.kind ~= "tiled" and layer.blocks or {}) do
        if b.label == label then
          rex.call("block.close", { session_id = view.session_id, block_id = b.block_id })
          return
        end
      end
    end
  end
  run(ctx, "list") -- says why, if there are no orbs to show here
  -- Enter in the full UI goes to the orb's tab. The script for it is in the package,
  -- next to the orbs of the machine this runs on.
  local start = [[bin=$(readlink -f "$(command -v "$0")")
export ORBS_OPEN="${bin%/bin/*}/share/orbs/rex/open"
"$0" "$@" || { echo "Press Enter to close."; read -r _; }]]
  local ok
  ok, err = rex.session.new_layer{
    bounds = bounds,
    focus = true,
    layout = { block = {
      flavor = "com.superlogical.terminal.shell",
      label = label,
      options = { command = { "sh", "-c", start, ctx.server and "orbs" or orbs, ... } },
    } },
  }
  if not ok then error(err, 0) end
end

local large = { 0.05, 0.05, 0.9, 0.9 }

action("orbs", "Orbs…", "list manage rename stop update logs", function(ctx) panel(ctx, "Orbs", large) end)
action("orb_usage", "Orb Usage", "cpu memory cores allocation top", function(ctx)
  panel(ctx, "Orb Usage", { 0.15, 0.25, 0.7, 0.4 }, "top")
end)

action("orb_prompt", "Orb Prompt…", "base instructions claude codex agent", function(ctx)
  local all = api(ctx, "GET", "/v1/prompt")
  local set = { everyone = not all.default }
  local items = { { id = "everyone", title = "Everyone", detail = all.default and "default" or "changed" } }
  for _, p in ipairs(all.providers or {}) do
    set["for " .. p.name] = p.set
    items[#items + 1] = { id = "for " .. p.name, title = p.name, detail = p.set and "set" or "not set" }
  end
  local who = rex.ui.pick{ title = "Orb Prompt", items = items }
  if not who then return end
  local provider = who:match("^for (.+)")
  local what = "edit"
  if set[who] then
    what = rex.ui.pick{
      title = "Prompt for " .. (provider or "everyone"),
      items = { { id = "edit", title = "Edit it…" }, { id = "reset", title = "Back to the default" } },
    }
  end
  if what == "reset" then
    api(ctx, "DELETE", "/v1/prompt" .. (provider and "/" .. provider or ""))
  elseif what == "edit" and provider then
    panel(ctx, "Orb Prompt", large, "prompt", "edit", "--for", provider)
  elseif what == "edit" then
    panel(ctx, "Orb Prompt", large, "prompt", "edit")
  end
end)

local function show(value)
  if type(value) ~= "table" then return value == "" and "empty" or tostring(value) end
  local parts = {}
  for k, v in pairs(value) do parts[#parts + 1] = type(k) == "number" and tostring(v) or k .. " → " .. tostring(v) end
  table.sort(parts)
  return #parts == 0 and "empty" or table.concat(parts, ", ")
end

action("orb_settings", "Orb Settings…", "config preferences options", function(ctx)
  local items, found = {}, {}
  for _, s in ipairs(api(ctx, "GET", "/v1/config")) do
    items[#items + 1] = { id = s.key, subtitle = s.description, detail = show(s.value) .. (s.set and "" or " (default)") }
    found[s.key] = s
  end
  local key = rex.ui.pick{ title = "Orb Settings", items = items }
  local s = key and found[key]
  if not s then return end

  local choices = {}
  for _, c in ipairs(s.type == "bool" and { "true", "false" } or s.choices or {}) do
    choices[#choices + 1] = { id = "=" .. c, title = c, detail = c == tostring(s.value) and "now" or nil }
  end
  local typed = #choices == 0
  if typed then choices[1] = { id = "type", title = s.type == "table" and "Add an entry…" or "Change it…" } end
  if s.set then choices[#choices + 1] = { id = "unset", title = "Back to the default", detail = show(s.default) } end

  local choice = "type"
  if #choices > 1 then choice = rex.ui.pick{ title = key, items = choices } end
  if not choice then return end
  local value
  if choice == "unset" then
    value = "null"
  elseif choice ~= "type" then
    value = s.type == "bool" and choice:sub(2) or rex.json.encode(choice:sub(2))
  else
    if s.type == "table" then
      local name = rex.ui.input{ title = key, placeholder = "Name of the entry", confirm = "Next" }
      if not name or name == "" then return end
      key = key .. "." .. rex.json.encode(name)
    end
    local now = s.type == "list" and table.concat(s.value or {}, ", ") or s.type ~= "table" and tostring(s.value) or nil
    local text = rex.ui.input{ title = key, value = now, placeholder = s.description, confirm = "Save" }
    if not text then return end
    if s.type == "list" then
      local parts = {}
      for part in text:gmatch("[^,]+") do
        part = part:match("^%s*(.-)%s*$")
        if part ~= "" then parts[#parts + 1] = rex.json.encode(part) end
      end
      value = "[" .. table.concat(parts, ",") .. "]"
    elseif s.type == "int" and tonumber(text) then
      value = text:match("^%s*(.-)%s*$")
    else
      value = rex.json.encode(text) -- the API says what is wrong with it
    end
  end
  api(ctx, "PATCH", "/v1/config", '{"key":' .. rex.json.encode(key) .. ',"value":' .. value .. "}")
end)

-- Tells the agent in the focused pane that it can make orbs. Only an agent that reports
-- its status (`rex skill setup` sees to that) and isn't asking anything: Enter could
-- answer the question, or run the text as a command in a shell.
local agents = { ["claude-code"] = true, claude = true, codex = true, opencode = true, pi = true, agy = true }

action("orb_tell", "Tell Agent About Orbs", "claude codex prompt", function(ctx)
  local function block(method, args)
    return rex.call("block.method", { session_id = ctx.session_id, block_id = ctx.block_id, method = method, args = args })
  end
  local status, process = block("program_status"), block("process")
  local now = process and process.foreground
  local agent
  for _, r in ipairs(status and status.records or {}) do
    -- A record can outlive its program, and another one can have its process ID.
    local running = now and r.owner and r.owner.pid == now.pid and r.owner.name == now.name
    if running and agents[r.effective_app or r.app or ""] then
      if r.state == "blocked" then error("The agent is waiting for an answer. Nothing was sent.", 0) end
      if not r.id then agent = r end
    end
  end
  if not agent then error("No agent seems to run in this pane. Nothing was sent.", 0) end

  local text = "You can make NixOS machines (orbs) for your work here. Run `orbs guide` to see how."
  local types = rex.call("block_creator.list")
  for _, c in ipairs(types and types.creators or {}) do
    if c.name == "dev.orbs" then
      text = text .. " Or use the Rex block dev.orbs.orbs: open one with `rex block new dev.orbs.orbs"
        .. " -b \"$REX_BLOCK\" --focus=false`, and `rex block inspect BLOCK --json` lists its methods."
    end
  end
  local ok, err = block("input", { parts = { { paste = text }, { key = "enter" } } })
  if not ok then ok, err = block("write", { data = "\27[200~" .. text .. "\27[201~\r" }) end -- Rex 1.0
  if not ok then error(err, 0) end
end)

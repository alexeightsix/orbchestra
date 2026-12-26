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

-- 5400 is "1h 30m".
local function span(seconds)
  local minutes = math.ceil(seconds / 60)
  local h, m = math.floor(minutes / 60), minutes % 60
  return h == 0 and m .. "m" or m == 0 and h .. "h" or h .. "h " .. m .. "m"
end

-- What there is to know about an orb beside its name.
local function about(o)
  local parts = { o.state }
  if (o.priority or "normal") ~= "normal" then
    parts[2] = o.priority .. " priority" .. ((o.priority_left or 0) > 0 and " for " .. span(o.priority_left) or "")
  end
  if (o.gc_left or 0) > 0 then parts[#parts + 1] = "destroyed in " .. span(o.gc_left) end
  return table.concat(parts, ", ")
end

-- The orb that someone picks.
local function pick(ctx, title)
  local items, found = {}, {}
  for _, o in ipairs(api(ctx, "GET", "/v1/orbs")) do
    items[#items + 1] = { id = o.name, icon = "server", detail = about(o) }
    found[o.name] = o
  end
  if #items == 0 then error("There are no orbs. Make one with New Orb…", 0) end
  local name = rex.ui.pick{ title = title, items = items }
  return name and found[name]
end

action("orb_new", "New Orb…", "create", function(ctx)
  local free = api(ctx, "GET", "/v1/name").name
  local name = rex.ui.input{ title = "New Orb", placeholder = free, confirm = "Create" }
  if not name then return end
  if not name:find("%S") then name = free end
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
  if sure == "yes" then api(ctx, "DELETE", "/v1/orbs/" .. orb.name .. "?force=true") end
end)

-- A time that someone picks or types, such as 30m. first are items to put before the times.
local function pick_time(title, first)
  local items = first or {}
  for _, t in ipairs{ "30m", "1h", "4h", "24h" } do items[#items + 1] = { id = t } end
  items[#items + 1] = { id = "other", title = "Another time…" }
  local time = rex.ui.pick{ title = title, items = items }
  if time == "other" then
    time = rex.ui.input{ title = title, placeholder = "Like 90m or 2h", confirm = "Set" }
  end
  return time ~= "" and time or nil
end

-- Asks for a priority, and for how long if it isn't normal. Returns the fields of the body
-- that say it, or nothing if someone gave up.
local function ask_priority(title, now)
  local items = {}
  for _, p in ipairs{ "high", "normal", "low" } do
    items[#items + 1] = { id = p, detail = p == now and "now" or nil }
  end
  local priority = rex.ui.pick{ title = title, items = items }
  if not priority then return end
  local body = { priority = priority }
  if priority ~= "normal" then
    local time = pick_time("How long?", { { id = "always", title = "Until it is changed" } })
    if not time then return end
    if time ~= "always" then body["for"] = time end
  end
  return body
end

action("orb_priority", "Orb Priority…", "share pool cpu memory low high", function(ctx)
  local orb = pick(ctx, "Orb Priority")
  if not orb then return end
  local body = ask_priority("Priority of " .. orb.name, orb.priority)
  if not body then return end
  api(ctx, "POST", "/v1/orbs/" .. orb.name .. "/priority", rex.json.encode(body))
end)

action("orb_gc", "Destroy Orb Later…", "delete remove gc clean keep cancel", function(ctx)
  local orb = pick(ctx, "Destroy Orb Later")
  if not orb then return end
  local marked = (orb.gc_left or 0) > 0
  local time = pick_time("Destroy " .. orb.name .. " and everything in it, in",
    marked and { { id = "keep", title = "Keep it", detail = about(orb) } } or nil)
  if not time then return end
  if time == "keep" then
    api(ctx, "DELETE", "/v1/orbs/" .. orb.name .. "/gc")
  else
    api(ctx, "POST", "/v1/orbs/" .. orb.name .. "/gc", rex.json.encode{ ["in"] = time })
  end
end)

-- The folder that the program in this pane runs in, on this computer.
local function pane_folder(ctx)
  local process = rex.call("block.method", { session_id = ctx.session_id, block_id = ctx.block_id, method = "process" })
  return process and process.foreground and process.foreground.cwd
end

local function escape(text)
  return (text:gsub("[^%w_.~/-]", function(c) return ("%%%02X"):format(c:byte()) end))
end

-- Move Session… and Clone Session…: take the coding session of an orb, or of this pane's
-- folder on the host, and let it go on in a new orb. kind is move or clone.
local function session_action(kind, title, keywords)
  action("orb_" .. kind, title .. "…", keywords .. " agent claude codex conversation", function(ctx)
    local items, folder = {}, pane_folder(ctx)
    if folder then
      items[1] = { id = "", title = "This pane's folder", detail = folder, icon = "folder" }
    end
    for _, o in ipairs(api(ctx, "GET", "/v1/orbs")) do
      if o.state == "running" then items[#items + 1] = { id = o.name, icon = "server", detail = about(o) } end
    end
    if #items == 0 then error("There is no running orb, and this pane has no folder.", 0) end
    local from = rex.ui.pick{ title = title .. " from", items = items }
    if not from then return end

    local body = from == "" and { folder = folder } or { from = from }
    local query = from == "" and "?folder=" .. escape(folder) or "?orb=" .. from
    if #api(ctx, "GET", "/v1/sessions" .. query) == 0 then
      error((from == "" and "The host" or from) .. " has no coding session" .. (from == "" and " in " .. folder or "") .. ".", 0)
    end

    local name = rex.ui.input{ title = "New Orb", placeholder = api(ctx, "GET", "/v1/name").name, confirm = title }
    if not name then return end
    if name:find("%S") then body.name = name end
    local priority = ask_priority("Priority of the new orb")
    if not priority then return end
    body.priority, body["for"] = priority.priority, priority["for"]
    go(api(ctx, "POST", "/v1/sessions/" .. kind, rex.json.encode(body))[1].name)
  end)
end

session_action("move", "Move Session", "transfer host stop")
session_action("clone", "Clone Session", "copy fork duplicate")

-- Opens a program in a floating panel over the current window, or closes it. start is a
-- shell script for it, which gets the program as $0 and what follows as $@.
local function float(ctx, label, bounds, start, program, ...)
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
  local ok
  ok, err = rex.session.new_layer{
    bounds = bounds,
    focus = true,
    layout = { block = {
      flavor = "com.superlogical.terminal.shell",
      label = label,
      options = { command = { "sh", "-c", start, program, ... } },
    } },
  }
  if not ok then error(err, 0) end
end

-- Enter in the full UI goes to the orb's tab. The script for it is in the package, next
-- to the orbs of the machine this runs on.
local open_orbs = [[bin=$(readlink -f "$(command -v "$0")")
export ORBS_OPEN="${bin%/bin/*}/share/orbs/rex/open"
"$0" "$@" || { echo "Press Enter to close."; read -r _; }]]

-- Opens `orbs ...` in a floating panel.
local function panel(ctx, label, bounds, ...)
  run(ctx, "ls") -- says why, if there are no orbs to show here
  float(ctx, label, bounds, open_orbs, ctx.server and "orbs" or orbs, ...)
end

local large = { 0.05, 0.05, 0.9, 0.9 }

action("orbs", "Orbs…", "list manage rename stop update logs", function(ctx) panel(ctx, "Orbs", large) end)
action("orb_usage", "Orb Usage", "cpu memory cores allocation top", function(ctx)
  panel(ctx, "Orb Usage", { 0.15, 0.25, 0.7, 0.4 }, "stats", "-f")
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
    panel(ctx, "Orb Prompt", large, "prompt", "edit", "--agent", provider)
  elseif what == "edit" then
    panel(ctx, "Orb Prompt", large, "prompt", "edit")
  end
end)

-- The hooks are read by watch.lua, which runs where the orbs are, and so is this file.
-- The example comes from the package that holds the orbs command.
local edit_hooks = [[bin=$(readlink -f "$(command -v "$0")")
file="${XDG_CONFIG_HOME:-$HOME/.config}/rex/orbs-hooks.lua"
mkdir -p "$(dirname "$file")"
[ -e "$file" ] || cat "${bin%/bin/*}/share/orbs/rex/hooks-example.lua" > "$file"
eval "${VISUAL:-${EDITOR:-vi}} \"\$file\""]]

action("orb_hooks", "Edit Orb Hooks…", "lua events ready failed notify sound", function(ctx)
  float(ctx, "Orb Hooks", large, edit_hooks, ctx.server and "orbs" or orbs)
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

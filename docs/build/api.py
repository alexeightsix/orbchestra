"""The calls and types of the HTTP API as HTML, from the OpenAPI document."""
import html, json, re

# The same as a command and in Go, by operationId. build.py checks the Go names.
TWINS = {
    "listOrbs": ("orbs list --json", "all, err := orbs.List(ctx)"),
    "createOrb": ("orbs create fix-login", 'orb, err := orbs.Create(ctx, "fix-login")         // returns when it can be used\norb, err := orbs.StartCreating(ctx, "fix-login")  // answers at once'),
    "listSessions": ("orbs api GET '/v1/sessions?orb=orb-fix-login'", 'sessions, err := orbs.Sessions(ctx, client.SessionSource{Orb: "orb-fix-login"})'),
    "cloneSession": ("orbs clone fix-login try-again", 'copies, err := orbs.CloneSession(ctx, client.SessionSource{Orb: "fix-login"}, client.NewOrb{Name: "try-again"}, 1)'),
    "moveSession": ("orbs move --from-host fix-login", 'orb, err := orbs.MoveSession(ctx, client.SessionSource{Folder: "/Users/me/dev/app"}, client.NewOrb{Name: "fix-login"})'),
    "getOrb": ("orbs api GET /v1/orbs/fix-login", 'orb, err := orbs.Get(ctx, "fix-login")'),
    "renameOrb": ("orbs rename fix-login fix-logout", 'err := orb.Rename(ctx, "fix-logout")'),
    "deleteOrb": ("orbs destroy fix-login", "err := orb.Delete(ctx)"),
    "startOrb": ("orbs start fix-login", "err := orb.Start(ctx)"),
    "stopOrb": ("orbs stop fix-login", "err := orb.Stop(ctx)"),
    "updateOrb": ("orbs update fix-login", "err := orb.Update(ctx)"),
    "attachOrb": ("orbs shell fix-login", "command, err := orb.ShellCommand(ctx)"),
    "runInOrb": ("orbs run fix-login uname -a", 'output, err := orb.Run(ctx, "uname", "-a")'),
    "orbLog": ("orbs logs fix-login", 'text, err := orbs.Log(ctx, "fix-login")'),
    "setPriority": ("orbs priority fix-login high --for 30m", 'err := orb.SetPriority(ctx, "high", 30*time.Minute)'),
    "deleteOrbLater": ("orbs gc fix-login --in 2h", "err := orb.DeleteIn(ctx, 2*time.Hour)"),
    "keepOrb": ("orbs gc fix-login --cancel", "err := orb.Keep(ctx)"),
    "suggestName": ("orbs api GET /v1/name", 'name, err := orbs.SuggestName(ctx, "bug-{noun}")'),
    "getPool": ("orbs api GET /v1/pool", "pool, err := orbs.Pool(ctx)"),
    "listSettings": ("orbs config --json", "settings, err := orbs.Settings(ctx)"),
    "changeSetting": ("orbs config set orbstack.cpu 8", 'setting, err := orbs.ChangeSetting(ctx, "orbstack.cpu", 8)'),
    "getPrompt": ("orbs prompt show", "prompt, err := orbs.Prompt(ctx)"),
    "setPrompt": ("orbs prompt set FILE", "err := orbs.SetPrompt(ctx, text)"),
    "resetPrompt": ("orbs prompt reset", "err := orbs.ResetPrompt(ctx)"),
    "getAgentPrompt": ("orbs prompt show --for claude", 'prompt, err := orbs.AgentPrompt(ctx, "claude")'),
    "setAgentPrompt": ("orbs prompt set FILE --for claude", 'err := orbs.SetAgentPrompt(ctx, "claude", text)'),
    "resetAgentPrompt": ("orbs prompt reset --for claude", 'err := orbs.ResetAgentPrompt(ctx, "claude")'),
    "apiLog": ("orbs logs --api --orb fix-login --since 2h", 'orb := "fix-login"\nlines, err := orbs.APILog(ctx, api.APILogParams{Orb: &orb})'),
    "saveTailscaleKey": ("orbs key", "err := orbs.SaveTailscaleKey(ctx, key)"),
    "endRun": ("orbs run fix-login uname -a  # does it by itself", 'output, err := orb.Run(ctx, "uname", "-a") // does it by itself'),
    "getSchema": ("orbs schema", "document, err := orbs.Schema(ctx)"),
}

# What the curl example sends.
BODIES = {
    "createOrb": {"name": "fix-login"},
    "cloneSession": {"from": "orb-fix-login", "name": "try-again"},
    "moveSession": {"from": "orb-fix-login", "name": "fix-login-2"},
    "renameOrb": {"name": "fix-logout"},
    "runInOrb": {"command": ["uname", "-a"]},
    "setPriority": {"priority": "high", "for": "30m"},
    "deleteOrbLater": {"in": "2h"},
    "changeSetting": {"key": "orbstack.cpu", "value": 8},
    "saveTailscaleKey": {"tailscale_key": "tskey-auth-k1a2b3c4d5CNTRL-x9y8z7w6"},
    "endRun": {"code": 0},
    "setPrompt": {"text": "Be brief."},
    "setAgentPrompt": {"text": "Be brief."},
}

# Values that look real, by the name of the field. A field without one gets a value of its type.
SAMPLES = {
    "address": "100.101.102.103", "argv": ["ssh", "-t", "orb-fix-login"], "busy": "Xcode", "busy_app": "Xcode", "busy_cpu": 2, "block": "orb-fix-login", "choices": ["low", "normal", "high"],
    "client": "orbs", "code": 0, "command": ["uname", "-a"], "cores": 4, "default": 0, "description": "Cores for all orbs.",
    "error": "the build failed", "from": "macbook", "gc_at": "2026-05-04T17:30:00Z", "gc_left": 7200,
    "id": "3f9c1e5a-7c1d-4b0e-9a61-0c2d5e8b7a42", "job": "7f3a9c2e", "key": "orbstack.cpu", "log": (["building the machine"], "building the machine\nready"),
    "max": 64, "max_cores": 4, "max_memory": 8192, "memory": 8192, "method": "POST", "min": 1, "ms": 412,
    "name": "orb-fix-login", "operation": "runInOrb", "orb": "orb-fix-login", "parents": ["zsh", "tmux"], "params": {"priority": "high", "for": "30m"},
    "path": "/v1/orbs/orb-fix-login/run", "pid": 4242, "priority": "normal", "priority_until": "2026-05-04T16:00:00Z",
    "program": "/usr/bin/orbs", "providers": [{"name": "claude", "set": False}], "set": True, "setting": "orbstack.cpu",
    "state": "running", "status": 200, "text": "Be brief.", "time": "2026-05-04T15:30:00Z", "type": "int",
    "url": "https://login.tailscale.com/a/abc123", "user": "alex", "value": 8, "waiting": "OrbStack has 8 cores and 16384 MiB. It gets 10 and 20480 when it restarts: orbctl stop.", "zero": "all",
}

METHODS = "get post put patch delete".split()


def prose(text):
    """Plain text with `code`, for a sentence or a few."""
    text = html.escape(text, quote=False)
    text = re.sub(r"`([^`]+)`", r"<code>\1</code>", text)
    return re.sub(r"(?<![\w>/])((?:GET|POST|PUT|PATCH|DELETE) /v1/[\w/{}]+)", r"<code>\1</code>", text)


def slug(method, path):
    return "-".join([method, *re.findall(r"\w+", path.removeprefix("/v1"))])


class Docs:
    def __init__(self, spec, sdk):
        self.spec, self.types = spec, spec["components"]["schemas"]
        known = {op["operationId"] for path in spec["paths"].values() for op in path.values()}
        assert known == set(TWINS), f"TWINS in api.py and the spec differ: {known ^ set(TWINS)}"
        for _, go in TWINS.values():
            for kind, name in re.findall(r"= (orbs?)\.(\w+)\(", go):
                assert re.search(r"^func \(\w+ \*%s\) %s\(" % ({"orb": "Orb", "orbs": "Client"}[kind], name), sdk, re.M), f"no {kind}.{name} in client/"

    def type_name(self, schema):
        if "$ref" in schema:
            name = schema["$ref"].rsplit("/", 1)[1]
            return f'<a href="#type-{name.lower()}">{name}</a>'
        if schema.get("type") == "array":
            return "list of " + self.type_name(schema["items"])
        if isinstance(schema.get("additionalProperties"), dict):
            return "a " + self.type_name(schema["additionalProperties"]) + " for each name"
        kind = schema.get("type", "any")
        return " or ".join(kind) if isinstance(kind, list) else kind

    def sample(self, schema, name=""):
        if "$ref" not in schema:
            options = SAMPLES.get(name, ())
            for option in options if isinstance(options, tuple) else (options,):
                if self.fits(option, schema):
                    return option
        for key in ("example", "const", "default"):
            if key in schema:
                return schema[key]
        if schema.get("examples"):
            return schema["examples"][0]
        if "$ref" in schema:
            return self.sample(self.types[schema["$ref"].rsplit("/", 1)[1]])
        if schema.get("enum"):
            return schema["enum"][0]
        kind = schema.get("type")
        kind = kind[0] if isinstance(kind, list) else kind
        if kind == "object":
            if isinstance(schema.get("additionalProperties"), dict):
                return {"orb-fix-login": self.sample(schema["additionalProperties"])}
            return {k: self.sample(v, k) for k, v in self.fields(schema)}
        if kind == "array":
            return [self.sample(schema["items"])]
        return {"string": "...", "integer": 0, "number": 0.5, "boolean": False}.get(kind)

    def fits(self, value, schema):
        """A list for an array, a dict for an object, a string for a string; any value for no type."""
        kind = schema.get("type")
        kind = kind[0] if isinstance(kind, list) else kind
        shapes = {"array": list, "object": dict, "string": str, "integer": int, "number": (int, float), "boolean": bool}
        return kind is None or isinstance(value, shapes[kind])

    def fields(self, schema):
        """Those that must be there first."""
        need = schema.get("required", [])
        return sorted(schema.get("properties", {}).items(), key=lambda f: need.index(f[0]) if f[0] in need else 99)

    def field_list(self, fields, need=None):
        out = ""
        for name, schema in fields:
            about = prose(schema.get("description", ""))
            notes = [self.type_name(schema)]
            if schema.get("enum"):
                notes.append("one of " + ", ".join(f"<code>{e}</code>" for e in schema["enum"]))
            if need is not None and name not in need:
                notes.append("can be left out")
            out += f"<dt>{name}</dt><dd>{about}<small>{', '.join(notes)}</small></dd>\n"
        return f'<dl class="keys">\n{out}</dl>\n'

    def pre(self, lang, code):
        return f'<pre data-lang="{lang}"><code>{html.escape(code, quote=False)}</code></pre>'

    def json(self, value):
        """Short lists and objects on one line."""
        def write(v, indent):
            flat = json.dumps(v, ensure_ascii=False)
            if not isinstance(v, (dict, list)) or not v or len(flat) + indent <= 64:
                return flat
            pad = " " * (indent + 2)
            if isinstance(v, dict):
                rows = [f"{pad}{json.dumps(k)}: {write(x, indent + 2)}" for k, x in v.items()]
                return "{\n" + ",\n".join(rows) + "\n" + " " * indent + "}"
            return "[\n" + ",\n".join(pad + write(x, indent + 2) for x in v) + "\n" + " " * indent + "]"
        return write(value, 0)

    def curl(self, method, path, body):
        path = path.replace("{name}", "fix-login").replace("{provider}", "claude")
        usual = "post" if body is not None else "get"
        out = 'curl --unix-socket "$S"' + (f" -X {method.upper()}" if method != usual else "") + f" http://orbs{path}"
        if body is not None:
            out += " -d '" + json.dumps(body, ensure_ascii=False) + "'"
        return out

    def call(self, method, path, op):
        id, out = slug(method, path), ""
        if op.get("description"):
            out += f"<p>{prose(op['description'])}</p>\n"
        request = op.get("requestBody", {}).get("content", {}).get("application/json", {})
        body = BODIES[op["operationId"]] if request else None
        assert not request or set(request["schema"].get("required", [])) <= set(body) <= set(request["schema"]["properties"]), op["operationId"]
        command, go = TWINS[op["operationId"]]
        twins = [("curl", "curl", "sh", self.curl(method, path, body)), ("cli", "Command", "sh", command), ("go", "Go", "go", go)]
        out += '<div class="tabs" data-set="call" data-label="How to call it">\n'
        for key, label, lang, code in twins:
            out += f'<section class="tab" id="{id}-{key}" data-key="{key}"><h4>{label}</h4>\n{self.pre(lang, code)}\n</section>\n'
        out += "</div>\n"
        if op.get("parameters"):
            out += "<h4>Parameters</h4>\n" + self.field_list([(p["name"], {"description": p.get("description", ""), **p["schema"]}) for p in op["parameters"]],
                                                              [p["name"] for p in op["parameters"] if p.get("required")])
        if request:
            out += "<h4>Body</h4>\n" + self.field_list(self.fields(request["schema"]), request["schema"].get("required", []))
        for status, answer in op["responses"].items():
            if not status.startswith("2"):
                continue
            content = answer.get("content", {}).get("application/json", {})
            schema = content.get("schema", {})
            if schema.get("type") == "null" or not content:
                out += "<h4>Answer</h4>\n<p><code>null</code></p>\n"
                continue
            out += f"<h4>Answer</h4>\n<p>{self.type_name(schema)[0].upper() + self.type_name(schema)[1:] if not self.type_name(schema).startswith('<') else self.type_name(schema)}</p>\n"
            if "$ref" not in schema and "$ref" not in schema.get("items", {}) and schema.get("properties"):
                out += self.pre("json", self.json(content.get("example", self.sample(schema)))) + "\n"
        errors = {s: a for s, a in op["responses"].items() if s.isdigit() and not s.startswith("2")}
        if errors:
            out += '<h4>Errors</h4>\n<dl class="keys">\n' + "".join(f"<dt>{s}</dt><dd>{prose(a.get('description', ''))}</dd>\n" for s, a in errors.items()) + "</dl>\n"
        return self.row(id, f"<b>{method.upper()}</b> {path}", op["summary"], out)

    def row(self, id, name, about, body):
        return (f'<details class="call" id="{id}" open><summary><span class="name">{name}</span> <span class="about">{prose(about)}</span></summary>\n'
                f'<div class="more">\n{body}</div></details>\n')

    def calls(self):
        out = ""
        order = [(p, m) for p in sorted(self.spec["paths"], key=lambda p: (["orbs", "pool", "config", "prompt", "schema"].index(p.split("/")[2]) if p.split("/")[2] in ("orbs", "pool", "config", "prompt", "schema") else 3.5, p.count("/"), p))
                 for m in METHODS if m in self.spec["paths"][p]]
        for path, method in order:
            out += self.call(method, path, self.spec["paths"][path][method])
        return out

    def answers(self):
        out = ""
        for name, schema in self.types.items():
            if name == "Problem":
                continue
            body = self.pre("json", self.json(self.sample(schema))) + "\n" + self.field_list(self.fields(schema), schema.get("required", []))
            out += self.row("type-" + name.lower(), name, schema.get("description", ""), body)
        return out

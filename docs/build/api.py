"""The calls and types of the HTTP API as HTML, from the OpenAPI document."""
import html, json, re

# The same as a command, by operationId.
TWINS = {
    "listOrbs": "orbs ls --format json",
    "createOrb": "orbs create fix-login",
    "pruneOrbs": "orbs prune",
    "listSessions": "orbs session ls fix-login",
    "cloneSession": "orbs session clone fix-login try-again",
    "moveSession": "orbs session move --from-host fix-login",
    "getOrb": "orbs inspect fix-login",
    "renameOrb": "orbs rename fix-login fix-logout",
    "deleteOrb": "orbs rm fix-login",
    "startOrb": "orbs start fix-login",
    "stopOrb": "orbs stop fix-login",
    "restartOrb": "orbs restart fix-login",
    "updateOrb": "orbs rebuild fix-login",
    "attachOrb": "orbs shell fix-login",
    "runInOrb": "orbs exec fix-login uname -a",
    "runCaptured": "orbs exec fix-login uname -a",
    "copyOrb": "orbs cp app fix-login:",
    "endRun": "orbs exec fix-login uname -a  # does it by itself",
    "sshOrb": "orbs ssh fix-login",
    "getSSHConfig": "orbs ssh --config",
    "listLogs": "orbs logs --list",
    "orbLog": "orbs logs fix-login",
    "baseLog": "orbs base logs",
    "daemonLog": "orbs system logs",
    "apiLog": "orbs events --filter orb=fix-login --since 2h",
    "setPriority": "orbs priority fix-login high --for 30m",
    "deleteOrbLater": "orbs gc fix-login --in 2h",
    "keepOrb": "orbs gc fix-login --cancel",
    "suggestName": "orbs api GET /v1/name",
    "getPool": "orbs pool inspect",
    "changePool": "orbs pool set --cores 8",
    "getBase": "orbs base inspect",
    "buildBase": "orbs base build",
    "deleteBase": "orbs base rm",
    "getSystem": "orbs system info",
    "listSettings": "orbs config ls --format json",
    "changeSetting": "orbs config set orbstack.cpu 8",
    "getPrompt": "orbs prompt get",
    "setPrompt": "orbs prompt set FILE",
    "resetPrompt": "orbs prompt unset",
    "getAgentPrompt": "orbs prompt get --agent claude",
    "setAgentPrompt": "orbs prompt set FILE --agent claude",
    "resetAgentPrompt": "orbs prompt unset --agent claude",
    "saveTailscaleKey": "orbs key set",
    "deleteTailscaleKey": "orbs key rm",
    "getSchema": "orbs system schema",
}

# What the curl example sends.
BODIES = {
    "createOrb": {"name": "fix-login"},
    "pruneOrbs": {"filter": ["name=fix"], "dry_run": True},
    "copyOrb": {"path": "app"},
    "changePool": {"cores": 8},
    "buildBase": {},
    "cloneSession": {"from": "orb-fix-login", "name": "try-again"},
    "moveSession": {"from": "orb-fix-login", "name": "fix-login-2"},
    "renameOrb": {"name": "fix-logout"},
    "runInOrb": {"command": ["uname", "-a"]},
    "runCaptured": {"command": ["uname", "-a"]},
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
    "filter": ["state=stopped"], "host_key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEXAMPLE", "config": "Host orb-*\n  User orb", "uptime": 300,
    "built_from": "github:alexeightsix/orbchestra#orbstack", "built_at": "2026-05-04T15:00:00Z", "kind": "orb", "size": 4096, "updated": "2026-05-04T15:30:00Z", "orbs": ["orb-fix-login"], "up": True, "socket": "~/.local/state/orbs/api.sock", "driver": "orbstack", "argv": ["ssh", "-t", "orb-fix-login"], "busy": "Xcode", "busy_app": "Xcode", "busy_cpu": 2, "block": "orb-fix-login", "choices": ["low", "normal", "high"],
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
    def __init__(self, spec):
        self.spec, self.types = spec, spec["components"]["schemas"]
        known = {op["operationId"] for path in spec["paths"].values() for op in path.values()}
        assert known == set(TWINS), f"TWINS in api.py and the spec differ: {known ^ set(TWINS)}"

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
        twins = [("curl", "curl", self.curl(method, path, body)), ("cli", "Command", TWINS[op["operationId"]])]
        out += '<div class="tabs" data-set="call" data-label="How to call it">\n'
        for key, label, code in twins:
            out += f'<section class="tab" id="{id}-{key}" data-key="{key}"><h4>{label}</h4>\n{self.pre("sh", code)}\n</section>\n'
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
        groups = ["orbs", "sessions", "base", "logs", "pool", "config", "prompt", "key", "system", "schema"]
        def place(path):
            group = path.split("/")[2]
            return (groups.index(group) if group in groups else len(groups), path.count("/"), path)
        order = [(p, m) for p in sorted(self.spec["paths"], key=place) for m in METHODS if m in self.spec["paths"][p]]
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

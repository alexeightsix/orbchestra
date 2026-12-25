"""Makes docs/index.html, the Go code in README.md, and docs/blog/index.html if its source is there.
From the repository:

    nix-shell -p python3Packages.pygments --run "python3 docs/build/build.py"

Build again when client/ or examples/linear/ change: the API section is made from
client/openapi.json, and both show Go code. With --check it writes nothing, and fails if
something is not up to date.

check.mjs, beside this, opens the page in a browser and checks it.

Snippets are <pre data-lang="sh" data-name="a file, if it is one">. In sh, lines after a line
that starts with "$ " are what the command prints, until the next "$ ".
"""
import html, json, os, re, sys
from pathlib import Path
from pygments.lexers import get_lexer_by_name
from pygments.token import Comment, Keyword, Name, Number, Operator, Punctuation, String

from api import Docs

build = Path(__file__).resolve().parent
docs = build.parent
old = []
TITLES = {"sh": "Shell", "nix": "Nix", "toml": "TOML", "json": "JSON", "lua": "Lua", "go": "Go", "text": "Text"}


def kind(lang, token, text, before, after):
    """The class of a piece of code: comment, string, keyword, name, function, number, key, sign."""
    if token in Comment:
        return "c"
    if lang == "json" and token in Name.Tag or lang == "json" and token in String and re.match(r"\s*:", after):
        return "a"
    if lang == "toml" and re.match(r'["\w.-]+$', text) and re.match(r"\s*=", after) and re.search(r"(^|\n)$", before):
        return "a"
    if lang == "nix" and re.match(r"[\w.\"'${}-]+$", text) and re.match(r'[\w."-]*\s*=[^=]', after) and not token in String:
        return "a"
    if token in String.Symbol:
        return "a"
    if token in String:
        return "s"
    if token in Number:
        return "m"
    if token in Keyword.Type or token in Name.Builtin and lang != "sh" or token in Name.Class:
        return "n"
    if token in Keyword or token in Operator.Word:
        return "k"
    if lang == "toml" and token in Name.Tag or lang == "toml" and token in Keyword:
        return "k"
    if lang in ("lua", "go") and token in Name and re.match(r"[({\"]", after) and re.match(r"\w+$", text):
        return "f"
    if token in Name.Function:
        return "f"
    if lang == "lua" and token in Name and re.match(r"\s*=", after):
        return "a"
    if token in Punctuation or token in Operator:
        return "p"
    return ""


def span(kind, text):
    text = html.escape(text, quote=False)
    return f'<i class="{kind}">{text}</i>' if kind and text.strip() else text


def shell(line):
    """One command: Pygments knows strings and variables, this adds programs and options."""
    out, start = "", True
    line, space, comment = re.match(r"(.*?)(\s+(?=#\s)|$)(.*)", line).groups()
    for token, text in get_lexer_by_name("bash", ensurenl=False, stripnl=False).get_tokens(line):
        if token in Comment:
            out += span("c", text)
        elif token in String:
            out += span("s", text)
            start = False
        elif token in Name.Variable or token in String.Interpol:
            out += span("a", text)
        else:
            for word in re.findall(r"\s+|&&|\|\|?|;|\$\(|[()]|[^\s;|&()]+|&", text):
                if word.isspace():
                    out += word
                elif word in ("&&", "||", "|", ";", "$(", "(", ")", "\\", "&", ">", "<"):
                    out += span("p", word)
                    start = word not in (")", "\\", ">", "<")
                elif start and "=" not in word:
                    out += span("f", word)
                    start = word == "sudo"
                elif re.match(r"--?[A-Za-z]", word):
                    out += span("a", word)
                else:
                    out += span("m" if word.isdigit() else "", word)
    return out + space + span("c", comment)


def highlight(lang, code):
    if lang == "text":
        return html.escape(code, quote=False)
    if lang == "sh":
        lines, session, more = [], code.startswith("$ "), False
        for line in code.split("\n"):
            command = line.startswith("$ ") if session else True
            line = line.removeprefix("$ ") if session else line
            if session and not command and not more:
                lines.append(f'<span class="out">{html.escape(line, quote=False)}\n</span>')
                continue
            prompt = line.strip() and not line.startswith("#") and not more
            lines.append(f'<span class="in">{shell(line)}</span>\n' if prompt else shell(line) + "\n")
            more = line.endswith("\\")
        return "".join(lines).removesuffix("\n")
    out, pos = "", 0
    for token, text in get_lexer_by_name(lang, ensurenl=False, stripnl=False).get_tokens(code):
        pos += len(text)
        out += span(kind(lang, token, text, code[: pos - len(text)], code[pos:]), text)
    return re.sub(r'</i><i class="(\w)">', lambda m: m[0], out)


def snippet(match):
    attrs, code = dict(re.findall(r'data-(\w+)="([^"]*)"', match[1])), html.unescape(match[2]).strip("\n")
    lang, name = attrs["lang"], attrs.get("name")
    made = highlight(lang, code)
    plain = re.sub(r"(?m)^\$ ", "", code) if lang == "sh" else code
    assert html.unescape(re.sub(r"<[^>]+>", "", made)).strip() == plain.strip(), code
    head = f'<figcaption class="file">{name}</figcaption>' if name else f"<figcaption>{TITLES[lang]}</figcaption>"
    return f'<figure class="snippet">{head}<pre><code>{made}</code></pre></figure>'


def light(color):
    parts = [int(color[i : i + 2], 16) / 255 for i in (1, 3, 5)]
    parts = [p / 12.92 if p <= 0.04045 else ((p + 0.055) / 1.055) ** 2.4 for p in parts]
    return 0.2126 * parts[0] + 0.7152 * parts[1] + 0.0722 * parts[2]


def check_contrast(css):
    for scheme, at in (("light", css.index(":root")), ("dark", css.index("prefers-color-scheme: dark"))):
        colors = dict(re.findall(r"--(\w+): (#[0-9a-f]{6});", css[at : css.index("}", at)]))
        for name in "code comment string keyword name number key sign".split():
            for ground in ("paper", "head"):
                a, b = sorted((light(colors[name]), light(colors[ground])))
                ratio = (b + 0.05) / (a + 0.05)
                assert ratio >= 4.5 or ground == "head" and name not in ("code", "sign", "name"), f"{scheme} {name} on {ground}: {ratio:.2f}"


def write(target, text):
    if target.exists() and target.read_text() == text:
        return
    old.append(str(target.relative_to(docs.parent)))
    if "--check" not in sys.argv:
        target.write_text(text)


def make(source, target, css, scripts, root):
    page = source.read_text()
    go = (docs.parent / "driver/driver.go").read_text()
    interface = go[go.index("type Machine struct") : go.index("// New returns the driver")].strip().replace("\t", "  ")
    page = page.replace("{{interface}}", html.escape(interface, quote=False))
    page = page.replace("{{sdk}}", html.escape(sdk, quote=False)).replace("{{linear}}", html.escape(linear, quote=False))
    page = page.replace("{{calls}}", api.calls()).replace("{{types}}", api.answers())
    page = re.sub(r"<pre([^>]*)><code>(.*?)</code></pre>", snippet, page, flags=re.S)
    # A short name isn't split at its dashes.
    page = re.sub(r"(?<!<pre>)<code>([^<\n]{1,28})</code>", r'<code class="whole">\1</code>', page)
    style = "".join(c.read_text() for c in css).replace("{{root}}", root)
    page = page.replace("{{css}}", style).replace("{{js}}", "\n".join((build / s).read_text() for s in scripts))
    ids = re.findall(r'\bid="([^"]+)"', page)
    assert len(ids) == len(set(ids)), "an id is there twice"
    broken = [a for a in re.findall(r'href="#([^"]+)"', page) if a not in ids]
    assert not broken, f"no such anchor: {broken}"
    stack = []
    for end, tag in re.findall(r"<(/?)(section|div|dl|ul|ol|details|figure|main|nav|table)\b", page):
        assert not end or stack.pop() == tag, f"</{tag}> closes something else"
        stack += [] if end else [tag]
    assert not stack, f"left open: {stack}"
    assert not re.search(r"\{\{\w+\}\}", page), "a placeholder is left"
    write(target, page)


def functions(file, *names):
    """These functions of a Go file, whole, with the comments above them."""
    code, found = file.read_text(), []
    for name in names:
        part = re.search(r"(?:^//[^\n]*\n)*^func %s\(.*?^}$" % name, code, re.M | re.S)
        assert part, f"no func {name} in {file}"
        found.append(part[0])
    return "\n\n".join(found)


def readme():
    """Puts the code between the lines <!-- NAME --> and <!-- end --> of the README."""
    file = docs.parent / "README.md"
    text = file.read_text()
    for name, code in (("sdk", sdk), ("linear", linear)):
        text, n = re.subn(rf"(<!-- {name} -->\n).*?(<!-- end -->)", lambda m: f"{m[1]}```go\n{code}\n```\n{m[2]}", text, flags=re.S)
        assert n == 1, f"README.md has no place for {name}"
    write(file, text)


# The first lines of code in the comment that explains the package.
sdk = re.search(r"(?:^//\t.*\n)+", (docs.parent / "client/client.go").read_text(), re.M)[0].replace("//\t", "").strip()
linear = functions(docs.parent / "examples/linear/main.go", "main", "update", "startAgent")
spec = Path(os.environ.get("ORBS_SPEC", docs.parent / "client/openapi.json")).read_text()
api = Docs(json.loads(spec), "".join(f.read_text() for f in sorted((docs.parent / "client").glob("*.go"))))
write(docs / "openapi.json", spec)
check_contrast((build / "code.css").read_text())
make(build / "page.html", docs / "index.html", [build / "page.css", build / "landing.css", build / "code.css", build / "tabs.css"], ["page.js", "code.js", "tabs.js", "landing.js", "orb.js"], "")
readme()
article = docs / "blog/source/article.html"
if article.exists():
    make(article, docs / "blog/index.html", [article.parent / "article.css", build / "code.css"], ["code.js"], "../")
if "--check" in sys.argv:
    sys.exit(f"Not up to date: {', '.join(old)}" if old else 0)
print("Changed:", ", ".join(old) or "nothing")

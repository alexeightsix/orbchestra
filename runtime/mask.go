package runtime

import (
	"regexp"
	"slices"
	"strings"
)

// What looks like a secret doesn't go into the API log. This can only know the usual shapes.

const (
	masked    = "(hidden)"
	sensitive = `(?:token|secret|passw(?:or)?d|passphrase|credentials?|api[-_]?key|access[-_]?key|private[-_]?key|auth[-_]?key)`
	// A shell's word: quoted parts and others, without a space outside quotes.
	shellWord = `(?:"(?:\\.|[^"\\])*"?|'[^']*'?|\\.|[^\s"'\\])+`
)

var (
	// --token X, --api-key=X, --db-password "X Y"
	secretFlag = regexp.MustCompile(`(?i)(--?[\w-]*` + sensitive + `[\w-]*(?:\s*=\s*|\s+))` + shellWord)
	// The same as an argument of its own: the next one is the secret.
	secretFlagAlone = regexp.MustCompile(`(?i)^--?[\w-]*` + sensitive + `[\w-]*$`)
	// GITHUB_TOKEN=X, also in a URL
	secretName = regexp.MustCompile(`(?i)([\w.-]*(?:token|key|secret|passw(?:or)?d|passphrase|credential)[\w.-]*\s?=)` + shellWord)
	// The same as an argument: there may be spaces in it.
	secretArgument = regexp.MustCompile(`(?is)^((?:--?)?[\w.-]*(?:token|key|secret|passw(?:or)?d|passphrase|credential)[\w.-]*=).+$`)
	// "password": "X"
	secretField = regexp.MustCompile(`(?i)(\\?["'][\w.-]*` + sensitive + `[\w.-]*\\?["']\s*:\s*)(?:\\?"(?:[^"\\]|\\[^"])*\\?"?|'[^']*'?|[^\s,}]+)`)
	// Authorization: Bearer X
	secretHeader = regexp.MustCompile(`(?i)((?:proxy-)?authorization["']?\s*[:=]\s*|x-[\w-]*(?:key|token)\s*:\s*|cookie\s*:\s*)[^\r\n"']+`)
	bearer       = regexp.MustCompile(`(?i)\b((?:bearer|basic)\s+)[\w.~+/=-]{8,}`)
	// https://user:X@host, curl -u user:X
	secretURL  = regexp.MustCompile(`(://)[^/\s@"']+@`)
	secretUser = regexp.MustCompile(`((?:^|\s)(?:-u|--user)(?:\s+|=)["']?[^\s:"']+:)[^\s"']+`)
	secretBody = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`)
	tokens     = regexp.MustCompile(`\b(?:sk-[\w-]{16,}|gh[a-z]_\w{16,}|github_pat_\w+|glpat-[\w-]+|xox[a-z]-[\w-]+|xapp-[\w-]+|(?:AKIA|ASIA)[A-Z0-9]{16}|AIza[\w-]{30,}|lin_(?:api|oauth)_\w+|npm_\w{30,}|hf_\w{20,}|pypi-[\w-]{20,}|dop_v1_\w+|[sr]k_(?:live|test)_\w+|eyJ[\w-]+\.[\w-]+\.[\w-]*)`)
)

func mask(text string) string {
	text = secretBody.ReplaceAllString(hide(text), masked)
	text = tokens.ReplaceAllString(text, masked)
	for _, pattern := range []*regexp.Regexp{secretHeader, secretField, secretFlag, secretName, bearer, secretUser} {
		text = pattern.ReplaceAllString(text, "${1}"+masked)
	}
	return secretURL.ReplaceAllString(text, "${1}"+masked+"@")
}

// maskCommand also sees what is only a secret because of the argument before it.
func maskCommand(command []string) []string {
	out := slices.Clone(command[:min(len(command), 200)])
	next := false
	for i, arg := range out {
		switch {
		case next && !strings.HasPrefix(arg, "-"):
			out[i] = masked
		case i > 0 && (out[i-1] == "-u" || out[i-1] == "--user") && strings.Contains(arg, ":"):
			user, _, _ := strings.Cut(arg, ":")
			out[i] = user + ":" + masked
		case secretArgument.MatchString(arg):
			out[i] = secretArgument.ReplaceAllString(arg, "${1}"+masked)
		default:
			out[i] = shorten(mask(arg), 2000)
		}
		next = secretFlagAlone.MatchString(arg)
	}
	return out
}

func maskAny(value any) any {
	switch v := value.(type) {
	case string:
		return shorten(mask(v), 2000)
	case []string:
		return maskCommand(v)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = maskAny(v[i])
		}
		return out
	case map[string]string:
		out := map[string]string{}
		for k, text := range v {
			out[k] = mask(text)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, inner := range v {
			out[k] = maskAny(inner)
		}
		return out
	}
	return value
}

func shorten(text string, most int) string {
	if runes := []rune(text); len(runes) > most {
		return string(runes[:most]) + "…"
	}
	return text
}

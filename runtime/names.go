package runtime

import (
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Names is how an orb without a name gets one.
type Names struct {
	Pattern    string   `about:"The name of an orb made without one: text with {adjective}, {noun}, {number} (the lowest free one) and {date} (MMDD)."`
	Adjectives []string `about:"Your own words for {adjective}. Empty: the built-in ones."`
	Nouns      []string `about:"Your own words for {noun}. Empty: the built-in ones."`
}

// Any two go together, in at most 16 letters.
var (
	adjectives = strings.Fields(`amber azure breezy bright brisk bronze calm clear cobalt copper
		coral cosmic cozy crisp dapper dewy dusky early fleecy foggy frosty gentle gilded golden
		grassy hazel hazy honey indigo ivory jade jolly lilac linen lively lucky lunar mellow
		merry minty misty mossy navy olive opal pearly plaid polar quiet rosy ruby rustic sandy
		satin silver snowy solar sunny teal velvet windy`)
	nouns = strings.Fields(`acorn alder aspen aster badger bamboo birch bison cedar clover comet
		condor crane cricket daisy dolphin falcon fern finch galaxy gecko hare heron iris koala
		lark lemur lily lotus lynx magpie maple marmot meteor moth nebula newt ocelot orbit
		orchid osprey otter panda penguin petrel planet poppy puffin quasar raven robin saturn
		sparrow spruce tulip walrus willow wren zinnia`)
)

var (
	word        = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	placeholder = regexp.MustCompile(`\{[^{}]*\}`)
)

const (
	mostTries  = 10000
	mostNumber = 9999
)

func (n Names) words(placeholder string) []string {
	own, builtIn := n.Adjectives, adjectives
	if placeholder == "{noun}" {
		own, builtIn = n.Nouns, nouns
	}
	if len(own) > 0 {
		return own
	}
	return builtIn
}

// check makes sure that everything the pattern can give is a name.
func (n Names) check() error {
	for key, list := range map[string][]string{"adjectives": n.Adjectives, "nouns": n.Nouns} {
		for _, w := range list {
			if !word.MatchString(w) {
				return fail(400, "names.%s: %q can't be in a name. Use small letters, digits and dashes.", key, w)
			}
		}
	}
	varies, unknown := false, ""
	longest := placeholder.ReplaceAllStringFunc(n.Pattern, func(p string) (longest string) {
		switch p {
		case "{adjective}", "{noun}":
			for _, w := range n.words(p) {
				if len(w) > len(longest) {
					longest = w
				}
			}
		case "{number}":
			longest = strconv.Itoa(mostNumber)
		case "{date}":
			return "1231"
		default:
			unknown = p
			return ""
		}
		varies = true
		return longest
	})
	if unknown != "" {
		return fail(400, "names.pattern: there is no %s, only {adjective}, {noun}, {number} and {date}.", unknown)
	}
	if !varies {
		return fail(400, "names.pattern: %q gives the same name each time. Add {adjective}, {noun} or {number}.", n.Pattern)
	}
	if !valid.MatchString(prefix + strings.TrimPrefix(longest, prefix)) {
		return fail(400, "names.pattern: %q can give %q, which can't be a name. Use small letters, digits and dashes, 42 at most.", n.Pattern, longest)
	}
	return nil
}

// pick returns a name that isn't taken. It goes through the names from a random one on.
func (n Names) pick(taken func(name string) bool, now time.Time) (string, error) {
	if err := n.check(); err != nil {
		return "", err
	}
	all := 1
	for _, p := range placeholder.FindAllString(n.Pattern, -1) {
		if (p == "{adjective}" || p == "{noun}") && all < 1<<40 {
			all *= len(n.words(p))
		}
	}
	start, numbers := rand.IntN(all), 1
	if strings.Contains(n.Pattern, "{number}") {
		numbers = mostNumber
	}
	for try := range min(all, mostTries) {
		for number := 1; number <= numbers; number++ {
			which := (start + try) % all
			name, err := CleanName(placeholder.ReplaceAllStringFunc(n.Pattern, func(p string) string {
				switch p {
				case "{number}":
					return strconv.Itoa(number)
				case "{date}":
					return now.Format("0102")
				}
				words := n.words(p)
				w := words[which%len(words)]
				which /= len(words)
				return w
			}))
			if err != nil {
				return "", err
			}
			if !taken(name) {
				return name, nil
			}
		}
	}
	return "", fail(409, "All names that %q gives are taken. Give a name, or change names.pattern.", n.Pattern)
}

// NewName is a free name, by the settings or by a pattern for this once.
func (r *Runtime) NewName(pattern string) (string, error) {
	config, err := LoadConfig()
	if err != nil {
		return "", err
	}
	if pattern != "" {
		config.Names.Pattern = pattern
	}
	machines, err := r.driver.Machines()
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, m := range machines {
		taken[m.Name] = true
	}
	r.mu.Lock()
	for name := range r.jobs {
		taken[name] = true
	}
	r.mu.Unlock()
	return config.Names.pick(func(name string) bool {
		if taken[name] {
			return true
		}
		_, err := os.Stat(logPath(name)) // of one that is gone
		return err == nil
	}, time.Now())
}

// makeNamed makes an orb with a new name.
func (r *Runtime) makeNamed(o NewOrb, then step) (made Orb, err error) {
	for range 5 { // someone else may take the name first
		o.Name, err = r.NewName(o.Pattern)
		if err != nil {
			return Orb{}, err
		}
		o.Pattern = ""
		made, err = r.makeOne(o, then)
		if known, ok := err.(Error); !ok || known.Status != 409 {
			return made, err
		}
	}
	return Orb{}, fmt.Errorf("found no free name")
}

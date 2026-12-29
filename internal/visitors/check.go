package visitors

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"deploy-platform/internal/store"
)

// The risk check looks for what people shouldn't put on someone else's server.
// It explains what it found, but it's not the protection: anyone can disguise
// code well enough to get past it. The locked box in box.go is the protection.

type rule struct {
	// Searching for a plain word is much faster than looksLike, so we only try
	// looksLike on code that has one of these.
	words      []string
	looksLike  *regexp.Regexp
	title, why string
}

var rules = []rule{
	{[]string{"password"}, regexp.MustCompile(`(?i)type\s*[=:]\s*\\?["'{]*password\b|\.type\s*=\s*["']password`),
		"Asks for a password", "Fake login pages are the most common way to trick people, so apps here can't ask for passwords. Take the password field out to try again."},
	{[]string{"cc-", "cvv", "cvc", "card"}, regexp.MustCompile(`(?i)autocomplete\s*[=:]\s*["'{]*cc-(number|csc|exp)|(name|id|placeholder)\s*[=:]\s*["'{]*(cvv|cvc|card[-_ ]?number)\b`),
		"Asks for card details", "Apps here can't ask for card numbers, not even as a demo."},
	{[]string{"stratum+", "coin", "cryptonight", "xmrig", "randomx", "minexmr", "nicehash"}, regexp.MustCompile(`(?i)stratum\+(tcp|ssl)|coinhive|cryptonight|xmrig|coin-?imp\b|randomx|minexmr|nicehash`),
		"Looks like cryptocurrency mining", "Mining isn't allowed on this server."},
	{[]string{"akia", "gh", "github_pat", "_live_", "xox", "aiza", "sk-", "private key"}, regexp.MustCompile(`AKIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{36}|github_pat_[A-Za-z0-9_]{60}|[sr]k_live_[A-Za-z0-9]{20}|xox[abpr]-[A-Za-z0-9-]{20}|AIza[0-9A-Za-z_-]{35}|sk-[A-Za-z0-9_-]{40}|-----BEGIN [A-Z ]*PRIVATE KEY-----`),
		"Contains a secret key", "Other people could find and use this key. Remove it, and make a new one where you got it, because this one may already be known."},
	{[]string{"child_process", "worker_threads", "process.binding"}, regexp.MustCompile(`\bchild_process\b|\bworker_threads\b.*eval\s*:\s*true|process\.binding\s*\(`),
		"Starts other programs", "Apps here can only run their own code."},
	{[]string{"docker.sock", "/proc/", "cgroup", "nsenter", "release_agent"}, regexp.MustCompile(`(?i)/var/run/docker\.sock|/proc/(self|1)/(root|environ|mem|exe)|/sys/fs/cgroup|\bnsenter\b|release_agent`),
		"Tries to look outside its box", "This is how an app would look for a way out into the server."},
	{[]string{"eval", "function"}, regexp.MustCompile(`(eval|Function)\s*\(\s*(atob|Buffer\.from|unescape|decodeURIComponent|String\.fromCharCode)\s*\(`),
		"Hides what it does", "This runs code that is stored in a scrambled form, so nobody can check it."},
}

func (r rule) find(text, words string) []int {
	for _, w := range r.words {
		if strings.Contains(words, w) {
			return r.looksLike.FindStringIndex(text)
		}
	}
	return nil
}

// Programs for Linux, Windows and Mac start with these bytes.
var programs = [][]byte{[]byte("\x7fELF"), []byte("MZ\x90"), {0xcf, 0xfa, 0xed, 0xfe}, {0xca, 0xfe, 0xba, 0xbe}}

const (
	maxFindings = 5
	maxCode     = 15 << 20 // more than any upload of source code needs
)

var errTooMuchCode = problem("There's more than 15 MB of code. Leave out what the app doesn't need")

// check reads every file and returns what it doesn't like, or nothing.
func check(dir fs.FS) ([]store.Finding, error) {
	var found []store.Finding
	code := 0
	err := fs.WalkDir(dir, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() || len(found) >= maxFindings {
			return err
		}
		f, err := dir.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		// In parts, so a huge file can't use up our memory. Each part starts with
		// the end of the one before, in case something was cut in two.
		buf, kept, line := make([]byte, 1<<20), 0, 1
		for seen := map[string]bool{}; ; {
			n, err := io.ReadFull(f, buf[kept:])
			body := buf[:kept+n]
			for _, one := range checkPart(name, body, line) {
				if !seen[one.Title] {
					seen[one.Title] = true
					found = append(found, one)
				}
			}
			if readable(name, body) {
				if code += n; code > maxCode {
					return errTooMuchCode
				}
			}
			if err != nil {
				return nil //nolint:nilerr // that was the end of the file
			}
			if !readable(name, body) {
				return nil
			}
			kept = copy(buf, body[len(body)-4096:])
			line += bytes.Count(body[:len(body)-kept], []byte("\n"))
		}
	})
	if len(found) > maxFindings {
		found = found[:maxFindings]
	}
	return found, err
}

func checkPart(name string, body []byte, line int) []store.Finding {
	for _, start := range programs {
		if line == 1 && bytes.HasPrefix(body, start) {
			return []store.Finding{{File: name, Title: "Contains a program", Why: "Upload the source code only. The build makes everything else."}}
		}
	}
	if !readable(name, body) {
		return nil
	}
	var found []store.Finding
	if path.Base(name) == "package.json" {
		found = checkScripts(name, body)
	}
	text := strings.ToValidUTF8(string(body), "?")
	plain := undisguise(text)
	textWords, plainWords := strings.ToLower(text), strings.ToLower(plain)
	for _, r := range rules {
		if at := r.find(text, textWords); at != nil {
			found = append(found, store.Finding{File: name, Line: line + strings.Count(text[:at[0]], "\n"), Title: r.title, Why: r.why})
		} else if r.find(plain, plainWords) != nil {
			found = append(found, store.Finding{File: name, Title: r.title, Why: "It's written in a disguised way. " + r.why})
		}
	}
	return found
}

// readable leaves out pictures and documentation, where a word like "mining"
// harms nobody.
func readable(name string, body []byte) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".txt", ".svg", ".map", ".lock":
		return false
	}
	switch path.Base(name) {
	case "package-lock.json", "npm-shrinkwrap.json":
		return false
	}
	return !bytes.Contains(body[:min(len(body), 1024)], []byte{0})
}

// checkScripts refuses packages that run something while they're installed.
func checkScripts(name string, body []byte) []store.Finding {
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(body, &pkg) != nil {
		return nil // the build will say what's wrong with it
	}
	for _, s := range []string{"preinstall", "install", "postinstall"} {
		if pkg.Scripts[s] == "" {
			continue
		}
		line := 0
		if at := strings.Index(string(body), `"`+s+`"`); at >= 0 {
			line = 1 + strings.Count(string(body[:at]), "\n")
		}
		return []store.Finding{{File: name, Line: line, Title: "Runs a script during install",
			Why: `Harmful packages often hide in "` + s + `" scripts. Move what it does to the "build" script.`}}
	}
	return nil
}

var (
	joined  = regexp.MustCompile("[\"'`]\\s*\\+\\s*[\"'`]")                                        // 'child_' + 'process'
	escaped = regexp.MustCompile(`\\x([0-9a-fA-F]{2})|\\u00([0-9a-fA-F]{2})|&#x([0-9a-fA-F]{2});`) // \x70 or &#x70;
	encoded = regexp.MustCompile("[\"'`]([A-Za-z0-9+/]{12,}={0,2})[\"'`]")                         // base64
)

// undisguise undoes the easy tricks for hiding a word: cutting it in pieces,
// writing its letters as numbers, and base64.
func undisguise(text string) string {
	if strings.Contains(text, `\`) || strings.Contains(text, "&#x") {
		text = escaped.ReplaceAllStringFunc(text, func(s string) string {
			n, err := strconv.ParseUint(strings.Trim(s, `\xu&#;`), 16, 8)
			if err != nil {
				return s
			}
			return string(rune(n))
		})
	}
	if strings.Contains(text, "+") {
		text = joined.ReplaceAllString(text, "")
	}
	var more strings.Builder
	for _, m := range encoded.FindAllStringSubmatch(text, 500) {
		b, err := base64.StdEncoding.DecodeString(m[1])
		if err == nil && utf8.Valid(b) {
			more.WriteString("\n")
			more.Write(b)
		}
	}
	return text + more.String()
}

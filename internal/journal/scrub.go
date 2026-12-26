package journal

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	// NAME=value or NAME: value, where the name suggests a credential.
	namedSecret = regexp.MustCompile(`(?i)\b([A-Z0-9_.-]*(?:pass(?:word|wd)?|secret|token|api[-_]?key|private[-_]?key|credential)[A-Z0-9_.-]*)(["']?\s*[=:]\s*["']?)([^\s"'` + "`" + `,;]+)`)
	// Tokens recognisable by their form, wherever they appear.
	knownToken = regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{20,}|glpat-[A-Za-z0-9_-]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9_-]{20,}|(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{10,}|whsec_[A-Za-z0-9]{10,}|AIza[0-9A-Za-z_-]{30,}|npm_[A-Za-z0-9]{20,}|pypi-[A-Za-z0-9_-]{20,}|xox[abpr]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})`)
	pemBlock   = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
)

// scrub takes credentials out of text a person or an agent wrote before it is
// kept: the values of credentials in the files given, anything written as a
// credential's name and value, and tokens known by their form.
func scrub(text string, files []string) string {
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil || len(data) > maxFile {
			continue
		}
		values, ok := Flat(filepath.Base(f), data)
		if !ok {
			continue
		}
		for k, v := range values {
			if Secret(k) && len(v) >= 4 {
				text = strings.ReplaceAll(text, v, credential)
			}
			for _, m := range inURL.FindAllStringSubmatch(v, -1) {
				if len(m[2]) >= 4 {
					text = strings.ReplaceAll(text, m[2], credential)
				}
			}
		}
	}
	text = namedSecret.ReplaceAllString(text, "$1$2"+credential)
	text = inURL.ReplaceAllString(text, "${1}"+credential+"@")
	text = replaceGroup(inValue, text, credential)
	// NAME=value and a JSON env entry, {"name": NAME, "value": value}, where
	// the name and value together say it is a credential, as SMTP_LOGIN=user:pass.
	text = replaceWhen(namedValue, text, func(m []string) bool { return Secret(m[1]) || loginPair(m[1], m[2]) })
	text = replaceWhen(jsonEnv, text, func(m []string) bool { return Credential(m[1], m[2]) })
	text = pemBlock.ReplaceAllString(text, credential)
	return knownToken.ReplaceAllString(text, credential)
}

var (
	namedValue = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_.-]*)=([^\s'"]+)`)
	jsonEnv    = regexp.MustCompile(`"name"\s*:\s*"([^"]+)"\s*,\s*"value"\s*:\s*"([^"]*)"`)
)

// replaceWhen puts the credential mark in place of the second group of each
// match of re that secret says holds a credential.
func replaceWhen(re *regexp.Regexp, text string, secret func([]string) bool) string {
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
		groups := []string{text[m[0]:m[1]], text[m[2]:m[3]], text[m[4]:m[5]]}
		if m[4] == m[5] || groups[2] == credential || !secret(groups) {
			continue
		}
		b.WriteString(text[last:m[4]])
		b.WriteString(credential)
		last = m[5]
	}
	b.WriteString(text[last:])
	return b.String()
}

// replaceGroup puts repl in place of the first group of each match of re.
func replaceGroup(re *regexp.Regexp, text, repl string) string {
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
		if m[2] < 0 {
			continue
		}
		b.WriteString(text[last:m[2]])
		b.WriteString(repl)
		last = m[3]
	}
	b.WriteString(text[last:])
	return b.String()
}

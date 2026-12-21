package promote

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	envValue = regexp.MustCompile(`env\.\?name=([^.;]+)(;@\d+)?\.value$`)
	camel    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

// Readable turns a configuration path into words a person would use. The path
// itself stays available for anyone who wants it.
func Readable(path string) string {
	// A key in a settings file is already the name people know it by.
	if settingsKey.MatchString(path) {
		return path
	}
	path = listIndex.ReplaceAllString(path, "")
	if m := envValue.FindStringSubmatch(path); m != nil {
		return m[1]
	}
	var words []string
	for _, part := range strings.Split(path, ".") {
		switch {
		case part == "", strings.HasPrefix(part, "?"), part == "spec", part == "template", part == "containers", part == "metadata":
			continue
		}
		// A dot inside a key, as in nvidia.com/gpu.pool, is written ~1.
		part = strings.ReplaceAll(part, "~1", ".")
		words = append(words, strings.ToLower(camel.ReplaceAllString(part, "$1 $2")))
	}
	if len(words) > 3 {
		words = words[len(words)-3:]
	}
	if len(words) == 0 {
		return path
	}
	text := []rune(strings.Join(words, " "))
	text[0] = unicode.ToUpper(text[0])
	return string(text)
}

var settingsKey = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// Named gives a value the name a person would use for it. In a settings file
// that is its own key, as written. Elsewhere it is the readable form of its
// path, or the resource itself when the whole resource is meant.
func Named(resource, path string) string {
	// The reason written beside a value is held as a comment pseudo-field.
	if i := strings.Index(path, "$comment$line$"); i >= 0 {
		return "Reason beside " + Named(resource, path[:i]+path[i+len("$comment$line$"):])
	}
	switch {
	case path == "":
		return resource
	case strings.HasPrefix(resource, "NoSchema"):
		return listIndex.ReplaceAllString(path, "")
	}
	return strings.TrimSpace(Readable(path))
}

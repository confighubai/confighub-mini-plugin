package journal

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// This file reads which files a shell line writes, before it runs, for field
// locks. Where the new contents can be told from the line, they are; where only
// the file can be, as for jq ... > file, the write is marked unknown, so that a
// lock can still hold. What neither can be told of, as what a script does, is
// compared after the command has run.

// A shellPiece is part of a word: as written, or with $ still to be expanded.
type shellPiece struct {
	text    string
	quoted  bool
	expands bool
}

type shellWord []shellPiece

type shellRedirect struct {
	op      string
	to      shellWord
	heredoc *string // the text of a here-document, for << and <<-
	expands bool    // that text is expanded by the shell
}

// A shellCommand is one command of a line, with what surrounds it.
type shellCommand struct {
	words     []shellWord
	redirects []shellRedirect
	piped     bool // reads what the command before it writes
	opens     int  // subshells opened just before it
	closes    int  // subshells closed just after it
}

// scanShell splits a shell line into its commands. It knows quotes, comments,
// here-documents, redirections and subshells, and takes $(...) and `...` as
// text it cannot expand. A line it cannot follow yields what it read so far.
func scanShell(line string) []shellCommand {
	var out []shellCommand
	var cur shellCommand
	var word shellWord
	inWord := false
	type wait struct {
		cmd, redirect int
		end           string
		tabs          bool
	}
	var waiting []wait
	pendingOp := ""

	add := func(p shellPiece) {
		inWord = true
		if n := len(word); n > 0 && word[n-1].quoted == p.quoted && word[n-1].expands == p.expands {
			word[n-1].text += p.text
			return
		}
		word = append(word, p)
	}
	endWord := func() {
		if !inWord {
			return
		}
		w := word
		word, inWord = nil, false
		if pendingOp == "" {
			cur.words = append(cur.words, w)
			return
		}
		r := shellRedirect{op: pendingOp, to: w}
		if pendingOp == "<<" || pendingOp == "<<-" {
			end, quoted := "", false
			for _, p := range w {
				end += p.text
				quoted = quoted || p.quoted
			}
			r.expands = !quoted
			waiting = append(waiting, wait{len(out), len(cur.redirects), end, pendingOp == "<<-"})
		}
		cur.redirects = append(cur.redirects, r)
		pendingOp = ""
	}
	endCommand := func(pipe bool) {
		endWord()
		pendingOp = ""
		out = append(out, cur)
		cur = shellCommand{piped: pipe}
	}

	for i := 0; i < len(line); i++ {
		c := line[i]
		next := byte(0)
		if i+1 < len(line) {
			next = line[i+1]
		}
		switch {
		case c == '\\':
			if next != '\n' && next != 0 {
				add(shellPiece{text: string(next), quoted: true})
			}
			i++
		case c == '\'':
			end := strings.IndexByte(line[i+1:], '\'')
			if end < 0 {
				return out
			}
			add(shellPiece{text: line[i+1 : i+1+end], quoted: true})
			i += end + 1
		case c == '"':
			var b strings.Builder
			j := i + 1
			for ; j < len(line) && line[j] != '"'; j++ {
				if line[j] == '\\' && j+1 < len(line) {
					switch line[j+1] {
					case '$', '`':
						add(shellPiece{text: b.String(), quoted: true, expands: true})
						b.Reset()
						add(shellPiece{text: string(line[j+1]), quoted: true})
					case '"', '\\':
						b.WriteByte(line[j+1])
					case '\n':
					default:
						b.WriteString(line[j : j+2])
					}
					j++
					continue
				}
				if n := substitution(line[j:]); n > 0 {
					b.WriteString(line[j : j+n])
					j += n - 1
					continue
				}
				b.WriteByte(line[j])
			}
			if j >= len(line) {
				return out
			}
			add(shellPiece{text: b.String(), quoted: true, expands: true})
			i = j
		case substitution(line[i:]) > 0:
			n := substitution(line[i:])
			add(shellPiece{text: line[i : i+n], expands: true})
			i += n - 1
		case c == '#' && !inWord:
			end := strings.IndexByte(line[i:], '\n')
			if end < 0 {
				i = len(line)
			} else {
				i += end - 1
			}
		case c == ' ' || c == '\t' || c == '\r':
			endWord()
		case c == '\n':
			endCommand(false)
			for _, w := range waiting {
				var body []string
				for i+1 <= len(line) {
					rest := line[i+1:]
					end := strings.IndexByte(rest, '\n')
					last := end < 0
					if last {
						end = len(rest)
					}
					l := rest[:end]
					i += end + 1
					if w.tabs {
						l = strings.TrimLeft(l, "\t")
					}
					if l == w.end || last {
						if last && l != w.end && l != "" {
							body = append(body, l)
						}
						break
					}
					body = append(body, l)
				}
				text := strings.Join(body, "\n")
				if len(body) > 0 {
					text += "\n"
				}
				out[w.cmd].redirects[w.redirect].heredoc = &text
			}
			waiting = nil
		case c == ';':
			endCommand(false)
		case c == '&' && next == '&':
			endCommand(false)
			i++
		case c == '|' && next == '|':
			endCommand(false)
			i++
		case c == '|':
			endCommand(true)
			if next == '&' {
				i++
			}
		case c == '&' && next != '>':
			endCommand(false)
		case c == '(':
			if len(cur.words) == 0 && !inWord {
				cur.opens++
			}
		case c == ')':
			endWord()
			cur.closes++
			endCommand(false)
		case c == '>' || c == '<' || c == '&':
			fd := ""
			if inWord && len(word) == 1 && !word[0].quoted && strings.Trim(word[0].text, "0123456789") == "" {
				fd = word[0].text
				word, inWord = nil, false
			}
			endWord()
			j := i
			for j < len(line) && strings.IndexByte("<>&|-", line[j]) >= 0 && j-i < 3 {
				// The - of <<- is part of the operator; that of > -x is not.
				if line[j] == '-' && line[i:j] != "<<" {
					break
				}
				if line[j] == '|' && line[i:j] != ">" {
					break
				}
				j++
			}
			op := line[i:j]
			if op == ">|" {
				op = ">"
			}
			if fd != "" && fd != "1" && fd != "0" {
				op = "other" // standard error, or a file of the command's own
			}
			pendingOp = op
			i = j - 1
		default:
			add(shellPiece{text: string(c), expands: true})
		}
	}
	endCommand(false)
	return out
}

// substitution is the length of the $(...) or `...` that s starts with, or 0.
func substitution(s string) int {
	if strings.HasPrefix(s, "`") {
		if end := strings.IndexByte(s[1:], '`'); end >= 0 {
			return end + 2
		}
		return 0
	}
	if !strings.HasPrefix(s, "$(") {
		return 0
	}
	depth, quote := 0, byte(0)
	for i := 1; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return 0
}

var shellVariable = regexp.MustCompile(`\$(?:([A-Za-z_][A-Za-z0-9_]*)|\{([A-Za-z_][A-Za-z0-9_]*)\})`)

// A shellWrite is a file a shell line writes.
type shellWrite struct {
	path    string
	after   []byte
	deleted bool
	// unknown says the line writes the file, but not with what.
	unknown bool
	// maybe says the write leaves the rest of the file, or may not happen:
	// text added to its end, or code that names the file and writes some file.
	maybe bool
}

// fileThen is a file as an earlier command of the line leaves it.
type fileThen struct {
	data    []byte
	known   bool
	deleted bool
}

// A shellReader follows a line's commands in order: the folder they run in, the
// variables they set, and the files they have written so far.
type shellReader struct {
	cwd    string // "" when it is not known
	vars   map[string]string
	files  map[string]fileThen
	writes []shellWrite
	// Every existing file the line names, and every folder it works in.
	named, folders []string
}

// readShell reads which files a line writes, names and runs beside.
func readShell(line, cwd string) *shellReader {
	r := &shellReader{cwd: cwd, vars: map[string]string{}, files: map[string]fileThen{}, folders: []string{cwd}}
	r.run(line, 0)
	return r
}

const maxShellDepth = 3 // bash -c "bash -c ..."

// shellKeywords come before a command without being one.
var shellKeywords = map[string]bool{"if": true, "then": true, "elif": true, "else": true, "while": true, "until": true, "do": true,
	"!": true, "{": true, "}": true, "fi": true, "done": true}

func (r *shellReader) run(line string, depth int) {
	var stack []string
	var out *string // what the command before printed, when known
	for _, c := range scanShell(line) {
		for i := 0; i < c.opens; i++ {
			stack = append(stack, r.cwd)
		}
		in := out
		if !c.piped {
			in = nil
		}
		out = r.command(c, in, depth)
		for i := 0; i < c.closes && len(stack) > 0; i++ {
			r.cwd, stack = stack[len(stack)-1], stack[:len(stack)-1]
		}
	}
}

// expand is a word as the shell would pass it, and whether that is known.
func (r *shellReader) expand(w shellWord) (string, bool) {
	var b strings.Builder
	known := true
	for i, p := range w {
		text := p.text
		if i == 0 && !p.quoted && (text == "~" || strings.HasPrefix(text, "~/")) {
			if home, err := os.UserHomeDir(); err == nil {
				text = home + text[1:]
			}
		}
		if p.expands {
			text = shellVariable.ReplaceAllStringFunc(text, func(v string) string {
				name := strings.Trim(v, "${}")
				if value, ok := r.vars[name]; ok {
					return value
				}
				if name == "PWD" && r.cwd != "" {
					return r.cwd
				}
				if home, err := os.UserHomeDir(); name == "HOME" && err == nil {
					return home
				}
				known = false
				return v
			})
			if strings.ContainsAny(text, "$`") {
				known = false
			}
		}
		b.WriteString(text)
	}
	return b.String(), known
}

// path is a name as a whole path, or "" when the folder is not known.
func (r *shellReader) path(name string) string {
	if name == "" {
		return ""
	}
	if !filepath.IsAbs(name) {
		if r.cwd == "" {
			return ""
		}
		name = filepath.Join(r.cwd, name)
	}
	return filepath.Clean(name)
}

// paths are the files a word names, with its * and ? expanded.
func (r *shellReader) paths(name string) []string {
	p := r.path(name)
	if p == "" {
		return nil
	}
	if strings.ContainsAny(name, "*?[") {
		if found, err := filepath.Glob(p); err == nil && len(found) > 0 {
			return found
		}
	}
	return []string{p}
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (r *shellReader) name(path string) {
	if path != "" && isFile(path) {
		r.named = append(r.named, path)
	}
}

// read is a file as the commands so far leave it.
func (r *shellReader) read(path string) ([]byte, bool) {
	if f, ok := r.files[path]; ok {
		return f.data, f.known
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, false
	}
	data, err := os.ReadFile(path)
	return data, err == nil
}

func (r *shellReader) write(path string, data []byte, known bool) {
	if path == "" {
		return
	}
	r.files[path] = fileThen{data: data, known: known}
	r.writes = append(r.writes, shellWrite{path: path, after: data, unknown: !known})
}

func (r *shellReader) remove(path string) {
	if path == "" {
		return
	}
	r.files[path] = fileThen{known: true, deleted: true}
	r.writes = append(r.writes, shellWrite{path: path, deleted: true})
}

// send writes a command's output to a file.
func (r *shellReader) send(path string, out *string, appends bool) {
	if path == "" {
		return
	}
	if !appends {
		if out == nil {
			r.write(path, nil, false)
		} else {
			r.write(path, []byte(*out), true)
		}
		return
	}
	if out != nil {
		before, ok := r.read(path)
		if ok || !isFile(path) {
			r.write(path, append(append([]byte{}, before...), *out...), true)
			return
		}
	}
	r.files[path] = fileThen{}
	r.writes = append(r.writes, shellWrite{path: path, unknown: true, maybe: true})
}

// writesInCode is what a program given on the command line does to write a file.
var writesInCode = regexp.MustCompile(`open\s*\([^)]*,\s*(?:mode\s*=\s*)?['"][rbt]*[wax+]|write_text|write_bytes|writeFile|writeTextFile|\bBun\.write|createWriteStream|File\.write|file_put_contents|os\.(?:replace|rename|remove|unlink)|shutil\.|rename(?:Sync)?\s*\(|unlink(?:Sync)?\s*\(|FileUtils`)

var quotedText = regexp.MustCompile(`'([^'\n]+)'|"([^"\n]+)"`)

var inPlaceFlag = regexp.MustCompile(`^-[A-Za-z0-9]*i`)

// interpreter says a command runs code given on its line or its input.
func interpreter(name string) bool {
	for _, p := range []string{"python", "node", "ruby", "perl", "php", "deno", "bun", "tsx"} {
		if name == p || strings.HasPrefix(name, p) && strings.Trim(name[len(p):], "0123456789.") == "" {
			return true
		}
	}
	return false
}

// command follows one command, and returns what it prints, when that is known.
func (r *shellReader) command(c shellCommand, in *string, depth int) *string {
	var words []string
	var known []bool
	for _, w := range c.words {
		text, ok := r.expand(w)
		if len(words) == 0 && shellKeywords[text] && !w[0].quoted {
			continue
		}
		words, known = append(words, text), append(known, ok)
	}
	// A line of assignments sets variables for the commands after it.
	set := 0
	for set < len(words) && assignment.MatchString(words[set]) {
		set++
	}
	if set > 0 && set == len(words) {
		for i, w := range words {
			name, value, _ := strings.Cut(w, "=")
			if known[i] {
				r.vars[name] = value
			} else {
				delete(r.vars, name)
			}
		}
	}
	if len(words) > 1 && (words[0] == "for" || words[0] == "read") {
		delete(r.vars, words[1])
	}
	args := unwrap(append([]string(nil), words...))
	allKnown := true
	for _, ok := range known {
		allKnown = allKnown && ok
	}

	// What is given to the command to read.
	var code string
	for _, rd := range c.redirects {
		switch rd.op {
		case "<<", "<<-":
			in = nil
			if rd.heredoc != nil {
				code += *rd.heredoc
				if !rd.expands || !strings.ContainsAny(*rd.heredoc, "$`") {
					in = rd.heredoc
				}
			}
		case "<<<":
			in = nil
			if text, ok := r.expand(rd.to); ok {
				text += "\n"
				in = &text
				code += text
			}
		case "<":
			in = nil
			if text, ok := r.expand(rd.to); ok {
				r.name(r.path(text))
				if data, ok := r.read(r.path(text)); ok {
					s := string(data)
					in = &s
				}
			}
		}
	}
	for _, a := range args {
		if len(a) < 4096 {
			for _, p := range r.paths(a) {
				r.name(p)
			}
		}
	}

	var out *string
	if len(args) == 0 {
		empty := ""
		out = &empty
	} else {
		out = r.effect(args, allKnown, in, code, depth)
	}

	printed := out
	for _, rd := range c.redirects {
		switch rd.op {
		case ">", ">>", "&>", "&>>", ">&":
			to, ok := r.expand(rd.to)
			if !ok || rd.op == ">&" && strings.Trim(to, "0123456789-") == "" {
				continue
			}
			if p := r.path(to); p != "" && !strings.HasPrefix(p, "/dev/") {
				r.send(p, out, strings.HasSuffix(rd.op, ">>"))
			}
			empty := ""
			printed = &empty
		}
	}
	return printed
}

// effect is what a command does to files, and what it prints, when known.
func (r *shellReader) effect(args []string, allKnown bool, in *string, code string, depth int) *string {
	name, args := filepath.Base(args[0]), args[1:]
	var plain []string
	flags := ""
	for i, a := range args {
		if a == "--" {
			plain = append(plain, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			if !strings.HasPrefix(a, "--") {
				flags += a[1:]
			}
			continue
		}
		plain = append(plain, a)
	}
	unknownFiles := func(names []string) {
		for _, n := range names {
			for _, p := range r.paths(n) {
				if isFile(p) {
					r.write(p, nil, false)
				}
			}
		}
	}

	switch {
	case name == "git":
		for _, pw := range gitRestoreWrites(args, r.cwd) {
			r.write(pw.path, pw.after, false)
		}
	case name == "cd" || name == "pushd":
		to := ""
		if len(plain) > 0 {
			to = plain[0]
		} else if home, err := os.UserHomeDir(); err == nil {
			to = home
		}
		if r.cwd = r.path(to); !allKnown || to == "-" {
			r.cwd = ""
		}
		if info, err := os.Stat(r.cwd); err != nil || !info.IsDir() {
			// The shell stays where it was, or the line ends; nothing is
			// taken to be written in a folder that is not there.
			r.cwd = ""
			return nil
		}
		r.folders = append(r.folders, r.cwd)
	case name == "bash" || name == "sh" || name == "zsh":
		script := code
		for i, a := range args {
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.HasSuffix(a, "c") && i+1 < len(args) {
				script = args[i+1]
				break
			}
		}
		if script != "" && depth < maxShellDepth {
			was := r.cwd
			r.run(script, depth+1)
			r.cwd = was
		}
	case name == "echo":
		if !allKnown {
			return nil
		}
		end := "\n"
		if len(args) > 0 && args[0] == "-n" {
			args, end = args[1:], ""
		}
		if len(args) > 0 && strings.HasPrefix(args[0], "-") {
			return nil
		}
		text := strings.Join(args, " ") + end
		return &text
	case name == "printf":
		if len(args) != 1 || !allKnown || strings.Contains(args[0], "%") {
			return nil
		}
		text := strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\\`, `\`).Replace(args[0])
		return &text
	case name == "cat":
		if flags != "" {
			return nil
		}
		if len(plain) == 0 {
			return in
		}
		text := ""
		for _, n := range plain {
			for _, p := range r.paths(n) {
				data, ok := r.read(p)
				if !ok {
					return nil
				}
				text += string(data)
			}
		}
		return &text
	case name == "tee" || name == "sponge":
		for _, n := range plain {
			r.send(r.path(n), in, strings.Contains(flags, "a"))
		}
		return in
	case name == "sed" || name == "gsed":
		r.sed(args, unknownFiles)
	case name == "perl" && hasInPlace(args):
		r.perl(args, unknownFiles)
	case name == "ruby" && hasInPlace(args):
		unknownFiles(plain)
	case name == "yq" || name == "dasel" || name == "crudini":
		if strings.Contains(flags, "i") || slices.Contains(args, "--inplace") || slices.Contains(args, "--in-place") || slices.Contains(args, "--set") {
			unknownFiles(plain)
		}
	case name == "truncate":
		unknownFiles(plain)
	case name == "dd":
		for _, a := range args {
			if to, ok := strings.CutPrefix(a, "of="); ok {
				r.write(r.path(to), nil, false)
			}
		}
	case name == "rm" || name == "unlink":
		for _, n := range plain {
			for _, p := range r.paths(n) {
				if isFile(p) {
					r.remove(p)
				}
			}
		}
	case name == "cp" || name == "mv" || name == "install":
		if len(plain) < 2 || strings.Contains(flags, "n") || strings.Contains(flags, "t") {
			break
		}
		to := r.path(plain[len(plain)-1])
		info, err := os.Stat(to)
		intoFolder := err == nil && info.IsDir()
		for _, n := range plain[:len(plain)-1] {
			for _, from := range r.paths(n) {
				if !intoFolder && err != nil && !isFile(from) && r.files[from].data == nil && !r.files[from].known {
					continue
				}
				dst := to
				if intoFolder && to != "" {
					dst = filepath.Join(to, filepath.Base(from))
				}
				if from == "" || dst == from {
					continue
				}
				data, ok := r.read(from)
				r.write(dst, data, ok)
				if name == "mv" {
					r.remove(from)
				}
			}
		}
	case interpreter(name):
		for i, a := range args {
			if (a == "-c" || a == "-e" || a == "--eval" || a == "-r" || a == "-p" || a == "eval") && i+1 < len(args) {
				code += "\n" + args[i+1]
			}
		}
		r.code(code, plain)
	}
	return nil
}

func hasInPlace(args []string) bool {
	for _, a := range args {
		if a == "-e" || !strings.HasPrefix(a, "-") {
			// Only the options before the code are the interpreter's own.
			continue
		}
		if !strings.HasPrefix(a, "--") && inPlaceFlag.MatchString(a) {
			return true
		}
	}
	return false
}

// sed follows sed -i: a plain substitution as it would be, anything else as a
// write of the files it is given.
func (r *shellReader) sed(args []string, unknownFiles func([]string)) {
	inPlace := false
	for _, a := range args {
		if a == "--in-place" || strings.HasPrefix(a, "--in-place=") || !strings.HasPrefix(a, "--") && inPlaceFlag.MatchString(a) {
			inPlace = true
		}
	}
	if !inPlace {
		return
	}
	edit, files, ok := sedEdit(args)
	if !ok {
		unknownFiles(args)
		return
	}
	for _, f := range files {
		for _, p := range r.paths(f) {
			if data, known := r.read(p); known {
				r.write(p, edit(data), true)
			} else if isFile(p) {
				r.write(p, nil, false)
			}
		}
	}
}

// perl follows perl -pi -e 's/a/b/' as the sed it reads as.
func (r *shellReader) perl(args []string, unknownFiles func([]string)) {
	as := []string{"-E", "-i"}
	simple := true
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case strings.HasPrefix(a, "-"):
			if strings.ContainsAny(a, "0nM") {
				simple = false
			}
			if strings.HasSuffix(a, "e") && i+1 < len(args) {
				i++
				code := strings.TrimSuffix(strings.TrimSpace(args[i]), ";")
				if strings.ContainsAny(code, "$@") {
					simple = false
				}
				as = append(as, "-e", code)
			}
		default:
			as = append(as, a)
		}
	}
	if simple {
		r.sed(as, unknownFiles)
		return
	}
	unknownFiles(args)
}

// code notes the files a program on the command line names, and marks them
// written when the program writes any file.
func (r *shellReader) code(code string, args []string) {
	if code == "" {
		return
	}
	var files []string
	for _, m := range quotedText.FindAllStringSubmatch(code, -1) {
		if p := r.path(m[1] + m[2]); p != "" && isFile(p) {
			files = append(files, p)
		}
	}
	if strings.Contains(code, "argv") || strings.Contains(code, "ARGV") {
		for _, a := range args {
			if len(a) < 4096 {
				if p := r.path(a); p != "" && isFile(p) {
					files = append(files, p)
				}
			}
		}
	}
	writes := writesInCode.MatchString(code)
	for _, p := range files {
		r.name(p)
		if writes {
			r.writes = append(r.writes, shellWrite{path: p, unknown: true, maybe: true})
		}
	}
}

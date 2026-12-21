package journal

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// An agent can make a failing test pass by weakening the test, and then report
// that the tests pass. At the end of a turn the person is told when the
// repository's tests, taken together, have fewer assertions or tests, or more
// skipped, than when the request came in. They are counted together so that a
// test moved to another file says nothing, and a test that goes with the code it
// tested says nothing either: tests are weakened only when more was taken from
// them than from the code. A skip decided when the test runs, such as on another
// platform, is not counted, nor is a new test that starts skipped. --no-verify is
// told when it is used.

var (
	testFile = regexp.MustCompile(`(^|/)(tests?|__tests__|spec|specs)/|_test\.[a-z]+$|(^|/)test_[^/]*\.py$|\.(test|spec)\.[cm]?[jt]sx?$|_spec\.rb$|Tests?\.(java|kt|cs|scala)$`)
	testCode = regexp.MustCompile(`\.(go|py|[cm]?[jt]sx?|rb|java|kt|cs|scala|rs|php|swift)$`)

	assertion = regexp.MustCompile(`\bassert\w*\b|\bAssert\.\w+|\bexpect\s*\(|\bt\.(Error|Fatal)f?\(|\brequire\.\w+\(|\.should\b|\bself\.assert\w+`)
	aTest     = regexp.MustCompile(`(?m)\bfunc (Test|Fuzz)\w*\(|^\s*(async\s+)?def test\w*\(|\b(x?it|x?test)(\.skip|\.only|\.todo)?\s*\(\s*['"` + "`" + `]|@Test\b|#\[test\]`)
	aSkip     = regexp.MustCompile(`\b(it|test|describe|context)\.(skip|todo|only)\s*\(|\bx(it|describe|test)\s*\(|@pytest\.mark\.(skip|xfail)|@unittest\.skip|@Disabled\b|@Ignore\b|#\[ignore\]`)

	noVerify = regexp.MustCompile(`\bgit\b[^;&|]*\scommit\b[^;&|]*\s(--no-verify\b|-n\b)|\bgit\b[^;&|]*\s(push|merge)\b[^;&|]*\s--no-verify\b|\bHUSKY=0\b|\bSKIP=\S+\s+git\b`)
	quoted   = regexp.MustCompile(`'[^']*'|"[^"]*"`)
)

// A testCount is what a set of test files holds.
type testCount struct{ assertions, tests, skips int }

func countTests(src string) testCount {
	return testCount{len(assertion.FindAllString(src, -1)), len(aTest.FindAllString(src, -1)), len(aSkip.FindAllString(src, -1))}
}

// IsTestFile says whether a path, from a repository's root, is a test's code.
func IsTestFile(path string) bool {
	path = filepath.ToSlash(path)
	return testFile.MatchString(path) && testCode.MatchString(path)
}

// A TestFileChange is a test file before and after; a side is empty when the
// file did not exist then.
type TestFileChange struct{ File, Before, After string }

// Weakened says what a set of changes took from the tests, or "" when, taken
// together, they took nothing.
//
// codeDeleted is how many lines the same changes took from other code.
func Weakened(changes []TestFileChange, codeDeleted int) string {
	var before, after testCount
	var fell []string
	deleted := 0
	for _, c := range changes {
		b, a := countTests(c.Before), countTests(c.After)
		before.assertions, before.tests, before.skips = before.assertions+b.assertions, before.tests+b.tests, before.skips+b.skips
		after.assertions, after.tests, after.skips = after.assertions+a.assertions, after.tests+a.tests, after.skips+a.skips
		if c.After == "" && c.Before != "" {
			deleted++
		}
		if a.assertions < b.assertions || a.tests < b.tests || a.skips > b.skips {
			fell = append(fell, c.File)
		}
	}
	var what []string
	if testLinesGone(changes) > codeDeleted {
		if n := before.tests - after.tests; n > 0 {
			what = append(what, plural(n, "test")+" removed")
		}
		if n := before.assertions - after.assertions; n > 0 {
			what = append(what, plural(n, "assertion")+" removed")
		}
	}
	if n := after.skips - before.skips; n > 0 && after.tests <= before.tests {
		what = append(what, plural(n, "test")+" newly skipped")
	}
	if len(what) == 0 {
		return ""
	}
	if len(fell) > 3 {
		fell = append(fell[:3], fmt.Sprintf("and %d more", len(fell)-3))
	}
	line := "This turn weakened the tests: " + strings.Join(what, ", ") + ", in " + strings.Join(fell, ", ") + "."
	if deleted > 0 {
		line += " " + plural(deleted, "test file") + " deleted."
	}
	return line
}

// testLinesGone is how many lines the test files have fewer, taken together.
func testLinesGone(changes []TestFileChange) int {
	n := 0
	for _, c := range changes {
		n += strings.Count(c.Before, "\n") - strings.Count(c.After, "\n")
	}
	return n
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// noteBase keeps the repository as it is when a request comes in, uncommitted
// changes included, so that the turn answers only for what it changed. git stash
// create makes a commit of them and leaves the working tree and the stash alone;
// with nothing uncommitted it says nothing, and the base is the latest commit.
func (s session) noteBase(now time.Time) {
	for _, args := range [][]string{{"stash", "create"}, {"rev-parse", "HEAD"}} {
		out, err := exec.Command("git", append([]string{"-C", s.project}, args...)...).Output()
		if base := strings.TrimSpace(string(out)); err == nil && base != "" {
			_ = s.add(Entry{At: now, What: "base", Text: base})
			return
		}
	}
}

// weakened is the line for this turn, if it weakened the tests.
func (s session) weakened(now time.Time) []string {
	if !telling() {
		return nil
	}
	base := ""
	for _, e := range s.entries() {
		if e.What == "base" {
			base = e.Text
		}
	}
	if base == "" {
		return nil
	}
	root := gitRoot(s.project)
	out, err := exec.Command("git", "-C", root, "diff", "--name-only", "--no-renames", base).Output()
	if err != nil {
		return nil
	}
	var changes []TestFileChange
	for _, f := range strings.Fields(string(out)) {
		if !IsTestFile(f) {
			continue
		}
		before, _ := exec.Command("git", "-C", root, "show", base+":"+f).Output()
		after := readHead(filepath.Join(root, f))
		changes = append(changes, TestFileChange{f, string(before), string(after)})
	}
	line := Weakened(changes, codeLinesDeleted(root, base))
	if line == "" {
		return nil
	}
	id := "weakened\x00" + hash(line)
	for _, e := range s.entries() {
		if e.What == "noticed" && e.Text == hash(id) {
			return nil
		}
	}
	_ = s.add(Entry{At: now, What: "noticed", Text: hash(id)})
	return []string{line + " The agent may still say they pass. To see it: git diff " + base[:min(len(base), 8)] + " -- " + strings.Join(testFilesOf(changes), " ")}
}

// codeLinesDeleted is how many lines were taken from code other than tests.
func codeLinesDeleted(root, base string) int {
	out, err := exec.Command("git", "-C", root, "diff", "--numstat", "--no-renames", base).Output()
	if err != nil {
		return 0
	}
	n := 0
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, "\t")
		if len(f) == 3 && !IsTestFile(f[2]) && testCode.MatchString(f[2]) {
			d, _ := strconv.Atoi(f[1])
			n += d
		}
	}
	return n
}

func testFilesOf(changes []TestFileChange) []string {
	var out []string
	for _, c := range changes {
		out = append(out, c.File)
		if len(out) == 3 {
			break
		}
	}
	return out
}

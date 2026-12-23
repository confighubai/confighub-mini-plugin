package words

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// NewFlags is a command's flag set, with its flags listed the way the help
// writes them, "--name VALUE", or "-o VALUE" for a one-letter flag, as cub
// writes it, when one is mistyped or help is asked for. A flag with no
// description is kept out of the list: it is left for tests, not for people.
func NewFlags(name string) *flag.FlagSet {
	return newPrefixedFlags("cub mini", name)
}

// NewAgentFlags is like NewFlags, headed as "cub agent <name>".
func NewAgentFlags(name string) *flag.FlagSet {
	return newPrefixedFlags("cub agent", name)
}

func newPrefixedFlags(prefix, name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "The flags of %s %s:\n", prefix, name)
		fs.VisitAll(func(f *flag.Flag) {
			value, usage := flag.UnquoteUsage(f)
			if usage == "" {
				return
			}
			left := Dashed(f.Name)
			switch value {
			case "":
			case "string":
				left += " VALUE"
			default:
				left += " " + strings.ToUpper(value)
			}
			fmt.Fprintf(os.Stderr, "  %-22s %s\n", left, usage)
		})
	}
	return fs
}

// Dashed is a flag's name as a person types it: -o for one letter, as cub
// writes it, and --name for a longer one.
func Dashed(name string) string {
	if len(name) == 1 {
		return "-" + name
	}
	return "--" + name
}

// Parse parses a command's flags, and says what was wrong in the help's own
// terms: "--nope", not Go's "-nope".
func Parse(fs *flag.FlagSet, args []string) error {
	err := fs.Parse(args)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return err
	}
	msg := err.Error()
	for prefix, says := range map[string]string{
		"flag provided but not defined: ": "has no flag %s; its flags are listed above. A value that starts with - goes after --, at the end",
		"flag needs an argument: ":        "needs a value after %s",
	} {
		if name, ok := strings.CutPrefix(msg, prefix); ok {
			return fmt.Errorf("the %s command "+says, fs.Name(), Dashed(strings.TrimLeft(name, "-")))
		}
	}
	return err
}

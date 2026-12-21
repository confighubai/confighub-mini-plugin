package journal

import (
	"encoding/base64"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// OSC7501Env controls whether PreToolUse holds emit native OSC 7501 (Program
// Status Protocol) sequences directly to /dev/tty and clear them on the next
// UserPromptSubmit. On by default; set CUB_MINI_OSC7501=0 to disable.
const OSC7501Env = "CUB_MINI_OSC7501"

const (
	osc7501App         = "confighub"
	osc7501ID          = "confighub-hold"
	osc7501MaxMsgRunes = 120
	osc7501DefaultMsg  = "ConfigHub: waiting for your confirmation"
)

var (
	osc7501Mu     sync.Mutex
	osc7501Writer io.Writer
)

// FormatOSC7501Blocked builds an OSC 7501 blocked/permission status sequence
// with a sanitized, single-line, <=120-char, credential-scrubbed message.
func FormatOSC7501Blocked(msg string) string {
	clean := sanitizeOSC7501Message(msg)
	encoded := base64.StdEncoding.EncodeToString([]byte(clean))
	return "\x1b]7501;state=blocked:kind=permission:app=" + osc7501App + ":id=" + osc7501ID + ":msg=" + encoded + "\x1b\\"
}

// FormatOSC7501Clear builds an OSC 7501 clear sequence for ConfigHub holds.
func FormatOSC7501Clear() string {
	return "\x1b]7501;state=clear:app=" + osc7501App + ":id=" + osc7501ID + "\x1b\\"
}

// EmitOSC7501Blocked emits a blocked/permission OSC 7501 status directly to
// /dev/tty (never stdout or stderr), failing silently when no TTY is available.
func EmitOSC7501Blocked(msg string) {
	emitOSC7501(FormatOSC7501Blocked(msg))
}

// EmitOSC7501Clear clears any active ConfigHub OSC 7501 hold status directly
// on /dev/tty (never stdout or stderr), failing silently when unavailable.
func EmitOSC7501Clear() {
	emitOSC7501(FormatOSC7501Clear())
}

func emitOSC7501(seq string) {
	if switchedOff(OSC7501Env) {
		return
	}
	osc7501Mu.Lock()
	w := osc7501Writer
	if w != nil {
		_, _ = io.WriteString(w, seq)
		osc7501Mu.Unlock()
		return
	}
	osc7501Mu.Unlock()

	if osc7501SuppressedForTTY() {
		return
	}
	writeOSC7501TTY(seq)
}

func osc7501SuppressedForTTY() bool {
	if testing.Testing() {
		return true
	}
	return osc7501IsCI()
}

func osc7501IsCI() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CI"))) {
	case "true", "1", "yes":
		return true
	}
	return false
}

func sanitizeOSC7501Message(msg string) string {
	scrubbed := scrub(msg, nil)
	var b strings.Builder
	b.Grow(len(scrubbed))
	for _, r := range scrubbed {
		if r < 0x20 || r == 0x7f {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.Join(strings.Fields(b.String()), " ")
	if clean == "" {
		return osc7501DefaultMsg
	}
	if utf8.RuneCountInString(clean) <= osc7501MaxMsgRunes {
		return clean
	}
	runes := []rune(clean)
	trimmed := strings.TrimRight(string(runes[:osc7501MaxMsgRunes-3]), " ")
	return trimmed + "..."
}

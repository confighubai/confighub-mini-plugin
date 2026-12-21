package promote

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/journal"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// shellName is a config var name that is safe to put in a shell line as it
// is.
var shellName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// moveDest is what a move's plan says that depends on the host production
// moves to: the line that copies the credentials there from Heroku, given
// the names that are safe in a shell line, and what it says of the config
// vars Heroku's add-ons set.
type moveDest struct {
	host     string
	copyLine func(names []string, heroku string) string
	addons   func(addons []string) string
}

// movePlan says what moving production to the Fly app or Vercel project
// the person named does, before the person's yes: what the hub sends and
// which of it the new host does not hold yet; and, moving from Heroku, the
// config vars that stay there, by name only, the line that copies the
// credentials to the new host without the hub seeing them, and that the
// Heroku app keeps running.
func movePlan(r *deliveryRecord, app string, sel selection, a approvedProduction, now hostNow) string {
	var b strings.Builder
	from := ""
	if r.Heroku != nil {
		from = " from Heroku app " + r.Heroku.App
	}
	fmt.Fprintf(&b, "Moving %s's production%s to %s:\n", app, from, r.where())
	values, _ := journal.Flat("app.env", a.data)
	var dest moveDest
	if r.Vercel != nil {
		b.WriteString(vercelSends(r, sel, values, now))
		dest = vercelDest(r)
	} else {
		b.WriteString(flySends(r, sel, values, now))
		dest = flyDest(r)
	}
	if r.Heroku != nil {
		b.WriteString(herokuStays(r.Heroku, values, dest))
	}
	return b.String()
}

// herokuStays is the half of a move's plan that says what stays on the
// Heroku app production moves from: its credentials, the config vars its
// add-ons set and Heroku's own, by name only; the config vars the hub does
// not hold; the line that copies the credentials to the new host; that the
// Heroku app keeps running; and where staging goes.
func herokuStays(h *herokuTarget, values map[string]string, dest moveDest) string {
	var b strings.Builder
	heroku := h.App
	held, err := readHeroku(heroku)
	if err != nil {
		fmt.Fprintf(&b, "2. What stays on Heroku app %s could not be read (%v); check it with heroku config -a %s before you remove the app.\n", heroku, err, heroku)
		return b.String()
	}
	var credentials, addons, own, unheld []string
	for k, v := range held.values {
		switch {
		case held.owned[k]:
			addons = append(addons, k)
		case delivery.HerokuOwn(k):
			own = append(own, k)
		case !delivery.HerokuVarName.MatchString(k) || len(v) > delivery.HerokuMaxValue || strings.ContainsAny(v, "\n\r\x00") || !keepable(k, v):
			if delivery.Planted("plan-shows-value") {
				k += "=" + v
			}
			credentials = append(credentials, k)
		default:
			if _, ok := values[k]; !ok {
				unheld = append(unheld, k)
			}
		}
	}
	for _, l := range [][]string{credentials, addons, own, unheld} {
		sort.Strings(l)
	}
	var stays []string
	if len(credentials) > 0 {
		stays = append(stays, words.Agree(len(credentials), "the credential ", "the credentials ")+strings.Join(credentials, ", "))
	}
	if len(addons) > 0 {
		stays = append(stays, "what its add-ons set, "+strings.Join(addons, ", "))
	}
	if len(own) > 0 {
		stays = append(stays, "Heroku's own "+strings.Join(own, ", "))
	}
	if len(stays) > 0 {
		fmt.Fprintf(&b, "2. These stay on Heroku app %s, and the hub never sends them: %s.\n", heroku, strings.Join(stays, "; "))
	} else {
		fmt.Fprintf(&b, "2. Heroku app %s holds no credential or add-on setting.\n", heroku)
	}
	if len(unheld) > 0 {
		fmt.Fprintf(&b, "   Heroku app %s also has %s, which the hub does not hold, so %s not sent to %s: add %s to production first, or %s runs without %s.\n", heroku, strings.Join(unheld, ", "), words.Agree(len(unheld), "it is", "they are"), dest.host, words.Agree(len(unheld), "it", "them"), dest.host, words.Agree(len(unheld), "it", "them"))
	}
	var copyable []string
	for _, k := range credentials {
		if shellName.MatchString(k) {
			copyable = append(copyable, k)
		}
	}
	if len(copyable) > 0 {
		b.WriteString(dest.copyLine(copyable, heroku))
	} else {
		fmt.Fprintf(&b, "3. There is no credential to copy to %s.\n", dest.host)
	}
	if len(addons) > 0 {
		b.WriteString(dest.addons(addons))
	}
	fmt.Fprintf(&b, "4. Heroku app %s keeps running, with its config vars, until you remove it.\n", heroku)
	if h.Staging != "" {
		fmt.Fprintf(&b, "Staging still goes to Heroku app %s; only production moves.\n", h.Staging)
	} else {
		b.WriteString("Staging goes nowhere, as before: it stays in the hub.\n")
	}
	return b.String()
}

package promote

import (
	"fmt"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// nameFly keeps the Fly app the person named with --fly as the one
// production goes to from now on, whatever the folder links to. Naming it is
// the person's: an agent's session cannot, so that it cannot point
// production elsewhere. A new app needs the person's yes again. With
// compare, nothing is kept: the move is only described.
func nameFly(r *deliveryRecord, app string, o deliverOptions) error {
	if !delivery.FlyAppName.MatchString(o.fly) {
		return fmt.Errorf("%q is not a name Fly gives an app. Nothing was sent", o.fly)
	}
	if o.session != "" && !o.compare && !delivery.Planted("agent-names-fly") {
		return declined{fmt.Sprintf("moving %s's production to Fly app %s is your step, in your own terminal; this runs in %s, so nothing was sent", app, o.fly, o.session), app + " --fly " + o.fly}
	}
	if r.Fly != nil && r.Fly.App == o.fly && r.Fly.Named {
		return nil
	}
	// The Heroku app production ran as is kept: staging stays there, and
	// the move says what stays on it.
	r.Vercel, r.Unikraft, r.Answer = nil, nil, ""
	r.Fly = &flyTarget{App: o.fly, Named: true}
	if o.compare {
		return nil
	}
	if err := writeDeliveryRecord(*r); err != nil {
		return fmt.Errorf("the Fly app could not be kept: %v. Nothing was sent", err)
	}
	return nil
}

// flySends is the first line of a move to Fly: what the hub sends, and
// which of it the Machines do not hold yet.
func flySends(r *deliveryRecord, sel selection, values map[string]string, now hostNow) string {
	var b strings.Builder
	var differ, missing []string
	for _, k := range sel.send {
		held, same := 0, 0
		for _, m := range now.machines {
			if v, ok := m.Env[k]; ok {
				held++
				if v == values[k] {
					same++
				}
			}
		}
		switch {
		case held == 0:
			missing = append(missing, k)
		case same < len(now.machines):
			differ = append(differ, k)
		}
	}
	machines := "its Machine"
	if n := len(now.machines); n > 1 {
		machines = fmt.Sprintf("its %d Machines", n)
	}
	fmt.Fprintf(&b, "1. The hub sends %s to %s.", strings.Join(sel.send, ", "), r.where())
	if len(differ) > 0 {
		fmt.Fprintf(&b, " %s %s from what %s %s now.", strings.Join(differ, ", "), words.Agree(len(differ), "differs", "differ"), machines, words.Agree(len(now.machines), "holds", "hold"))
	}
	if len(missing) > 0 {
		fmt.Fprintf(&b, " %s %s not there yet.", strings.Join(missing, ", "), words.Agree(len(missing), "is", "are"))
	}
	if len(differ)+len(missing) == 0 {
		fmt.Fprintf(&b, " %s %s all of them already.", capital(machines), words.Agree(len(now.machines), "holds", "hold"))
	}
	b.WriteString("\n")
	return b.String()
}

// flyDest is how a move's plan copies Heroku's credentials to the Fly app,
// and what it says of the add-ons' config vars.
func flyDest(r *deliveryRecord) moveDest {
	return moveDest{
		host: "Fly",
		copyLine: func(names []string, heroku string) string {
			// Each value goes from heroku config:get to fly secrets set
			// through the person's own shell, never printed, and the hub
			// never reads it. Each is read into a shell variable first, so
			// that a failed read stops the line instead of setting an empty
			// credential; one fly secrets set restarts the Machines once.
			var reads, sets []string
			for i, k := range names {
				reads = append(reads, fmt.Sprintf("c%d=\"$(heroku config:get %s -a %s)\"", i+1, k, heroku))
				sets = append(sets, fmt.Sprintf("%s=\"$c%d\"", k, i+1))
			}
			return fmt.Sprintf("3. To copy the credentials straight from Heroku to Fly, without the hub seeing them, run this in your own terminal before production moves:\n   %s && fly secrets set %s -a %s\n", strings.Join(reads, " && "), strings.Join(sets, " "), r.Fly.App)
		},
		addons: func(addons []string) string {
			return fmt.Sprintf("   %s %s left out: %s to Heroku's add-ons, such as its database, and Fly needs its own. Attach them to %s and set %s there.\n", strings.Join(addons, ", "), words.Agree(len(addons), "is", "are"), words.Agree(len(addons), "it points", "they point"), r.Fly.App, words.Agree(len(addons), "it", "them"))
		},
	}
}

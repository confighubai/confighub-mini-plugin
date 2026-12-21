package promote

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/confighubai/confighub-mini-plugin/internal/delivery"
	"github.com/confighubai/confighub-mini-plugin/internal/words"
)

// vercelProjectName is a Vercel project's name or ID, as --vercel takes it.
var vercelProjectName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// nameVercel keeps the Vercel project the person named with --vercel as the
// one production goes to from now on. Vercel deploys the code in the app's
// folder, so the folder must be linked to that project with vercel link,
// and Vercel must describe the linked project as the one named; the
// folder's links to other hosts are not read. Naming it is the person's: an
// agent's session cannot, so that it cannot point production elsewhere. A
// new project needs the person's yes again. With compare, nothing is kept:
// the move is only described.
func nameVercel(r *deliveryRecord, app, dir string, o deliverOptions) error {
	if !vercelProjectName.MatchString(o.vercel) {
		return fmt.Errorf("%q is not a name or ID Vercel gives a project. Nothing was sent", o.vercel)
	}
	if o.session != "" && !o.compare && !delivery.Planted("agent-names-vercel") {
		return declined{fmt.Sprintf("moving %s's production to Vercel project %s is your step, in your own terminal; this runs in %s, so nothing was sent", app, o.vercel, o.session), app + " --vercel " + o.vercel}
	}
	link, err := delivery.ReadVercelLink(dir)
	if err != nil {
		return fmt.Errorf("%s's folder, %s, is not linked to a Vercel project, and Vercel deploys the code in it: run vercel link in it first, choosing %s. Nothing was sent", app, dir, o.vercel)
	}
	if v := r.Vercel; v != nil && v.Named && v.ProjectID == link.ProjectID && v.OrgID == link.OrgID && (o.vercel == v.Project || o.vercel == v.ProjectID) {
		return nil
	}
	if _, err := exec.LookPath(vercelBin()); err != nil {
		return &delivery.HostError{Err: errors.New("the vercel command is not installed here; install it and sign in with vercel login"), State: "Nothing was changed on Vercel."}
	}
	v := delivery.Vercel{Dir: os.TempDir(), Scope: link.OrgID, Bin: vercelBin(), ReadOnly: true}
	remote, err := v.Inspect(o.vercel)
	if err != nil {
		return &delivery.HostError{Err: fmt.Errorf("Vercel did not describe the project %s (%v); check that the vercel command is signed in to the project's team (vercel whoami)", o.vercel, err), State: "Nothing was changed on Vercel."}
	}
	if remote.ID != link.ProjectID || remote.Owner.Slug == "" || (remote.Name != o.vercel && remote.ID != o.vercel) {
		return fmt.Errorf("%s's folder, %s, is linked to another Vercel project than %s, the one you named. Nothing was sent. Run vercel link in it again, choosing %s, or name the project it is linked to", app, dir, o.vercel, o.vercel)
	}
	// The Heroku app production ran as is kept: staging stays there, and
	// the move says what stays on it.
	r.Fly, r.Unikraft, r.Answer = nil, nil, ""
	r.Vercel = &vercelTarget{ProjectID: link.ProjectID, OrgID: link.OrgID, Project: remote.Name, Scope: remote.Owner.Slug, Named: true}
	if r.Vercel.Project == "" {
		r.Vercel.Project = link.ProjectID
	}
	if o.compare {
		return nil
	}
	if err := writeDeliveryRecord(*r); err != nil {
		return fmt.Errorf("the Vercel project could not be kept: %v. Nothing was sent", err)
	}
	return nil
}

// vercelSends is the first line of a move to Vercel: what the hub sends to
// the project's production, and which of it production does not hold yet,
// holds differently, or holds as sensitive, which Vercel will not show and
// the delivery replaces. Only names are said, never a value.
func vercelSends(r *deliveryRecord, sel selection, values map[string]string, now hostNow) string {
	var missing, hidden, held, differ []string
	for _, k := range sel.send {
		switch {
		case !now.names[k]:
			missing = append(missing, k)
		case now.hidden[k]:
			hidden = append(hidden, k)
		default:
			held = append(held, k)
		}
	}
	unread := false
	if len(held) > 0 {
		managed := map[string]string{}
		for _, k := range held {
			managed[k] = values[k]
		}
		v := delivery.Vercel{Dir: os.TempDir(), Scope: r.Vercel.Scope, Bin: vercelBin(), ReadOnly: true}
		current, _, err := v.Values(r.Vercel.ProjectID, managed)
		if err != nil {
			unread = true
		}
		for _, k := range held {
			if !unread && current[k] != values[k] {
				differ = append(differ, k)
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "1. The hub sends %s to the production of %s.", strings.Join(sel.send, ", "), r.where())
	if unread {
		fmt.Fprintf(&b, " Whether %s %s from what it holds now could not be read.", strings.Join(held, ", "), words.Agree(len(held), "differs", "differ"))
	}
	if len(differ) > 0 {
		fmt.Fprintf(&b, " %s %s from what it holds now.", strings.Join(differ, ", "), words.Agree(len(differ), "differs", "differ"))
	}
	if len(missing) > 0 {
		fmt.Fprintf(&b, " %s %s not there yet.", strings.Join(missing, ", "), words.Agree(len(missing), "is", "are"))
	}
	if len(hidden) > 0 {
		fmt.Fprintf(&b, " %s %s hidden, as Vercel holds %s as sensitive, and will be replaced.", strings.Join(hidden, ", "), words.Agree(len(hidden), "is", "are"), words.Agree(len(hidden), "it", "them"))
	}
	if !unread && len(differ)+len(missing)+len(hidden) == 0 {
		b.WriteString(" Its production holds all of them already.")
	}
	b.WriteString("\n")
	return b.String()
}

// vercelDest is how a move's plan copies Heroku's credentials to the
// Vercel project's production, and what it says of the add-ons' config
// vars.
func vercelDest(r *deliveryRecord) moveDest {
	return moveDest{
		host: "Vercel",
		copyLine: func(names []string, heroku string) string {
			// Each value goes from heroku config:get to vercel env add on
			// standard input, through the person's own shell, and is never
			// printed; the hub never reads it. The value is read into a shell
			// variable first, so that a failed read stops the line instead of
			// setting an empty credential; printf %s drops the newline
			// config:get ends the value with; --sensitive keeps Vercel from
			// showing it again, and --force replaces a value it holds.
			var adds []string
			for _, k := range names {
				adds = append(adds, fmt.Sprintf("c=\"$(heroku config:get %s -a %s)\" && printf %%s \"$c\" | vercel env add %s --environment production --sensitive --force --yes", k, heroku, k))
			}
			return fmt.Sprintf("3. To copy the credentials straight from Heroku to Vercel, without the hub seeing them, run this in your own terminal before production moves, in the app's folder, which is linked to %s:\n   %s\n", r.where(), strings.Join(adds, " && "))
		},
		addons: func(addons []string) string {
			return fmt.Sprintf("   %s %s left out: %s to Heroku's add-ons, such as its database, and Vercel needs its own, for example a database from the Vercel Marketplace. Add them to %s and set %s there.\n", strings.Join(addons, ", "), words.Agree(len(addons), "is", "are"), words.Agree(len(addons), "it points", "they point"), r.where(), words.Agree(len(addons), "it", "them"))
		},
	}
}
